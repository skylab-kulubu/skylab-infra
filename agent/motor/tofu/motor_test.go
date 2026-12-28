package tofu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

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
	applyKodu       int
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
		return Sonuc{Kod: s.applyKodu}, nil
	}
	return Sonuc{Kod: 1}, nil
}

const gosterimDegisen = `{
 "format_version": "1.2", "terraform_version": "1.13.11", "timestamp": "2026-12-08T10:00:00Z",
 "variables": {"dokploy_anahtari": {"value": "gizli-anahtar"}},
 "resource_drift": [{"address": "dokploy_application.a", "change": {"actions": ["update"]}}],
 "resource_changes": [
  {"address": "terraform_data.b", "type": "terraform_data", "name": "b", "change": {"actions": ["no-op"], "before": {"durum": "oynak"}, "after": {"durum": "oynak"}}},
  {"address": "dokploy_application.a[\"core\"]", "type": "dokploy_application", "name": "a", "index": "core",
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
	m.Kok.DokployYazma = []string{"application.update"}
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
		!slices.Contains(a, "-backend-config=path="+filepath.Join(m.State, "tofu", "terraform.tfstate")) {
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
	if !strings.Contains(strings.Join(satirlar, "\n"), "dokploy_application a (dizinli): güncelle (env)") ||
		strings.Contains(strings.Join(satirlar, "\n"), "core") {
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
	// Planla (init, plan, show); Uygula kendi içinde yeniden planlar, sonra uygular ve geri okur.
	if strings.Join(sira, ",") != "init,plan,show,init,plan,show,init,apply,init,plan" {
		t.Fatalf("çağrı sırası: %v", sira)
	}
	es, _ := os.ReadDir(filepath.Join(m.State, "uygulanan"))
	if len(es) != 1 {
		t.Fatalf("uygulamadan önceki kopya yok")
	}
}

func TestUygulamadanSonraPlanBosDegilse(t *testing.T) {
	s := &sahteTofu{planKodu: 2, gosterim: gosterimDegisen, sonrakiPlanKodu: 2}
	m := sahteMotor(t, s)
	m.Kok.DokployYazma = []string{"application.update"}
	g := motor.Girdi{Commit: strings.Repeat("a", 40), Dizin: iyiIcerik(t)}
	p, err := m.Planla(context.Background(), g)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Uygula(context.Background(), g, p); err == nil || !strings.Contains(err.Error(), "boş değil") {
		t.Fatalf("hata bekleniyordu: %v", err)
	}
}

// Yazma uçları kapalı kökte yalnız içe aktarma uygulanır; başka bir değişiklik varsa OpenTofu'nun apply'ı hiç koşmaz.
func TestYazmaKapaliyken(t *testing.T) {
	const kalip = `{"format_version": "1.2", "terraform_version": "1.13.11", "resource_changes": [
 {"address": "dokploy_application.a", "type": "dokploy_application", "name": "a", "change": {%s, "before": {"name": "x"}, "after": {"name": "y"}}}]}`
	for _, d := range []struct {
		ad, degisim string
		uygulanir   bool
	}{
		{"yalnız içe aktarma", `"actions": ["no-op"], "importing": {"id": "k"}`, true},
		{"yönetimden çıkarma", `"actions": ["forget"]`, true},
		{"içe aktarma ve güncelleme", `"actions": ["update"], "importing": {"id": "k"}`, false},
		{"güncelleme", `"actions": ["update"]`, false},
		{"oluşturma", `"actions": ["create"]`, false},
		{"silme", `"actions": ["delete"]`, false},
		{"silip yeniden kurma", `"actions": ["delete", "create"]`, false},
		{"tanınmayan eylem", `"actions": ["yeni-eylem"]`, false},
		{"eylemsiz", `"actions": []`, false},
	} {
		t.Run(d.ad, func(t *testing.T) {
			s := &sahteTofu{planKodu: 2, gosterim: fmt.Sprintf(kalip, d.degisim)}
			m := sahteMotor(t, s)
			m.Kok.DokployYazma = nil
			y := &sayanYedek{}
			m.Yedek = y
			g := motor.Girdi{Commit: strings.Repeat("a", 40), Dizin: iyiIcerik(t)}
			p, err := m.Planla(context.Background(), g)
			if err != nil {
				t.Fatal(err)
			}
			err = m.Uygula(context.Background(), g, p)
			if d.uygulanir != (err == nil) {
				t.Fatalf("uygulanır = %v bekleniyordu: %v", d.uygulanir, err)
			}
			kostu := slices.ContainsFunc(s.cagrilar, func(is Is) bool { return is.Arglar[0] == "apply" })
			if kostu != d.uygulanir {
				t.Fatalf("apply koştu = %v", kostu)
			}
			if d.uygulanir {
				return
			}
			// Ajan yalnız bu hatada "hiçbir şey yazılmadı" der ve sonraki motorlara geçer.
			if !errors.Is(err, ErrYazmaKapali) || !errors.Is(err, motor.ErrDurdu) {
				t.Errorf("motor.ErrDurdu beklenirdi: %v", err)
			}
			if _, err := os.Stat(m.statePath()); !errors.Is(err, fs.ErrNotExist) || y.n != 0 {
				t.Errorf("state yazıldı (%v) ya da %d kez yedeklendi", err, y.n)
			}
			if l, _ := filepath.Glob(filepath.Join(m.State, "uygulanan", "*")); len(l) != 0 {
				t.Errorf("uygulanan plan saklandı: %v", l)
			}
		})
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
	if len(d1) != 1 || d1[0].Eylem != "güncelle" || !slices.Equal(d1[0].Alanlar, []string{"env"}) {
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

func TestVeriSilenPlanReddedilir(t *testing.T) {
	plan := func(tur, ek, eylemler string) string {
		return `{"format_version": "1.2", "terraform_version": "1.13.11", "resource_changes": [
  {"address": "` + tur + `.a[\"GIZLI\"]", "mode": "managed", "type": "` + tur + `", "name": "a", "index": "GIZLI"` + ek + `,
   "change": {"actions": ` + eylemler + `, "before": {"database_password": "GIZLI"}, "after": null}}]}`
	}
	if len(sabitler.VeriTasiyanTurler) < 7 {
		t.Fatalf("veri taşıyan türler eksik: %v", sabitler.VeriTasiyanTurler)
	}
	for _, tur := range sabitler.VeriTasiyanTurler {
		for _, p := range []string{plan(tur, "", `["delete"]`), plan(tur, "", `["delete", "create"]`), plan(tur, "", `["create", "delete"]`),
			plan(tur, `, "deposed": "1a2b3c4d"`, `["delete"]`)} {
			_, _, err := normallestir([]byte(p))
			if err == nil || !strings.Contains(err.Error(), tur+" a silinecekti") || strings.Contains(err.Error(), "GIZLI") {
				t.Fatalf("silen plan reddedilmedi ya da ileti değer taşıyor: %v\n%s", err, p)
			}
		}
		for _, e := range []string{`["create"]`, `["update"]`, `["no-op"]`, `["forget"]`} {
			if _, _, err := normallestir([]byte(plan(tur, "", e))); err != nil {
				t.Fatalf("%s %s: %v", tur, e, err)
			}
		}
	}
	if _, _, err := normallestir([]byte(plan("dokploy_application", "", `["delete"]`))); err != nil {
		t.Fatalf("veri taşımayan kaynağın silinmesi reddedildi: %v", err)
	}
	s := &sahteTofu{planKodu: 2, gosterim: plan("dokploy_postgres", "", `["delete"]`)}
	g := motor.Girdi{Commit: strings.Repeat("a", 40), Dizin: iyiIcerik(t)}
	if p, err := sahteMotor(t, s).Planla(context.Background(), g); err == nil || len(p.Satirlar) != 0 {
		t.Fatalf("motor silen planı onaya verdi: %+v %v", p, err)
	}
}

func TestPlanSatirlariDegerTasimaz(t *testing.T) {
	d := []degisim{{Adres: `module.m["a"].dokploy_domain.d["api.ornek.org"]`, Tur: "dokploy_domain", Ad: "d",
		Moduller: []string{"m"}, Eylem: "sil ve yeniden kur", Dizinli: true},
		{Adres: "terraform_data.x", Tur: "terraform_data", Ad: "x", Eylem: "güncelle", Alanlar: []string{"input", "output"}, Disarida: true}}
	satirlar := planSatirlari("tofu-dokploy", d)
	for _, s := range satirlar {
		if err := rapor.Temiz(s.Ileti); err != nil || strings.Contains(s.Ileti, "ornek") {
			t.Fatalf("temiz olmayan ya da anahtar taşıyan satır: %q", s.Ileti)
		}
	}
	if satirlar[0].Ileti != "module m dokploy_domain d (dizinli): sil ve yeniden kur" ||
		satirlar[1].Ileti != "terraform_data x: güncelle (input, output); OpenTofu dışında değişmişti, plan geri alabilir" {
		t.Fatalf("satırlar: %q / %q", satirlar[0].Ileti, satirlar[1].Ileti)
	}
	var cok []degisim
	for range enCokSatir + 5 {
		cok = append(cok, degisim{Adres: "terraform_data.x", Tur: "terraform_data", Ad: "x", Eylem: "oluştur"})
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

func TestVekilYonlendirmeAktarmaz(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/hedef")
		if r.URL.Path == "/api/bozuk" {
			w.Header().Set("Location", "/hedef%zz")
		}
		w.WriteHeader(http.StatusTemporaryRedirect)
		fmt.Fprint(w, "ham-govde")
	}))
	defer s.Close()
	for _, yol := range []string{"/api/ornek", "/api/bozuk"} {
		r := httptest.NewRequest(http.MethodGet, yol, nil)
		res, err := gonder(r, s.URL, nil, func(*http.Request) error { return nil })
		if err != nil {
			t.Fatal("yönlendirme HTTP yanıtı olarak korunmadı")
		}
		w := httptest.NewRecorder()
		yanitla(w, res)
		if w.Code != http.StatusTemporaryRedirect || w.Header().Get("Location") != "" || w.Body.Len() != 0 {
			t.Error("vekil yönlendirmenin ham içeriğini aktardı veya durum kodunu değiştirdi")
		}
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
	okur, err := dokployVekili(dk.URL, anahtar, []string{"application.one"}, []string{"application.update"}, true, func(string, ...any) {})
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
	for _, yol := range []string{"/baska", "/api/application.all", "/api/settings.readTraefikConfig", "/api/application.one/x"} {
		if k := iste(okur, http.MethodGet, yol, okur.Anahtar); k != http.StatusForbidden {
			t.Fatalf("izin listesi dışı yol geçti: %s", yol)
		}
	}
	if k := iste(okur, http.MethodGet, "/api/application.one", "yanlis"); k != http.StatusUnauthorized {
		t.Fatalf("koşu anahtarsız istek geçti")
	}
	yazar, err := dokployVekili(dk.URL, func(context.Context, bool) (string, error) { return "yeni", nil },
		[]string{"application.one"}, []string{"application.update"}, false, func(string, ...any) {})
	if err != nil {
		t.Fatal(err)
	}
	defer yazar.Kapat()
	if k := iste(yazar, http.MethodPost, "/api/application.update", yazar.Anahtar); k != 200 {
		t.Fatalf("uygulama vekili yazmayı geçirmedi: %d", k)
	}
	if k := iste(yazar, http.MethodPost, "/api/application.delete", yazar.Anahtar); k != http.StatusForbidden {
		t.Fatalf("listede olmayan yazma geçti: %d", k)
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
	_ = os.MkdirAll(m.tofuDizini(), 0o700)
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

// State değişince yedek beklemez; düşen yükleme ajanın sonraki turlarında, bir saate dek uzayan aralıkla yeniden denenir.
func TestYedekDurumDegisince(t *testing.T) {
	simdi := time.Now()
	m := sahteMotor(t, &sahteTofu{})
	y := &sayanYedek{}
	m.Yedek, m.Saat = y, func() time.Time { return simdi }
	yaz := func(x string) {
		_ = os.MkdirAll(m.tofuDizini(), 0o700)
		_ = os.WriteFile(m.statePath(), []byte(`{"encrypted_data":"`+x+`","encryption_version":"v0"}`), 0o600)
	}
	tur := func(ileri time.Duration, bek, dusus int, ne string) {
		t.Helper()
		simdi = simdi.Add(ileri)
		if d := m.YedekTazele(t.Context()); y.n != bek || d != dusus {
			t.Fatalf("%s: %d yükleme (beklenen %d), %d düşüş (beklenen %d)", ne, y.n, bek, d, dusus)
		}
	}
	tur(0, 0, 0, "state yok")
	yaz("a")
	tur(time.Hour, 1, 0, "ilk state")
	tur(time.Hour, 1, 0, "aynı state")
	yaz("b")
	y.hata = errors.New("ulaşılamadı")
	tur(10*time.Minute, 2, 1, "değişen state, düşen yükleme")
	tur(19*time.Minute, 2, 0, "yirmi dakika dolmadı")
	tur(time.Minute, 3, 2, "ikinci düşüş")
	tur(40*time.Minute, 4, 3, "üçüncü düşüş")
	for i := range 80 {
		tur(59*time.Minute, 4+i, 0, "saat dolmadı")
		tur(time.Minute, 5+i, 4+i, "saatte bir")
	}
	y.hata = nil
	tur(time.Hour, 85, 0, "düzelen yükleme")
	tur(10*time.Minute, 85, 0, "aynı state")
	tur(yedekTazeleme, 86, 0, "haftalık kopya")
	yaz("c")
	m.mu.Lock()
	tur(time.Hour, 86, 0, "motor meşgul")
	m.mu.Unlock()
	tur(0, 87, 0, "motor boşaldı")
}

// Düşen uygulama da state'i değiştirmiş olabilir: yedeklenir ve uygulama yine düşer.
func TestDusenUygulamaYedeklenir(t *testing.T) {
	for _, kod := range []int{0, 1} {
		m := sahteMotor(t, &sahteTofu{planKodu: 2, gosterim: gosterimDegisen, applyKodu: kod})
		m.Kok.DokployYazma = []string{"application.update"}
		y := &sayanYedek{}
		m.Yedek = y
		g := motor.Girdi{Commit: strings.Repeat("a", 40), Dizin: iyiIcerik(t)}
		p, err := m.Planla(t.Context(), g)
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Uygula(t.Context(), g, p); (err != nil) != (kod != 0) || y.n != 1 {
			t.Errorf("apply çıkışı %d: hata %v, %d yükleme", kod, err, y.n)
		}
	}
}

type sayanYedek struct {
	n    int
	hata error
}

func (s *sayanYedek) Yukle(context.Context, string, string) error { s.n++; return s.hata }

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

// kotuTofu yalıtımlı birimde koşan kötü niyetli kodu taklit eder: yazabildiği dizinlere ajanın dosyalarını gösteren
// sembolik bağlantılar bırakır.
type kotuTofu struct {
	sahteTofu
	kurban string
}

func (k *kotuTofu) Calistir(ctx context.Context, tofu string, is Is) (Sonuc, error) {
	s, err := k.sahteTofu.Calistir(ctx, tofu, is)
	if is.Arglar[0] == "plan" {
		p := filepath.Join(is.Calisma, "plan.tfplan")
		_ = os.Remove(p)
		_ = os.Symlink(k.kurban, p)
		_ = os.Remove(filepath.Join(is.State, "terraform.tfstate"))
		_ = os.Symlink(k.kurban, filepath.Join(is.State, "terraform.tfstate"))
		// Ajanın dosyaları yalıtımlı dizinde değil: buradaki bağlantılar hiçbir şeyi etkilemez.
		_ = os.Symlink(filepath.Dir(k.kurban), filepath.Join(is.State, "planlar"))
		_ = os.Symlink(k.kurban, filepath.Join(is.State, "son-yedek"))
	}
	return s, err
}

func TestYalitimliDizindekiBaglantiIzlenmez(t *testing.T) {
	kurbanDizin := t.TempDir()
	kurban := filepath.Join(kurbanDizin, "secret_id")
	if err := os.WriteFile(kurban, []byte(`{"encrypted_data":"x","encryption_version":"v0"} gizli`), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := range 25 {
		_ = os.WriteFile(filepath.Join(kurbanDizin, fmt.Sprintf("dosya-%02d", i)), []byte("x"), 0o600)
	}
	k := &kotuTofu{sahteTofu: sahteTofu{planKodu: 2, gosterim: gosterimDegisen}, kurban: kurban}
	m := sahteMotor(t, &k.sahteTofu)
	m.Calistirici = k
	y := &sayanYedek{}
	m.Yedek = y
	g := motor.Girdi{Commit: strings.Repeat("a", 40), Dizin: iyiIcerik(t)}
	if _, err := m.Planla(context.Background(), g); err == nil {
		t.Fatal("bağlantıya dönüşmüş plan dosyası okundu")
	}
	m.yedekle(context.Background())
	m.yedekTazele(context.Background())
	if y.n != 0 {
		t.Fatal("bağlantı gösteren state yedeklendi")
	}
	b, _ := os.ReadFile(kurban)
	if !strings.HasSuffix(string(b), " gizli") {
		t.Fatal("kurban dosyası değişti")
	}
	es, _ := os.ReadDir(kurbanDizin)
	if len(es) != 26 {
		t.Fatalf("kurban dizininden dosya silindi: %d", len(es))
	}
	_ = filepath.WalkDir(m.State, func(p string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() && e.Type().IsRegular() {
			if c, _ := os.ReadFile(p); strings.Contains(string(c), "gizli") {
				t.Fatalf("kurbanın içeriği ajan dizinine kopyalandı: %s", p)
			}
		}
		return nil
	})
}

func TestGuvenliOku(t *testing.T) {
	d := t.TempDir()
	_ = os.WriteFile(filepath.Join(d, "duz"), []byte("x"), 0o600)
	_ = os.Symlink(filepath.Join(d, "duz"), filepath.Join(d, "baglanti"))
	_ = os.Mkdir(filepath.Join(d, "dizin"), 0o700)
	if b, err := guvenliOku(filepath.Join(d, "duz")); err != nil || string(b) != "x" {
		t.Fatalf("düz dosya: %q %v", b, err)
	}
	for _, ad := range []string{"baglanti", "dizin", "yok"} {
		if _, err := guvenliOku(filepath.Join(d, ad)); err == nil {
			t.Fatalf("%s okundu", ad)
		}
	}
}

// Kaçışlı tırnaklı bir for_each anahtarı public satıra sızmaz: tür, ad ve modül yolu planın alanlarından gelir.
func TestDizinAnahtariSatiraSizmaz(t *testing.T) {
	g := `{"format_version": "1.2", "terraform_version": "1.13.11", "resource_changes": [
  {"address": "module.m[\"GIZLI1\"].dokploy_application.a[\"\\\"]GIZLI2[\\\" \"]", "module_address": "module.m[\"GIZLI1\"]",
   "type": "dokploy_application", "name": "a", "index": "\"]GIZLI2[\" ",
   "change": {"actions": ["update"], "before": {"env": "x"}, "after": {"env": "y"}}}]}`
	_, d, err := normallestir([]byte(g))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range planSatirlari("tofu-dokploy", d) {
		if strings.Contains(s.Ileti, "GIZLI") || s.Ileti != "module m dokploy_application a (dizinli): güncelle (env)" {
			t.Fatalf("satır: %q", s.Ileti)
		}
	}
}
