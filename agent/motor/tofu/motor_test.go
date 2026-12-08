package tofu

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/arac"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/sabitler"
	"github.com/skylab-kulubu/skylab-infra/agent/openbao"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

// sahteTofu OpenTofu'yu taklit eder: çağrıları kaydeder, plan dosyası yazar, show için verilen JSON'u döner.
type sahteTofu struct {
	mu       sync.Mutex
	cagrilar []Is
	planKodu int
	gosterim string
	// sonrakiPlanKodu: uygulamadan sonraki planın çıkış kodu.
	sonrakiPlanKodu int
	uygulandi       bool
}

func (s *sahteTofu) Calistir(_ context.Context, _ string, is Is) (Sonuc, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cagrilar = append(s.cagrilar, is)
	switch is.Arglar[0] {
	case "init":
		return Sonuc{}, nil
	case "plan":
		for _, a := range is.Arglar {
			if strings.HasPrefix(a, "-out=") {
				if err := os.WriteFile(strings.TrimPrefix(a, "-out="), []byte("sifreli-plan"), 0o600); err != nil {
					return Sonuc{}, err
				}
			}
		}
		if s.uygulandi {
			return Sonuc{Kod: s.sonrakiPlanKodu}, nil
		}
		return Sonuc{Kod: s.planKodu}, nil
	case "show":
		return Sonuc{Cikti: []byte(s.gosterim)}, nil
	case "apply":
		s.uygulandi = true
		if err := os.WriteFile(filepath.Join(is.State, "terraform.tfstate"), []byte(`{"encryption_version":"v0","encrypted_data":"x","meta":{}}`), 0o600); err != nil {
			return Sonuc{}, err
		}
		return Sonuc{}, nil
	}
	return Sonuc{Kod: 1}, nil
}

const gosterimDegisen = `{
 "format_version": "1.2", "terraform_version": "1.13.11", "timestamp": "2026-12-08T10:00:00Z",
 "variables": {"dokploy_anahtari": {"value": "gizli-anahtar"}},
 "resource_drift": [{"address": "dokploy_application.a", "change": {"actions": ["update"]}}],
 "resource_changes": [
  {"address": "terraform_data.b", "type": "terraform_data", "name": "b", "change": {"actions": ["no-op"], "before": {"durum": "oynak"}, "after": {"durum": "oynak"}}},
  {"address": "dokploy_application.a[\"core\"]", "type": "dokploy_application", "name": "a",
   "change": {"actions": ["update"], "before": {"env": "A=1"}, "after": {"env": "A=2"}, "after_unknown": {}}}
 ],
 "output_changes": {}
}`

const gosterimBos = `{"format_version": "1.2", "terraform_version": "1.13.11", "timestamp": "x", "resource_changes": []}`

func sahteMotor(t *testing.T, s *sahteTofu) *Motor {
	t.Helper()
	arDz := t.TempDir()
	// Kurulmuş araçlar (sahte): ikili ve işaret dosyası.
	m := &Motor{
		Kok:           sabitler.Kokler[0],
		State:         filepath.Join(t.TempDir(), "state"),
		Calisma:       filepath.Join(t.TempDir(), "calisma"),
		BaoAdresi:     "http://127.0.0.1:1",
		BaoGiris:      func(context.Context) (openbao.Token, error) { return openbao.SabitToken("bao-token"), nil },
		DokployAdresi: "http://127.0.0.1:1",
		Dokploy:       func(context.Context, bool) (string, error) { return "dokploy-gercek", nil },
		Calistirici:   s,
	}
	m.araclar = &arac.Araclar{Tofu: filepath.Join(arDz, "tofu"), CLIAyari: filepath.Join(arDz, "tofu.tfrc"), Ayna: filepath.Join(arDz, "ayna")}
	return m
}

func iyiIcerik(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	kok := filepath.Join(d, "tofu", "dokploy")
	if err := os.MkdirAll(kok, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, ad := range []string{"ana.tf", ".terraform.lock.hcl"} {
		b, err := os.ReadFile(filepath.Join("../../../tofu/dokploy", ad))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(kok, ad), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func TestPlanlaVeUygula(t *testing.T) {
	s := &sahteTofu{planKodu: 2, gosterim: gosterimDegisen}
	m := sahteMotor(t, s)
	g := motor.Girdi{Commit: strings.Repeat("a", 40), Dizin: iyiIcerik(t)}
	p, err := m.Planla(context.Background(), g)
	if err != nil {
		t.Fatal(err)
	}
	if p.Bos || p.Motor != "tofu-dokploy" {
		t.Fatalf("plan: %+v", p)
	}
	// Ortam: şifreleme ayarı var; gerçek kimlikler OpenTofu'ya gitmez.
	for _, is := range s.cagrilar {
		hepsi := strings.Join(is.Ortam, "\n")
		if strings.Contains(hepsi, "bao-token") || strings.Contains(hepsi, "dokploy-gercek") {
			t.Fatalf("gerçek kimlik OpenTofu ortamında")
		}
		if !strings.Contains(hepsi, "TF_ENCRYPTION=") || !strings.Contains(hepsi, `key_name            = "tofu-dokploy"`) {
			t.Fatalf("şifreleme ayarı yok")
		}
		if strings.Contains(hepsi, "GITHUB") || slices.ContainsFunc(is.Ortam, func(e string) bool { return strings.HasPrefix(e, "SSH_") }) {
			t.Fatalf("ajanın ortamı geçti")
		}
	}
	if a := s.cagrilar[0].Arglar; a[0] != "init" || !slices.Contains(a, "-lockfile=readonly") ||
		!slices.Contains(a, "-backend-config=path="+filepath.Join(m.State, "terraform.tfstate")) {
		t.Fatalf("init bağımsız değişkenleri: %v", a)
	}
	// Plan özeti: değer yok, adres okunur.
	var satirlar []string
	for _, x := range p.Satirlar {
		satirlar = append(satirlar, x.Metin())
		if strings.Contains(x.Metin(), "A=") || strings.Contains(x.Metin(), rapor.GizliIleti) {
			t.Fatalf("satır: %s", x.Metin())
		}
	}
	if !strings.Contains(strings.Join(satirlar, "\n"), "dokploy_application a [core]: güncelle") {
		t.Fatalf("satırlar: %v", satirlar)
	}
	// Saklanan plan.
	if _, err := os.Stat(filepath.Join(m.State, "planlar", p.Ozet()+".tfplan")); err != nil {
		t.Fatalf("plan saklanmadı")
	}
	s.sonrakiPlanKodu = 0
	if err := m.Uygula(context.Background(), g, p); err != nil {
		t.Fatal(err)
	}
	var sira []string
	for _, is := range s.cagrilar {
		sira = append(sira, is.Arglar[0])
	}
	if strings.Join(sira, ",") != "init,plan,show,init,apply,init,plan" {
		t.Fatalf("çağrı sırası: %v", sira)
	}
	if _, err := os.Stat(filepath.Join(m.State, "planlar", p.Ozet()+".tfplan")); err == nil {
		t.Fatalf("uygulanan plan saklananlardan silinmedi")
	}
	es, _ := os.ReadDir(filepath.Join(m.State, "uygulanan"))
	if len(es) != 1 {
		t.Fatalf("uygulamadan önceki kopya yok")
	}
}

func TestUygulamadanSonraPlanBosDegilse(t *testing.T) {
	s := &sahteTofu{planKodu: 2, gosterim: gosterimDegisen, sonrakiPlanKodu: 2}
	m := sahteMotor(t, s)
	g := motor.Girdi{Commit: strings.Repeat("a", 40), Dizin: iyiIcerik(t)}
	p, err := m.Planla(context.Background(), g)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Uygula(context.Background(), g, p); err == nil || !strings.Contains(err.Error(), "boş değil") {
		t.Fatalf("hata bekleniyordu: %v", err)
	}
}

func TestBosPlan(t *testing.T) {
	s := &sahteTofu{planKodu: 0, gosterim: gosterimBos}
	m := sahteMotor(t, s)
	p, err := m.Planla(context.Background(), motor.Girdi{Commit: strings.Repeat("a", 40), Dizin: iyiIcerik(t)})
	if err != nil {
		t.Fatal(err)
	}
	if !p.Bos || len(p.Satirlar) != 1 || !strings.Contains(p.Satirlar[0].Metin(), "değişiklik yok") {
		t.Fatalf("boş plan: %+v", p)
	}
}

func TestDenetimdenGecmeyenYapilandirmaKosmaz(t *testing.T) {
	s := &sahteTofu{planKodu: 0, gosterim: gosterimBos}
	m := sahteMotor(t, s)
	d := iyiIcerik(t)
	if err := os.WriteFile(filepath.Join(d, "tofu", "dokploy", "kotu.tf"), []byte("data \"external\" \"x\" {\n  program = [\"id\"]\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Planla(context.Background(), motor.Girdi{Commit: strings.Repeat("a", 40), Dizin: d}); err == nil {
		t.Fatal("denetimden geçmeyen yapılandırma planlandı")
	}
	if len(s.cagrilar) != 0 {
		t.Fatalf("OpenTofu koşuldu: %d", len(s.cagrilar))
	}
	if _, err := m.Planla(context.Background(), motor.Girdi{Commit: strings.Repeat("a", 40)}); err == nil {
		t.Fatal("içeriksiz girdi planlandı")
	}
}

func TestPlanCikisHatasi(t *testing.T) {
	s := &sahteTofu{planKodu: 1}
	m := sahteMotor(t, s)
	if _, err := m.Planla(context.Background(), motor.Girdi{Commit: strings.Repeat("a", 40), Dizin: iyiIcerik(t)}); err == nil {
		t.Fatal("çıkış 1 hata vermedi")
	}
	es, _ := os.ReadDir(m.Calisma)
	if len(es) != 0 {
		t.Fatalf("çalışma dizini kaldı: %d", len(es))
	}
}

func TestSaklanmamisPlanUygulanmaz(t *testing.T) {
	s := &sahteTofu{planKodu: 2, gosterim: gosterimDegisen}
	m := sahteMotor(t, s)
	g := motor.Girdi{Commit: strings.Repeat("a", 40), Dizin: iyiIcerik(t)}
	p := motor.Plan{Motor: m.Ad(), Ham: []byte("{}")}
	if err := m.Uygula(context.Background(), g, p); err == nil {
		t.Fatal("saklanmamış plan uygulandı")
	}
	if err := m.Uygula(context.Background(), g, motor.Plan{Motor: "tofu-baska"}); err == nil {
		t.Fatal("başka motorun planı uygulandı")
	}
	for _, is := range s.cagrilar {
		if is.Arglar[0] == "apply" {
			t.Fatal("apply çağrıldı")
		}
	}
}

func TestNormallestirmeKararli(t *testing.T) {
	h1, d1, err := normallestir([]byte(gosterimDegisen))
	if err != nil {
		t.Fatal(err)
	}
	// Değişmeyen kaynağın değeri, zaman damgası, değişkenler ve dış değişiklik raporu özete girmez.
	degisik := strings.NewReplacer(`"oynak"`, `"baska"`, `2026-12-08T10:00:00Z`, `2027-01-01T00:00:00Z`,
		`"gizli-anahtar"`, `"yeni-anahtar"`, `"actions": ["update"]}}],`, `"actions": ["delete"]}}],`).Replace(gosterimDegisen)
	h2, _, err := normallestir([]byte(degisik))
	if err != nil {
		t.Fatal(err)
	}
	if string(h1) != string(h2) {
		t.Fatalf("özete girmemesi gereken alanlar özeti değiştirdi:\n%s\n%s", h1, h2)
	}
	if strings.Contains(string(h1), "gizli-anahtar") || strings.Contains(string(h1), "oynak") {
		t.Fatalf("normal plan değişken ya da değişmeyen değer taşıyor: %s", h1)
	}
	if !strings.Contains(string(h1), `"A=2"`) {
		t.Fatalf("değişen kaynağın değeri normal planda olmalı: %s", h1)
	}
	if len(d1) != 1 || d1[0].Eylem != "güncelle" {
		t.Fatalf("değişenler: %+v", d1)
	}
	// Değişen kaynağın değeri değişirse özet değişir.
	h3, _, _ := normallestir([]byte(strings.Replace(gosterimDegisen, `"A=2"`, `"A=3"`, 1)))
	if string(h3) == string(h1) {
		t.Fatal("değer değişti, normal plan aynı kaldı")
	}
	// Kaynak sırası özeti değiştirmez.
	ters := `{"format_version": "1.2", "terraform_version": "1.13.11", "resource_changes": [
  {"address": "b", "change": {"actions": ["no-op"]}}, {"address": "a", "change": {"actions": ["no-op"]}}]}`
	duz := `{"format_version": "1.2", "terraform_version": "1.13.11", "resource_changes": [
  {"address": "a", "change": {"actions": ["no-op"]}}, {"address": "b", "change": {"actions": ["no-op"]}}]}`
	ht, _, _ := normallestir([]byte(ters))
	hd, _, _ := normallestir([]byte(duz))
	if string(ht) != string(hd) {
		t.Fatal("sıra özeti değiştirdi")
	}
	if _, _, err := normallestir([]byte(`{"format_version": "1.2", "errored": true}`)); err == nil {
		t.Fatal("hatalı plan kabul edildi")
	}
}

func TestPlanSatirlariDegerTasimaz(t *testing.T) {
	d := []degisim{{Adres: `module.m.dokploy_domain.d["api.ornek.org"]`, Eylem: "sil ve yeniden kur"}, {Adres: "terraform_data.x", Eylem: "oluştur"}}
	for _, s := range planSatirlari("tofu-dokploy", d) {
		if err := rapor.Temiz(s.Ileti); err != nil && s.Ileti != rapor.GizliIleti {
			t.Fatalf("temiz olmayan satır: %q", s.Ileti)
		}
	}
	var cok []degisim
	for range enCokSatir + 5 {
		cok = append(cok, degisim{Adres: "terraform_data.x", Eylem: "oluştur"})
	}
	s := planSatirlari("tofu-dokploy", cok)
	if len(s) != enCokSatir+1 || !strings.Contains(s[len(s)-1].Metin(), "5 kaynak daha") {
		t.Fatalf("sınır: %d", len(s))
	}
}

func TestBaoVekili(t *testing.T) {
	var gelen []string
	var mu sync.Mutex
	bao := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gelen = append(gelen, r.Method+" "+r.URL.Path+" "+r.Header.Get("X-Vault-Token"))
		mu.Unlock()
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	defer bao.Close()
	v, err := baoVekili(bao.URL, "transit/prod", "tofu-dokploy",
		func(context.Context) (openbao.Token, error) { return openbao.SabitToken("gercek"), nil }, func(string, ...any) {})
	if err != nil {
		t.Fatal(err)
	}
	defer v.Kapat()
	iste := func(yontem, yol, anahtar string) int {
		req, _ := http.NewRequest(yontem, v.Adres+yol, strings.NewReader("{}"))
		req.Header.Set("X-Vault-Token", anahtar)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		return res.StatusCode
	}
	if k := iste(http.MethodPut, "/v1/transit/prod/datakey/plaintext/tofu-dokploy", v.Anahtar); k != 200 {
		t.Fatalf("izinli yol: %d", k)
	}
	if k := iste(http.MethodPost, "/v1/transit/prod/decrypt/tofu-dokploy", v.Anahtar); k != 200 {
		t.Fatalf("izinli yol: %d", k)
	}
	for _, y := range []struct{ yontem, yol, anahtar string }{
		{http.MethodPut, "/v1/transit/prod/datakey/plaintext/tofu-dokploy", "yanlis"},
		{http.MethodPut, "/v1/transit/prod/datakey/plaintext/tofu-dokploy", ""},
		{http.MethodGet, "/v1/transit/prod/datakey/plaintext/tofu-dokploy", v.Anahtar},
		{http.MethodPut, "/v1/transit/prod/encrypt/tofu-dokploy", v.Anahtar},
		{http.MethodPut, "/v1/transit/prod/datakey/plaintext/media", v.Anahtar},
		{http.MethodGet, "/v1/kv/ops/data/deployer/dokploy", v.Anahtar},
		{http.MethodPut, "/v1/transit/prod/decrypt/tofu-dokploy/../../keys/x", v.Anahtar},
	} {
		if k := iste(y.yontem, y.yol, y.anahtar); k == 200 {
			t.Fatalf("izinsiz istek geçti: %s %s", y.yontem, y.yol)
		}
	}
	if len(gelen) != 2 {
		t.Fatalf("OpenBao'ya giden istek sayısı %d: %v", len(gelen), gelen)
	}
	for _, g := range gelen {
		if !strings.HasSuffix(g, " gercek") {
			t.Fatalf("gerçek token eklenmedi: %s", g)
		}
	}
	if v.Reddedilen() == 0 {
		t.Fatal("reddedilenler sayılmadı")
	}
}

func TestDokployVekili(t *testing.T) {
	var gelen []string
	var mu sync.Mutex
	taze := 0
	dk := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gelen = append(gelen, r.Method+" "+r.URL.Path+" "+r.Header.Get("x-api-key"))
		mu.Unlock()
		if r.Header.Get("x-api-key") != "yeni" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer dk.Close()
	anahtar := func(_ context.Context, t bool) (string, error) {
		if t {
			taze++
			return "yeni", nil
		}
		return "eski", nil
	}
	iste := func(v *vekil, yontem, yol, a string) int {
		req, _ := http.NewRequest(yontem, v.Adres+yol, nil)
		req.Header.Set("x-api-key", a)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	okur, err := dokployVekili(dk.URL, anahtar, true, func(string, ...any) {})
	if err != nil {
		t.Fatal(err)
	}
	defer okur.Kapat()
	if k := iste(okur, http.MethodGet, "/api/application.one", okur.Anahtar); k != 200 || taze != 1 {
		t.Fatalf("okuma (anahtar tazelemeli): %d, taze %d", k, taze)
	}
	for _, y := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		if k := iste(okur, y, "/api/application.update", okur.Anahtar); k != http.StatusForbidden {
			t.Fatalf("plan vekili %s geçirdi: %d", y, k)
		}
	}
	if k := iste(okur, http.MethodGet, "/baska", okur.Anahtar); k != http.StatusForbidden {
		t.Fatalf("/api dışı yol geçti")
	}
	if k := iste(okur, http.MethodGet, "/api/application.one", "yanlis"); k != http.StatusUnauthorized {
		t.Fatalf("koşu anahtarsız istek geçti")
	}
	yazar, err := dokployVekili(dk.URL, func(context.Context, bool) (string, error) { return "yeni", nil }, false, func(string, ...any) {})
	if err != nil {
		t.Fatal(err)
	}
	defer yazar.Kapat()
	if k := iste(yazar, http.MethodPost, "/api/application.update", yazar.Anahtar); k != 200 {
		t.Fatalf("uygulama vekili yazmayı geçirmedi: %d", k)
	}
	for _, g := range gelen {
		if strings.Contains(g, okur.Anahtar) || strings.Contains(g, yazar.Anahtar) {
			t.Fatalf("koşu anahtarı Dokploy'a gitti: %s", g)
		}
		if strings.HasPrefix(g, "POST") && !strings.HasSuffix(g, "yeni") {
			t.Fatalf("yazma isteği: %s", g)
		}
	}
}

func TestSifrelemeAyari(t *testing.T) {
	a := SifrelemeAyari("tofu-dokploy")
	for _, p := range []string{`key_provider "openbao"`, `key_name            = "tofu-dokploy"`,
		`transit_engine_path = "/transit/prod"`, `method "aes_gcm"`, "state {", "plan {", "enforced = true"} {
		if !strings.Contains(a, p) {
			t.Fatalf("şifreleme ayarında %q yok:\n%s", p, a)
		}
	}
	if strings.Contains(a, "unencrypted") || strings.Contains(a, "fallback") {
		t.Fatal("şifresiz yöntem ya da geri düşüş var")
	}
}

func TestSifreliMi(t *testing.T) {
	if !SifreliMi([]byte(`{"meta":{"key_provider.openbao.skylab":"x"},"encrypted_data":"abc","encryption_version":"v0"}`)) {
		t.Fatal("şifreli state tanınmadı")
	}
	if SifreliMi([]byte(`{"version":4,"serial":1,"resources":[]}`)) {
		t.Fatal("açık state şifreli sayıldı")
	}
}

func TestRcloneDogrulama(t *testing.T) {
	r := Rclone{Ayar: filepath.Join(t.TempDir(), "yok"), Hedef: "r2:kova/tofu-state"}
	if err := r.Yukle(context.Background(), "x", "dokploy/2026-12-08/101500Z-0123456789ab.tfstate"); err == nil {
		t.Fatal("ayar dosyası yokken yükleme denendi")
	}
	for _, ad := range []string{"../x", "dokploy/../../x.tfstate", "/mutlak", "dokploy/2026-12-08/x.tfstate"} {
		if err := r.Yukle(context.Background(), "x", ad); err == nil {
			t.Fatalf("geçersiz ad kabul edildi: %s", ad)
		}
	}
	ayar := filepath.Join(t.TempDir(), "rclone.conf")
	_ = os.WriteFile(ayar, []byte("x"), 0o644)
	r2 := Rclone{Ayar: ayar, Hedef: "r2:kova/tofu-state"}
	if err := r2.Yukle(context.Background(), "x", "dokploy/2026-12-08/101500Z-0123456789ab.tfstate"); err == nil {
		t.Fatal("herkesin okuyabildiği ayar dosyası kabul edildi")
	}
	if err := (Rclone{Ayar: ayar, Hedef: "https://x"}).Yukle(context.Background(), "x", "dokploy/2026-12-08/101500Z-0123456789ab.tfstate"); err == nil {
		t.Fatal("geçersiz hedef kabul edildi")
	}
}

func TestYedekSifresizStateKopyalanmaz(t *testing.T) {
	s := &sahteTofu{}
	m := sahteMotor(t, s)
	y := &sayanYedek{}
	m.Yedek = y
	_ = os.MkdirAll(m.State, 0o700)
	_ = os.WriteFile(m.statePath(), []byte(`{"version":4,"resources":[]}`), 0o600)
	m.yedekle(context.Background())
	if y.n != 0 {
		t.Fatal("şifresiz state yedeklendi")
	}
	_ = os.WriteFile(m.statePath(), []byte(`{"encrypted_data":"x","encryption_version":"v0"}`), 0o600)
	m.yedekTazele(context.Background())
	m.yedekTazele(context.Background())
	if y.n != 1 {
		t.Fatalf("tazeleme %d kez yükledi, beklenen 1", y.n)
	}
}

type sayanYedek struct{ n int }

func (s *sayanYedek) Yukle(context.Context, string, string) error { s.n++; return nil }

func TestSystemdYalitimi(t *testing.T) {
	ben, err := user.Current()
	if err != nil || ben.Uid == "0" {
		t.Skip("root olmayan kullanıcı gerekir")
	}
	dz := t.TempDir()
	sahte := filepath.Join(dz, "systemd-run")
	betik := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"" + dz + "/arglar\"\ncat > \"" + dz + "/giris\"\nexit 2\n"
	if err := os.WriteFile(sahte, []byte(betik), 0o755); err != nil {
		t.Fatal(err)
	}
	s := Systemd{Kullanici: ben.Username, Sarmalayici: "/usr/local/sbin/skylab-deployer", Gizle: "/var/lib/skylab-deployer",
		Araclar: "/var/lib/skylab-deployer/tofu/araclar", SystemdRun: sahte}
	is := Is{Icerik: filepath.Join(dz, "icerik"), Kok: filepath.Join(dz, "icerik", "tofu", "dokploy"),
		Calisma: filepath.Join(dz, "calisma"), State: filepath.Join(dz, "state"),
		Arglar: []string{"plan", "-detailed-exitcode"}, Ortam: []string{"BAO_TOKEN=kosu-anahtari", "TF_ENCRYPTION=a\nb"}}
	for _, d := range []string{is.Calisma, is.State} {
		_ = os.MkdirAll(d, 0o700)
	}
	sonuc, err := s.Calistir(context.Background(), "/var/lib/skylab-deployer/tofu/araclar/tofu-x/tofu", is)
	if err != nil {
		t.Fatal(err)
	}
	if sonuc.Kod != 2 {
		t.Fatalf("çıkış kodu taşınmadı: %d", sonuc.Kod)
	}
	b, _ := os.ReadFile(filepath.Join(dz, "arglar"))
	arglar := string(b)
	for _, p := range []string{"User=" + ben.Username, "NoNewPrivileges=yes", "ProtectSystem=strict", "IPAddressDeny=any",
		"IPAddressAllow=localhost", "CapabilityBoundingSet=", "TemporaryFileSystem=/var/lib/skylab-deployer:ro",
		"BindReadOnlyPaths=" + is.Icerik, "BindPaths=" + is.Calisma, "BindPaths=" + is.State, "--unit=skylab-ajan-okuma-tofu-",
		"tofu-sarmal", "-chdir=" + is.Kok, "-detailed-exitcode"} {
		if !strings.Contains(arglar, p) {
			t.Fatalf("systemd-run bağımsız değişkenlerinde %q yok:\n%s", p, arglar)
		}
	}
	if strings.Contains(arglar, "kosu-anahtari") || strings.Contains(arglar, "TF_ENCRYPTION") {
		t.Fatal("ortam birimin bağımsız değişkenlerine yazıldı")
	}
	g, _ := os.ReadFile(filepath.Join(dz, "giris"))
	var ortam []string
	if err := json.Unmarshal(g, &ortam); err != nil || !slices.Contains(ortam, "BAO_TOKEN=kosu-anahtari") ||
		!slices.Contains(ortam, "TMPDIR=/tmp") {
		t.Fatalf("ortam standart girişten gitmedi: %q", g)
	}
	is.Yazar = true
	if _, err := s.Calistir(context.Background(), "/x/tofu", is); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(dz, "arglar"))
	if !strings.Contains(string(b), "--unit=skylab-deployer-tofu-") {
		t.Fatal("yazan çağrının birim adı skylab-deployer-tofu- ile başlamalı")
	}
	if _, err := (Systemd{Kullanici: "root", SystemdRun: sahte}).Calistir(context.Background(), "/x/tofu", is); err == nil {
		t.Fatal("root kullanıcısıyla koşuldu")
	}
}

func TestSarmalayiciReddeder(t *testing.T) {
	for _, d := range []struct {
		arglar []string
		giris  string
	}{
		{nil, "[]\n"},
		{[]string{"tofu"}, "[]\n"},
		{[]string{"/bin/sh"}, "[]\n"},
		{[]string{"/x/tofu"}, "json değil\n"},
		{[]string{"/x/tofu"}, `["ADSIZ"]` + "\n"},
		{[]string{"/x/tofu"}, `["=x"]` + "\n"},
		{[]string{"/x/tofu"}, `[]`},
	} {
		if err := SarmalayiciCalistir(d.arglar, strings.NewReader(d.giris)); err == nil {
			t.Fatalf("kabul edildi: %v %q", d.arglar, d.giris)
		}
	}
}
