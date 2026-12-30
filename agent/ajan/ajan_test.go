package ajan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/adim"
	"github.com/skylab-kulubu/skylab-infra/agent/docker"
	"github.com/skylab-kulubu/skylab-infra/agent/dokploy"
	"github.com/skylab-kulubu/skylab-infra/agent/ghcr"
	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/icerik"
	"github.com/skylab-kulubu/skylab-infra/agent/internal/sahtegithub"
	"github.com/skylab-kulubu/skylab-infra/agent/kayit"
	"github.com/skylab-kulubu/skylab-infra/agent/kilit"
	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/sunucu"
)

const (
	depoYolu   = "/repos/skylab-kulubu/skylab-infra"
	kosuNo     = 4242
	dagitimNo  = 9001
	ajanSurumu = "v0.1.0"
	uygulama   = "sky-lab-production-skymail-frontend-iarzm2"
	imaj       = "ghcr.io/skylab-kulubu/skymail-frontend"
)

var (
	sha    = sahtegithub.SHA(0xa1)
	hedef  = "sha256:" + strings.Repeat("d", 64)
	onceki = "sha256:" + strings.Repeat("e", 64)
	saat0  = time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
)

func z(dk int) string { return saat0.Add(time.Duration(dk) * time.Minute).Format(time.RFC3339) }

var adimlar = []any{map[string]any{"name": "Set up job"}}

// topluDunya sahte GitHub'a geçerli, onaylı bir toplu yayın kaydı koyar.
func topluDunya(t *testing.T, gh *sahtegithub.Sunucu) {
	t.Helper()
	kosu := map[string]any{
		"id": kosuNo, "path": ".github/workflows/toplu-yayin.yml", "event": "workflow_dispatch", "head_branch": "main",
		"head_sha": sha, "run_attempt": 1, "run_started_at": z(0),
		"repository": map[string]any{"full_name": "skylab-kulubu/skylab-infra"}, "head_repository": map[string]any{"full_name": "skylab-kulubu/skylab-infra"},
	}
	gh.Yanit[fmt.Sprintf("%s/actions/runs/%d", depoYolu, kosuNo)] = kosu
	gh.Yanit[fmt.Sprintf("%s/actions/runs/%d/attempts/1", depoYolu, kosuNo)] = kosu
	gh.Yanit[fmt.Sprintf("%s/actions/runs/%d/attempts/1/jobs", depoYolu, kosuNo)] = map[string]any{"total_count": 2, "jobs": []any{
		map[string]any{"id": 1, "name": "plan", "run_id": kosuNo, "run_attempt": 1, "status": "completed", "conclusion": "success", "created_at": z(1), "started_at": z(1), "completed_at": z(6), "runner_id": 11, "steps": adimlar},
		map[string]any{"id": 2, "name": "yayin", "run_id": kosuNo, "run_attempt": 1, "status": "in_progress", "conclusion": nil, "created_at": z(6), "started_at": z(20), "completed_at": nil, "runner_id": 12, "steps": adimlar},
	}}
	gh.Yanit[fmt.Sprintf("%s/actions/runs/%d/approvals", depoYolu, kosuNo)] = []any{map[string]any{
		"state": "approved", "user": map[string]any{"login": "yustyy", "id": 72147465}, "environments": []any{map[string]any{"name": "production"}},
	}}
	gh.Yanit[fmt.Sprintf("%s/actions/runs/%d/artifacts", depoYolu, kosuNo)] = map[string]any{"artifacts": []any{map[string]any{
		"id": 77, "name": "plan-1", "size_in_bytes": 600, "expired": false, "created_at": z(5),
		"workflow_run": map[string]any{"id": kosuNo, "head_sha": sha},
	}}}
	gh.Commitler = []any{sahtegithub.Commit(sha, sahtegithub.SHA(0xa0)), sahtegithub.Commit(sahtegithub.SHA(0xa0))}
	topluPlan(t, gh, nil)
}

// topluPlan onaylı planı ve onu gösteren kaydı koyar. degistir planın tek ürününü değiştirir.
func topluPlan(t *testing.T, gh *sahtegithub.Sunucu, degistir func(urun map[string]any)) {
	t.Helper()
	u := map[string]any{
		"ad": "skymail-frontend", "kaynak_sha": sahtegithub.SHA(0xc3), "agac": sahtegithub.SHA(0xc4),
		"hedef_ozet": hedef, "onceki_ozet": onceki, "onceki_production": sahtegithub.SHA(0xc5),
	}
	if degistir != nil {
		degistir(u)
	}
	p, _ := json.Marshal(map[string]any{
		"surum": 1, "tur": "toplu", "ortam": "production", "kosu": kosuNo, "deneme": 1, "kaynak_commit": sha,
		"ajan_surumu": ajanSurumu, "olusturma": z(4), "son_gecerlilik": saat0.Add(8 * time.Hour).Format(time.RFC3339),
		"urunler": []any{u},
		"sonra":   []any{map[string]any{"urun": u["ad"], "denetim": "dis-saglik", "saat": 6}},
	})
	gh.Zip[77] = sahtegithub.Zip(t, []string{"plan.json"}, map[string][]byte{"plan.json": p})
	yuk, _ := json.Marshal(map[string]any{"surum": 1, "kosu": kosuNo, "deneme": 1, "plan_sha256": plan.Ozet(p)})
	gh.Dagitimlar["production"] = []any{
		// GitHub'ın ortam işi için kendiliğinden açtığı kayıt: yok sayılır.
		map[string]any{"id": 8000, "sha": sha, "ref": "main", "task": "deploy", "environment": "production", "payload": map[string]any{},
			"creator": map[string]any{"login": "yustyy", "type": "User"}, "created_at": z(6)},
		map[string]any{"id": dagitimNo, "sha": sha, "ref": sha, "task": "deploy:toplu", "environment": "production", "payload": json.RawMessage(yuk),
			"creator": map[string]any{"login": "skylab-release[bot]", "type": "Bot"}, "created_at": z(21)},
	}
}

// sunucuDunyasi sahte Dokploy, Docker ve GHCR'dır; GET/HEAD dışı her isteği sayar.
type sunucuDunyasi struct {
	mu       sync.Mutex
	ozet     string // koşan ve :production özeti
	alan     string // Dokploy imaj alanı
	dagitim  string // son Dokploy dağıtımının durumu
	swarm    string // Swarm güncelleme durumu
	yazimlar []string
}

func (d *sunucuDunyasi) say(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		d.yazimlar = append(d.yazimlar, r.Method+" "+r.URL.Path)
		return true
	}
	return false
}

func (d *sunucuDunyasi) sunucular(t *testing.T) (dokploySrv, dockerSrv, ghcrSrv, saglikSrv *httptest.Server) {
	yaz := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	dokploySrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.say(r) || r.Header.Get("x-api-key") != "dokploy-anahtari" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/api/project.all":
			yaz(w, []any{map[string]any{"name": "SKY LAB Production", "projectId": "p", "environments": []any{
				map[string]any{"name": "production", "environmentId": "e", "isDefault": true, "applications": []any{
					map[string]any{"applicationId": "app-x", "name": "başka"},
					map[string]any{"applicationId": "app-sf", "name": "skymail-frontend"},
				}},
			}}})
		case "/api/application.one":
			switch r.URL.Query().Get("applicationId") {
			case "app-x":
				yaz(w, map[string]any{"applicationId": "app-x", "name": "başka", "environmentId": "e", "appName": "baska", "serverId": nil})
			case "app-sf":
				yaz(w, map[string]any{"applicationId": "app-sf", "name": "skymail-frontend", "environmentId": "e", "serverId": nil,
					"appName": uygulama, "dockerImage": d.alan, "sourceType": "docker",
					"username": nil, "registryUrl": "", "env": "GIZLI_DEGER=${{vault:x}}"})
			default:
				http.NotFound(w, r)
			}
		case "/api/deployment.all":
			if r.URL.Query().Get("applicationId") != "app-sf" {
				t.Error("yanlış uygulamanın dağıtımı okundu")
			}
			yaz(w, []any{map[string]any{"status": d.dagitim, "createdAt": "2026-12-08T10:40:00.000Z"}, map[string]any{"status": "done", "createdAt": "2026-12-01T10:00:00.000Z"}})
		default:
			http.NotFound(w, r)
		}
	}))
	dockerSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.say(r) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch {
		case r.URL.Path == "/services/"+uygulama:
			yaz(w, map[string]any{"Spec": map[string]any{"TaskTemplate": map[string]any{"ContainerSpec": map[string]any{"Image": imaj + "@" + d.ozet}}}, "UpdateStatus": map[string]any{"State": d.swarm}})
		case r.URL.Path == "/tasks":
			yaz(w, []any{map[string]any{"Status": map[string]any{"ContainerStatus": map[string]any{"ContainerID": "kap1"}}}})
		case r.URL.Path == "/containers/kap1/json":
			yaz(w, map[string]any{"Image": "sha256:yerel", "State": map[string]any{"Health": map[string]any{"Status": "healthy"}}})
		case r.URL.Path == "/images/sha256:yerel/json":
			yaz(w, map[string]any{"RepoDigests": []any{imaj + "@" + d.ozet}})
		default:
			http.NotFound(w, r)
		}
	}))
	ghcrSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.say(r) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.URL.Path == "/token" {
			yaz(w, map[string]any{"token": "anonim"})
			return
		}
		w.Header().Set("Docker-Content-Digest", d.ozet)
	}))
	saglikSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.say(r)
	}))
	for _, s := range []*httptest.Server{dokploySrv, dockerSrv, ghcrSrv, saglikSrv} {
		t.Cleanup(s.Close)
	}
	return
}

type sabitIz string

func (s sabitIz) ProductionKonusu(context.Context, string) (string, error) { return string(s), nil }

type bosBirimler struct{}

func (bosBirimler) Etkin(context.Context) ([]kilit.Birim, error) { return nil, nil }

// saglikYonlendir katalogdaki sağlık adresini sahte sunucuya çevirir.
type saglikYonlendir struct{ adres string }

func (s saglikYonlendir) Kod(ctx context.Context, _ string) (int, error) {
	return sunucu.HTTPSaglik{}.Kod(ctx, s.adres)
}

// Derleme: sayfa her zaman yayının kaynağından.
func (saglikYonlendir) Derleme(context.Context, string) (string, error) {
	return sahtegithub.SHA(0xc3), nil
}

func kur(t *testing.T) (*Ajan, *sahtegithub.Sunucu, *sunucuDunyasi, *bytes.Buffer, *time.Time) {
	t.Helper()
	gh := sahtegithub.Yeni(t)
	gh.Jeton = "j"
	topluDunya(t, gh)
	d := &sunucuDunyasi{ozet: onceki, alan: imaj + ":production", dagitim: "done", swarm: "completed"}
	dp, dk, gc, sg := d.sunucular(t)
	g, err := gunluk.Ac(filepath.Join(t.TempDir(), "gunluk"))
	if err != nil {
		t.Fatal(err)
	}
	simdi := saat0.Add(30 * time.Minute)
	saat := func() time.Time { return simdi }
	g.Saat = saat
	ist := &github.Istemci{Taban: gh.URL, Jeton: github.SabitJeton("j"), Sahip: "skylab-kulubu", Depo: "skylab-infra"}
	pl := filepath.Join(t.TempDir(), "locks")
	_ = os.WriteFile(pl, nil, 0o600)
	dokp := &dokploy.Istemci{Taban: dp.URL, Anahtar: func(context.Context, bool) (string, error) { return "dokploy-anahtari", nil }}
	var cikti bytes.Buffer
	a := &Ajan{
		GitHub:      ist,
		Dogrulayici: &kayit.Dogrulayici{GitHub: ist, Gunluk: g, AjanSurumu: ajanSurumu, Saat: saat},
		Gunluk:      g,
		Kapilar:     kilit.Kapilar{Birimler: bosBirimler{}, ProcLocks: pl, RotatorKilidi: filepath.Join(t.TempDir(), "yok")},
		OrtakKilit:  filepath.Join(t.TempDir(), "skylab-yayin.lock"),
		ProcLocks:   pl,
		Dokploy:     dokp,
		Denetci: &sunucu.Denetci{Dokploy: dokp, Docker: &docker.Istemci{Taban: dk.URL}, GHCR: &ghcr.Istemci{Taban: gc.URL},
			Saglik: saglikYonlendir{sg.URL}, Isaret: saglikYonlendir{}, Iz: sabitIz("Yayın: main production'a — skymail-frontend (toplu 8 Aralık)")},
		Tam:   &rapor.TamGunluk{Dizin: filepath.Join(t.TempDir(), "log")},
		Cikti: &cikti,
		Saat:  saat,
	}
	return a, gh, d, &cikti, &simdi
}

// Kabul: gölge kipte yazım çağrısı sayısı 0 (GitHub, Dokploy, Docker, GHCR); özet satırlarında IP, e-posta ya da değer yok.
func TestGolgeKipUctanUca(t *testing.T) {
	a, gh, d, cikti, simdi := kur(t)
	ctx := context.Background()

	// 1. Yayın öncesi: kayıt doğrulanır, hazırlık geçer, uygulama gölgede atlanır, doğrulama sihirbazı bekler.
	islenen := a.Yokla(ctx)
	if len(islenen) != 1 || islenen[0] != dagitimNo {
		t.Fatalf("işlenen %v\n%s", islenen, cikti)
	}
	k, _ := a.Gunluk.Kayit(dagitimNo)
	if b, _ := k.Bilgi(); b.Durum != gunluk.DurumSuruyor {
		t.Fatalf("durum %q\n%s", b.Durum, cikti)
	}
	if s, _, _ := k.SonAdim("uygula-skymail-frontend"); s.Sonuc != gunluk.SonucAtlandi {
		t.Fatalf("uygula %+v", s)
	}
	if !strings.Contains(cikti.String(), "hedef özet bekleniyor") {
		t.Fatalf("bekleme yazılmadı:\n%s", cikti)
	}
	// GitHub'ın ortam kaydı yok sayıldı, günlüğe girmedi.
	if b, _ := a.Gunluk.DagitimIslendi(8000); b {
		t.Fatal("GitHub'ın ortam kaydı günlüğe girdi")
	}

	// 2. Sihirbaz yayını yapıyor: görevler hedef özete geçti ama Swarm güncellemesi ve Dokploy dağıtımı sürüyor.
	// Ajan bunu düşüş saymaz, bekler.
	d.mu.Lock()
	d.ozet, d.alan, d.swarm, d.dagitim = hedef, imaj+"@"+hedef, "updating", "running"
	d.mu.Unlock()
	*simdi = simdi.Add(10 * time.Minute)
	a.SurenleriSur(ctx, nil)
	if b, _ := k.Bilgi(); b.Durum != gunluk.DurumSuruyor || !strings.Contains(cikti.String(), "dağıtım sürüyor") {
		t.Fatalf("geçici durum düşüş sayıldı: %q\n%s", b.Durum, cikti)
	}
	// 3. Sihirbaz bitirdi.
	d.mu.Lock()
	d.swarm, d.dagitim = "completed", "done"
	d.mu.Unlock()
	*simdi = simdi.Add(10 * time.Minute)
	a.SurenleriSur(ctx, nil)
	if b, _ := k.Bilgi(); b.Durum != gunluk.DurumBitti {
		t.Fatalf("durum %q\n%s", b.Durum, cikti)
	}
	if strings.Contains(cikti.String(), "KALDI") {
		t.Fatalf("kalan denetim var:\n%s", cikti)
	}
	// Yeniden yoklama aynı kaydı ikinci kez işlemez.
	if n := a.Yokla(ctx); len(n) != 0 {
		t.Fatalf("ikinci yoklama %v", n)
	}

	// 4. Altı saat sonra dış sağlık sonra denetimi.
	*simdi = simdi.Add(6 * time.Hour)
	a.SonraKos(ctx)
	if isler, _ := k.Sonra(); len(isler) != 1 || isler[0].Durum != gunluk.SonraTamam {
		t.Fatalf("sonra %+v", isler)
	}

	// Yazım sayısı 0.
	if gh.YazimSayisi() != 0 || len(d.yazimlar) != 0 {
		t.Fatalf("gölge kipte yazım: GitHub %v, sunucu %v", gh.Yazimlar, d.yazimlar)
	}
	// Ortak kilit alınmadı (dosya oluşmadı).
	if _, err := os.Stat(a.OrtakKilit); err == nil {
		t.Fatal("gölge kip ortak kilit dosyasını oluşturdu")
	}
	// Satırlar: izinli biçim; IP, e-posta, değer, Dokploy'un ortam değişkeni yok.
	ip := regexp.MustCompile(`[0-9]{1,3}(\.[0-9]{1,3}){3}`)
	for _, satir := range strings.Split(strings.TrimSpace(cikti.String()), "\n") {
		if ip.MatchString(satir) || strings.ContainsAny(satir, "@=") || strings.Contains(satir, "GIZLI") || strings.Contains(satir, "dokploy-anahtari") {
			t.Errorf("satır: %q", satir)
		}
	}
	t.Logf("çıktı:\n%s", cikti)
}

func TestGolgeKipReddedilenKayit(t *testing.T) {
	a, gh, d, cikti, _ := kur(t)
	// Onay yok.
	gh.Yanit[fmt.Sprintf("%s/actions/runs/%d/approvals", depoYolu, kosuNo)] = []any{}
	if n := a.Yokla(context.Background()); len(n) != 0 {
		t.Fatalf("reddedilmesi gereken kayıt işlendi %v", n)
	}
	k, err := a.Gunluk.Kayit(dagitimNo)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := k.Bilgi(); b.Durum != gunluk.DurumReddedildi || b.Neden != "onay" {
		t.Fatalf("%+v", b)
	}
	if !strings.Contains(cikti.String(), "kayıt reddedildi") || gh.YazimSayisi() != 0 || len(d.yazimlar) != 0 {
		t.Fatalf("çıktı %s, yazım %v %v", cikti, gh.Yazimlar, d.yazimlar)
	}
	// Reddedilen kayıt her yoklamada yeniden raporlanmaz.
	cikti.Reset()
	a.Yokla(context.Background())
	if cikti.Len() != 0 {
		t.Fatalf("yeniden raporlandı: %s", cikti)
	}
}

func TestGolgeKipHazirlikDuserse(t *testing.T) {
	a, gh, d, cikti, _ := kur(t)
	// Araya başka bir yayın girmiş: :production plandaki yayın öncesi özet değil.
	d.ozet = "sha256:" + strings.Repeat("9", 64)
	a.Yokla(context.Background())
	k, _ := a.Gunluk.Kayit(dagitimNo)
	if b, _ := k.Bilgi(); b.Durum != gunluk.DurumKaldi {
		t.Fatalf("durum %q\n%s", b.Durum, cikti)
	}
	if !strings.Contains(cikti.String(), "araya yayın girmiş olabilir") || gh.YazimSayisi() != 0 || len(d.yazimlar) != 0 {
		t.Fatalf("%s", cikti)
	}
}

func TestGolgeKipElleKurtarilanKayit(t *testing.T) {
	a, gh, d, cikti, _ := kur(t)
	a.Yokla(context.Background()) // doğrulama sihirbazı bekliyor
	_ = os.WriteFile(filepath.Join(a.Gunluk.Kok, fmt.Sprint(dagitimNo), "elle-kurtarildi"), []byte("tamamlandi\n"), 0o600)
	a.SurenleriSur(context.Background(), nil)
	k, _ := a.Gunluk.Kayit(dagitimNo)
	if b, _ := k.Bilgi(); b.Durum != gunluk.DurumElleKurtarildi {
		t.Fatalf("durum %q\n%s", b.Durum, cikti)
	}
	if gh.YazimSayisi() != 0 || len(d.yazimlar) != 0 {
		t.Fatal("elle kurtarılmış kayıtta yazım")
	}
}

// Sihirbaz ajandan önce terfi ettirdiyse (gölge kipte ajan kaydı en geç bir yoklama sonra alır) hazırlık bilgiyle
// geçer, doğrulama yine yapılır.
func TestGolgeKipSihirbazOnde(t *testing.T) {
	a, gh, d, cikti, _ := kur(t)
	d.ozet, d.alan = hedef, imaj+"@"+hedef
	a.Yokla(context.Background())
	k, _ := a.Gunluk.Kayit(dagitimNo)
	if b, _ := k.Bilgi(); b.Durum != gunluk.DurumBitti {
		t.Fatalf("durum %q\n%s", b.Durum, cikti)
	}
	if !strings.Contains(cikti.String(), "sihirbaz önde") || gh.YazimSayisi() != 0 || len(d.yazimlar) != 0 {
		t.Fatalf("%s", cikti)
	}
}

// Dokploy'a o an ulaşılamıyorsa (yeniden başlama, anahtar dönüşü) kayıt düşmez, bekler.
func TestGolgeKipDokployGeciciYok(t *testing.T) {
	a, _, _, cikti, _ := kur(t)
	a.Dokploy = &dokploy.Istemci{Taban: "http://127.0.0.1:1", Anahtar: func(context.Context, bool) (string, error) { return "x", nil }}
	a.Yokla(context.Background())
	k, _ := a.Gunluk.Kayit(dagitimNo)
	if b, _ := k.Bilgi(); b.Durum != gunluk.DurumSuruyor || !strings.Contains(cikti.String(), "Dokploy API'sine ulaşılamıyor") {
		t.Fatalf("durum %q\n%s", b.Durum, cikti)
	}
}

type sahteIcerik struct {
	dizin string
	hata  error
	n     int
}

func (s *sahteIcerik) Hazirla(context.Context, string) (string, error) {
	s.n++
	return s.dizin, s.hata
}

type girdiMotoru struct{ girdiler []motor.Girdi }

func (m *girdiMotoru) Ad() string { return "deneme" }
func (m *girdiMotoru) Planla(_ context.Context, g motor.Girdi) (motor.Plan, error) {
	m.girdiler = append(m.girdiler, g)
	return motor.Plan{Motor: "deneme", Bos: true}, nil
}
func (m *girdiMotoru) Uygula(context.Context, motor.Girdi, motor.Plan) error { return nil }
func (m *girdiMotoru) Drift(ctx context.Context, g motor.Girdi) (motor.Plan, error) {
	return m.Planla(ctx, g)
}

// Ayar planı motorlara onaylı commit'in içeriğini verir; içerik alınamazsa kısa süre bekler, kurallara uymayan
// arşivde hemen durur.
func TestAyarPlaniIcerikVerir(t *testing.T) {
	a, _, _, _, simdi := kur(t)
	m := &girdiMotoru{}
	ic := &sahteIcerik{dizin: "/icerik/" + sha}
	a.Motorlar, a.Icerik = []motor.Motor{m}, ic
	b := gunluk.Bilgi{ID: 1, Tur: politika.Plan, Kosu: 7, Deneme: 1, SHA: sha, Alindi: *simdi}
	if _, err := a.planAdimi(1, b).Kos(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(m.girdiler) != 1 || m.girdiler[0].Dizin != "/icerik/"+sha || m.girdiler[0].Commit != sha {
		t.Fatalf("motorun girdisi: %+v", m.girdiler)
	}
	ic.hata = errors.New("ağ")
	b.Kosu = 8
	_, err := a.planAdimi(1, b).Kos(context.Background())
	var bk *adim.Bekle
	if !errors.As(err, &bk) {
		t.Fatalf("geçici hatada beklemeli: %v", err)
	}
	*simdi = simdi.Add(2 * time.Hour)
	if _, err := a.planAdimi(1, b).Kos(context.Background()); err == nil || errors.As(err, &bk) {
		t.Fatalf("süre dolunca düşmeli: %v", err)
	}
	*simdi = simdi.Add(-2 * time.Hour)
	ic.hata = fmt.Errorf("%w: x", icerik.ErrArsiv)
	if _, err := a.planAdimi(1, b).Kos(context.Background()); err == nil || errors.As(err, &bk) {
		t.Fatalf("kurallara uymayan arşivde hemen düşmeli: %v", err)
	}
	if len(m.girdiler) != 1 {
		t.Fatalf("içeriksiz plan hesaplandı")
	}
}

// Dış adresi olmayan ürünün sonraki sağlık denetimi görevlere bakar: sağlıksızsa düşer, o an ölçülemiyorsa ertesi gün
// yeniden koşar. Bakmadan geçmez.
func TestSonraDisAdresYok(t *testing.T) {
	for saglik, durum := range map[string]string{"healthy": gunluk.SonraTamam, "unhealthy": gunluk.SonraKaldi, "yok": gunluk.SonraKaldi,
		"starting": gunluk.SonraBekliyor, "": gunluk.SonraBekliyor} {
		a, _, _, cikti, simdi := kur(t)
		a.Denetci.Docker = tekGorev(saglik)
		k, err := a.Gunluk.Sahiplen(gunluk.Bilgi{ID: 9100, Tur: politika.Toplu, Kosu: 1, Deneme: 1, Kip: gunluk.KipGolge}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := k.SonraEkle(*simdi, []gunluk.SonraTanim{{Urun: "skymail-backend", Denetim: "dis-saglik", Saat: 0}}); err != nil {
			t.Fatal(err)
		}
		a.SonraKos(t.Context())
		if isler, _ := k.Sonra(); len(isler) != 1 || isler[0].Durum != durum || isler[0].Deneme != 1 || !strings.Contains(cikti.String(), "dış sağlık denetlenmedi") {
			t.Errorf("%q: %+v\n%s", saglik, isler, cikti)
		}
	}
}

// tekGorev sağlığı verilen tek görevdir; boşsa docker okunamaz.
type tekGorev string

func (tekGorev) Servis(context.Context, string) (docker.Servis, error) { return docker.Servis{}, nil }

func (g tekGorev) KosanGorevler(context.Context, string, string) ([]docker.Gorev, error) {
	if g == "" {
		return nil, errors.New("docker: yok")
	}
	return []docker.Gorev{{Ozet: onceki, Saglik: string(g)}}, nil
}
