//go:build tumlesik

// Gerçek OpenTofu ve gerçek OpenBao ile uçtan uca deneme (CI'da "go" işi koşar; yerelde koşmaz). Ortam:
//
//	TOFU_ARAC_DIZINI  OpenTofu ve sağlayıcının kurulacağı dizin (araç sabit özetlerle indirilir)
//	BAO_DENEME_ADRESI geçici OpenBao (dev kipi) adresi
//	BAO_DENEME_KOKU   o OpenBao'nun kök token'ı (yalnız denemenin kurulumu için: transit motoru, anahtar, dar politika)
//	TOFU_YALITIM_SARMALAYICI  (isteğe bağlı) ajan ikilisinin yolu: verilirse OpenTofu sunucudaki gibi yalıtımlı
//	                  systemd biriminde, skylab-tofu kullanıcısıyla koşar (root gerekir); TOFU_YALITIM_GIZLE gizlenen kök
//
// Kabul ölçütleri: boş modülle plan → onay → uygula → boş plan döngüsü; kaynaklı modülde aynı döngü; state ve
// saklanan plan dosyaları diskte ve yedek kopyasında şifreli (açık metin işareti yok); onaylı plan yeniden
// hesaplandığında bayt bayt aynı; yapılandırma değişince özet değişir; motorun token'ı yalnız iki transit yoluna
// yetkili.
package tofu

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/arac"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/sabitler"
	"github.com/skylab-kulubu/skylab-infra/agent/openbao"
)

func ortam(t *testing.T, ad string) string {
	t.Helper()
	v := os.Getenv(ad)
	if v == "" {
		t.Fatalf("%s yok", ad)
	}
	return v
}

func baoIstek(t *testing.T, adres, token, yontem, yol string, govde any) (int, map[string]any) {
	t.Helper()
	var r io.Reader
	if govde != nil {
		b, _ := json.Marshal(govde)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(yontem, adres+"/v1/"+yol, r)
	req.Header.Set("X-Vault-Token", token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(res.Body).Decode(&m)
	return res.StatusCode, m
}

// baoKur transit motorunu ve anahtarı kurar, yalnız iki transit yoluna yetkili bir token döner (sunucudaki
// deployer politikasının tofu satırlarıyla aynı yollar).
func baoKur(t *testing.T, adres, kok, anahtar string) string {
	t.Helper()
	baoIstek(t, adres, kok, http.MethodPost, "sys/mounts/"+sabitler.TransitYolu, map[string]any{"type": "transit"})
	if k, m := baoIstek(t, adres, kok, http.MethodPost, sabitler.TransitYolu+"/keys/"+anahtar, map[string]any{"type": "aes256-gcm96"}); k >= 300 {
		t.Fatalf("transit anahtarı: %d %v", k, m)
	}
	pol := `path "` + sabitler.TransitYolu + `/datakey/plaintext/` + anahtar + `" { capabilities = ["update"] }
path "` + sabitler.TransitYolu + `/decrypt/` + anahtar + `" { capabilities = ["update"] }
`
	if k, m := baoIstek(t, adres, kok, http.MethodPut, "sys/policies/acl/tofu-deneme", map[string]any{"policy": pol}); k >= 300 {
		t.Fatalf("politika: %d %v", k, m)
	}
	k, m := baoIstek(t, adres, kok, http.MethodPost, "auth/token/create", map[string]any{
		"policies": []string{"tofu-deneme"}, "no_default_policy": true, "ttl": "30m"})
	if k >= 300 {
		t.Fatalf("token: %d %v", k, m)
	}
	return m["auth"].(map[string]any)["client_token"].(string)
}

type klasorYedek struct {
	dizin string
	mu    sync.Mutex
	adlar []string
}

func (y *klasorYedek) Yukle(_ context.Context, yerel, ad string) error {
	b, err := os.ReadFile(yerel)
	if err != nil {
		return err
	}
	y.mu.Lock()
	defer y.mu.Unlock()
	y.adlar = append(y.adlar, ad)
	p := filepath.Join(y.dizin, filepath.FromSlash(ad))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o600)
}

func depoKopyala(t *testing.T, ek map[string]string) string {
	t.Helper()
	kaynak, _ := filepath.Abs("../../../tofu/dokploy")
	d := t.TempDir()
	// Sunucudaki içerik gibi: herkes okuyabilir (yalıtımlı birimdeki kullanıcı okur).
	if err := os.Chmod(d, 0o755); err != nil {
		t.Fatal(err)
	}
	kok := filepath.Join(d, "tofu", "dokploy")
	if err := os.MkdirAll(kok, 0o755); err != nil {
		t.Fatal(err)
	}
	// Kipler açıkça verilir (testler sunucudaki ajan gibi umask 077 altında da koşar).
	for _, dz := range []string{filepath.Join(d, "tofu"), kok} {
		if err := os.Chmod(dz, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	yaz := func(ad string, b []byte) {
		p := filepath.Join(kok, ad)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, ad := range []string{"ana.tf", ".terraform.lock.hcl"} {
		b, err := os.ReadFile(filepath.Join(kaynak, ad))
		if err != nil {
			t.Fatal(err)
		}
		yaz(ad, b)
	}
	for ad, icerik := range ek {
		yaz(ad, []byte(icerik))
	}
	return d
}

func tumlesikMotor(t *testing.T) (*Motor, *klasorYedek, *int) {
	t.Helper()
	baoAdres := ortam(t, "BAO_DENEME_ADRESI")
	anahtar := "tofu-deneme-" + rastgele(t)[:8]
	token := baoKur(t, baoAdres, ortam(t, "BAO_DENEME_KOKU"), anahtar)
	dokployIstegi := 0
	var mu sync.Mutex
	sahteDokploy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		dokployIstegi++
		mu.Unlock()
		if r.Header.Get("x-api-key") != "gercek-anahtar" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(sahteDokploy.Close)
	kok := sabitler.Kokler[0]
	kok.TransitAnahtari = anahtar
	y := &klasorYedek{dizin: t.TempDir()}
	m := &Motor{
		Kok:           kok,
		Kurucu:        &arac.Kurucu{Dizin: ortam(t, "TOFU_ARAC_DIZINI")},
		State:         filepath.Join(t.TempDir(), "state"),
		Calisma:       filepath.Join(t.TempDir(), "calisma"),
		BaoAdresi:     baoAdres,
		BaoGiris:      func(context.Context) (openbao.Token, error) { return openbao.SabitToken(token), nil },
		DokployAdresi: sahteDokploy.URL,
		Dokploy:       func(context.Context, bool) (string, error) { return "gercek-anahtar", nil },
		Yedek:         y,
		Gunluk:        func(f string, a ...any) { t.Logf(f, a...) },
	}
	if sarmal := os.Getenv("TOFU_YALITIM_SARMALAYICI"); sarmal != "" {
		m.Calistirici = Systemd{Kullanici: "skylab-tofu", Sarmalayici: sarmal, Gizle: os.Getenv("TOFU_YALITIM_GIZLE"),
			Araclar: m.Kurucu.Dizin}
	}
	return m, y, &dokployIstegi
}

func rastgele(t *testing.T) string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// dongu plan → (onay) → yeniden plan aynı → uygula → boş plan döngüsünü koşar.
func dongu(t *testing.T, m *Motor, g motor.Girdi, bosBekle bool) motor.Plan {
	t.Helper()
	ctx, iptal := context.WithTimeout(context.Background(), 10*time.Minute)
	defer iptal()
	p1, err := m.Planla(ctx, g)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if p1.Bos != bosBekle {
		t.Fatalf("plan boş mu = %v, beklenen %v (%v)", p1.Bos, bosBekle, p1.Satirlar)
	}
	// Onaydan sonra ajan planı yeniden hesaplar; onaylananla aynı olmalı.
	p2, err := m.Planla(ctx, g)
	if err != nil {
		t.Fatalf("yeniden plan: %v", err)
	}
	if p1.Ozet() != p2.Ozet() || !bytes.Equal(p1.Ham, p2.Ham) {
		t.Fatalf("aynı durum ve yapılandırmada plan değişti")
	}
	if err := m.Uygula(ctx, g, p2); err != nil {
		t.Fatalf("uygula: %v", err)
	}
	p3, err := m.Planla(ctx, g)
	if err != nil {
		t.Fatalf("uygulama sonrası plan: %v", err)
	}
	if !p3.Bos {
		t.Fatalf("uygulamadan sonra plan boş değil: %v", p3.Satirlar)
	}
	return p1
}

func TestTumlesikBosModulDongusu(t *testing.T) {
	m, _, _ := tumlesikMotor(t)
	g := motor.Girdi{Commit: strings.Repeat("a", 40), Dizin: depoKopyala(t, nil)}
	dongu(t, m, g, true)
	b, err := os.ReadFile(m.statePath())
	if err != nil {
		t.Fatalf("state yazılmadı: %v", err)
	}
	if !SifreliMi(b) {
		t.Fatalf("state şifreli değil")
	}
}

func TestTumlesikKaynakDongusuVeSifreleme(t *testing.T) {
	m, y, _ := tumlesikMotor(t)
	isaret := "ACIK-METIN-ISARETI-" + rastgele(t)
	g := motor.Girdi{Commit: strings.Repeat("b", 40), Dizin: depoKopyala(t, map[string]string{
		"deneme.tf": "resource \"terraform_data\" \"isaret\" {\n  input = \"" + isaret + "\"\n}\n",
	})}
	p := dongu(t, m, g, false)
	if !bytes.Contains(p.Ham, []byte(isaret)) {
		t.Fatalf("normalleştirilmiş plan değeri taşımalı (değerler dahil karşılaştırma)")
	}
	// Diskte açık metin yok: state, state yedeği, saklanan ve uygulanan planlar.
	var dosyalar int
	_ = filepath.WalkDir(m.State, func(p string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		dosyalar++
		b, _ := os.ReadFile(p)
		if bytes.Contains(b, []byte(isaret)) {
			t.Errorf("%s açık metin taşıyor", strings.TrimPrefix(p, m.State))
		}
		return nil
	})
	if dosyalar < 2 {
		t.Fatalf("state dizininde beklenen dosyalar yok (%d)", dosyalar)
	}
	st, _ := os.ReadFile(m.statePath())
	if !SifreliMi(st) {
		t.Fatalf("state şifreli değil")
	}
	// Yedek kopyası: state'in bayt bayt aynısı, açık metin yok.
	if len(y.adlar) != 1 {
		t.Fatalf("yedek sayısı %d, beklenen 1", len(y.adlar))
	}
	yb, _ := os.ReadFile(filepath.Join(y.dizin, filepath.FromSlash(y.adlar[0])))
	if !bytes.Equal(yb, st) || bytes.Contains(yb, []byte(isaret)) {
		t.Fatalf("yedek kopyası state'le aynı değil ya da açık metin taşıyor")
	}
	if !reNesne.MatchString(y.adlar[0]) {
		t.Fatalf("yedek nesne adı biçimi: %s", y.adlar[0])
	}
	// Yapılandırma değişirse plan özeti değişir (ajan onaylanan planı uygulamaz).
	g2 := motor.Girdi{Commit: strings.Repeat("c", 40), Dizin: depoKopyala(t, map[string]string{
		"deneme.tf": "resource \"terraform_data\" \"isaret\" {\n  input = \"" + isaret + "-2\"\n}\n",
	})}
	p2, err := m.Planla(context.Background(), g2)
	if err != nil {
		t.Fatal(err)
	}
	if p2.Bos || p2.Ozet() == p.Ozet() {
		t.Fatalf("değişen yapılandırmada plan boş ya da özet aynı")
	}
	// İkinci uygulama: OpenTofu önceki state'i .backup'a yazar; o da şifreli olmalı.
	if err := m.Uygula(context.Background(), g2, p2); err != nil {
		t.Fatalf("ikinci uygulama: %v", err)
	}
	yd, err := os.ReadFile(m.statePath() + ".backup")
	if err != nil {
		t.Fatalf("state yedeği yok: %v", err)
	}
	if !SifreliMi(yd) || bytes.Contains(yd, []byte(isaret)) {
		t.Fatal("state yedeği şifreli değil ya da açık metin taşıyor")
	}
	// Onaylanandan farklı plan uygulanmaz: aynı onayla eski yapılandırmaya dönülemez.
	if err := m.Uygula(context.Background(), g, p); err == nil {
		t.Fatal("eskimiş onay uygulandı")
	}
	// Onaylananla bayt bayt aynı olmayan plan uygulanmaz.
	sahte := p2
	sahte.Ham = append(append([]byte(nil), p2.Ham...), ' ')
	if err := m.Uygula(context.Background(), g2, sahte); err == nil {
		t.Fatalf("onaylanandan farklı plan uygulandı")
	}
}

func TestTumlesikSifrelemeAnahtariYoksaYazmaz(t *testing.T) {
	m, _, _ := tumlesikMotor(t)
	var gunluk strings.Builder
	m.Gunluk = func(f string, a ...any) { fmt.Fprintf(&gunluk, f+"\n", a...) }
	m.Kok.TransitAnahtari = "olmayan-anahtar"
	g := motor.Girdi{Commit: strings.Repeat("d", 40), Dizin: depoKopyala(t, map[string]string{
		"deneme.tf": "resource \"terraform_data\" \"x\" {\n  input = \"x\"\n}\n",
	})}
	p, err := m.Planla(context.Background(), g)
	if err == nil {
		// Plan dosyası şifrelenemeyeceği için plan düşmeli; düşmezse uygulamaya hiç geçilmemeli.
		t.Fatalf("anahtar yokken plan geçti: %v", p.Satirlar)
	}
	if _, err := os.Stat(m.statePath()); err == nil {
		t.Fatalf("anahtar yokken state yazıldı")
	}
	// Düşüşün nedeni anahtar sağlayıcısı olmalı (başka bir hata, ör. izin, bu denemeyi boşa geçirirdi).
	if !strings.Contains(gunluk.String(), "encryption key") && !strings.Contains(gunluk.String(), "datakey") {
		t.Fatalf("düşüşün nedeni anahtar sağlayıcısı değil:\n%s", gunluk.String())
	}
}
