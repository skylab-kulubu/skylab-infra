package ajan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/docker"
	"github.com/skylab-kulubu/skylab-infra/agent/dokploy"
	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/internal/sahtegithub"
	"github.com/skylab-kulubu/skylab-infra/agent/kayit"
	"github.com/skylab-kulubu/skylab-infra/agent/kilit"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/sunucu"
	"github.com/skylab-kulubu/skylab-infra/agent/uygula"
)

const (
	anahtar = "dokploy-anahtari"
	alanOn  = imaj + ":production"
)

// surecOldu testte ajan sürecinin aniden ölmesidir.
type surecOldu struct{}

// canliDunya sahte bir production'dır: Dokploy gerçek HTTP istemcisiyle konuşulan bir sunucudur ve dağıtımı istekten
// sonra kendi başına sürdürür; toplu yayının yazdığı durumlar da burada oynanır.
type canliDunya struct {
	t     *testing.T
	a     *Ajan
	gh    *sahtegithub.Sunucu
	cikti *bytes.Buffer
	urun  politika.Urun
	simdi time.Time
	uyku  func() // her beklemede (saat ilerledikten sonra)

	dagitinca func() // dağıtım isteği gelince
	acilinca  func() // dağıtımın yeni görevleri açılınca

	prod, alan, kosan, konu string
	tanim                   string      // Swarm servis tanımının imajı
	bozuk                   func() bool // site dışarıdan 503 veriyor
	kotu                    string      // bu özet dağıtılınca görev sağlıklı olmaz
	dagitimlar              []map[string]any
	bitis                   time.Time
	suren                   string
	imajIstekleri           []string
	dagitIstekleri          int
	dokployKapali           bool
	bekleyen                bool      // istek kuyrukta, sırası gelmedi
	mesgul                  time.Time // ortak kuyrukta başka bir uygulamanın işi bu ana dek koşuyor
	disKesik                time.Time // bu ana dek siteye dışarıdan bağlanılamıyor
	yeniden                 time.Time // bu ana dek görevlerden birinin kabı yok (yeniden başlıyor)

	durumlar  []map[string]any // eskiden yeniye
	kontroler []map[string]any
	durumKodu int  // 0 değilse durum yazımı bu kodla düşer
	yanitYok  bool // durum yazılır ama yanıtı ulaşmaz
	postalar  []string
}

func yeniCanli(t *testing.T) *canliDunya {
	t.Helper()
	a, gh, _, cikti, _ := kur(t)
	u, _ := politika.UrunBul("skymail-frontend")
	w := &canliDunya{t: t, gh: gh, cikti: cikti, urun: u, simdi: saat0.Add(30 * time.Minute), prod: onceki, alan: alanOn, tanim: alanOn, kosan: onceki,
		konu:       "Yayın: önceki (toplu 1)",
		dagitimlar: []map[string]any{{"status": "done", "createdAt": "2026-12-01T10:00:00.000Z"}}}
	dp := httptest.NewServer(http.HandlerFunc(w.dokploy))
	t.Cleanup(dp.Close)
	gonderen := httptest.NewServer(http.HandlerFunc(w.github))
	t.Cleanup(gonderen.Close)
	w.ajan(a, dp.URL, gonderen.URL)
	return w
}

func (w *canliDunya) saat() time.Time { return w.simdi }

func (w *canliDunya) uyu(ctx context.Context, d time.Duration) error {
	w.simdi = w.simdi.Add(d)
	if w.uyku != nil {
		w.uyku()
	}
	return ctx.Err()
}

// ajan canlı kipte bir ajan kurar. Aynı günlük üzerinde yeniden çağrılması ajanın yeniden başlamasıdır.
func (w *canliDunya) ajan(a *Ajan, dokployAdresi, githubAdresi string) {
	dokp := &dokploy.Istemci{Taban: dokployAdresi, Anahtar: func(context.Context, bool) (string, error) { return anahtar, nil }}
	yazan := &github.Istemci{Taban: githubAdresi, Jeton: github.SabitJeton("j"), Sahip: "skylab-kulubu", Depo: "skylab-infra"}
	a.Gunluk.Saat = w.saat
	a.Dogrulayici.Saat = w.saat
	a.Dokploy = dokp
	a.Denetci = &sunucu.Denetci{Dokploy: dokp, Docker: w, GHCR: w, Saglik: w, Isaret: w, Iz: w}
	a.Saat = w.saat
	sahip := a.OrtakKilit + ".sahip"
	a.Canli = &Canli{Urunler: []string{"skymail-frontend"}, GitHub: yazan, Dokploy: dokp, Sureler: uygula.UrunSureleri,
		Uyari: rapor.RotatorUyarisi{Komut: func(_ context.Context, _ string, arg []string, girdi []byte) error {
			w.postalar = append(w.postalar, strings.Join(arg, " ")+"\n"+string(girdi))
			return nil
		}},
		SahipDosyasi: sahip, Bekleme: kilit.Bekleme{Aralik: 30 * time.Second, EnCok: 60 * time.Minute, Uyu: w.uyu, Saat: w.saat}, Uyu: w.uyu}
	w.a = a
}

// yenidenBaslat ajanı aynı günlükle baştan kurar (bellekte hiçbir şey kalmaz).
func (w *canliDunya) yenidenBaslat() {
	e := w.a
	y := &Ajan{GitHub: e.GitHub, Dogrulayici: &kayit.Dogrulayici{GitHub: e.Dogrulayici.GitHub, Gunluk: e.Gunluk, AjanSurumu: ajanSurumu, Saat: w.saat},
		Gunluk: e.Gunluk, Kapilar: e.Kapilar, OrtakKilit: e.OrtakKilit, ProcLocks: e.ProcLocks, Dokploy: e.Dokploy, Denetci: e.Denetci,
		Canli: e.Canli, Tam: e.Tam, Cikti: w.cikti, Saat: w.saat, Sahip: e.Sahip, GocKabi: e.GocKabi, urunler: e.urunler}
	w.a = y
}

func (w *canliDunya) ilerle() {
	if w.bekleyen && !w.simdi.Before(w.mesgul) {
		w.bekleyen = false
		w.dagitimlar = append([]map[string]any{{"status": "running", "createdAt": w.simdi.UTC().Format("2006-01-02T15:04:05.000Z")}}, w.dagitimlar...)
		w.bitis, w.suren = w.simdi.Add(time.Minute), strings.TrimPrefix(w.alan, w.urun.Imaj+"@")
	}
	if w.suren == "" || w.simdi.Before(w.bitis) {
		return
	}
	w.dagitimlar[0]["status"], w.kosan, w.tanim, w.suren = "done", w.suren, w.urun.Imaj+"@"+w.suren, ""
	if w.acilinca != nil {
		w.acilinca()
	}
}

func (w *canliDunya) dokploy(rw http.ResponseWriter, r *http.Request) {
	w.ilerle()
	yaz := func(v any) { _ = json.NewEncoder(rw).Encode(v) }
	if r.Header.Get("x-api-key") != anahtar || w.dokployKapali {
		rw.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	g := map[string]any{}
	if r.Method == http.MethodPost {
		_ = json.NewDecoder(r.Body).Decode(&g)
		if g["applicationId"] != "app-sf" {
			w.t.Errorf("başka uygulamaya yazıldı: %v", g["applicationId"])
		}
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /api/project.all":
		yaz([]any{map[string]any{"name": "SKY LAB Production", "projectId": "p", "environments": []any{
			map[string]any{"name": "production", "environmentId": "e", "isDefault": true, "applications": []any{map[string]any{"applicationId": "app-sf", "name": w.urun.Ad}}},
		}}})
	case "GET /api/application.one":
		yaz(map[string]any{"applicationId": "app-sf", "name": w.urun.Ad, "environmentId": "e", "serverId": nil, "appName": w.urun.Uygulama,
			"dockerImage": w.alan, "sourceType": "docker", "username": nil, "registryUrl": "", "env": "GIZLI_DEGER=${{vault:x}}"})
	case "GET /api/deployment.all":
		yaz(w.dagitimlar)
	case "POST /api/application.saveDockerProvider":
		w.alan = fmt.Sprint(g["dockerImage"])
		w.imajIstekleri = append(w.imajIstekleri, w.alan)
		yaz(true)
	case "POST /api/application.deploy":
		w.dagitIstekleri++
		w.bekleyen = true
		if w.dagitinca != nil {
			w.dagitinca()
		}
		w.ilerle()
		yaz(true)
	case "GET /api/deployment.queueList":
		l := []any{}
		if w.simdi.Before(w.mesgul) {
			l = append(l, map[string]any{"state": "active", "data": map[string]any{"applicationId": "app-baska"}})
		}
		if w.bekleyen {
			l = append(l, map[string]any{"state": "waiting", "data": map[string]any{"applicationId": "app-sf"}})
		}
		if w.suren != "" {
			l = append(l, map[string]any{"state": "active", "data": map[string]any{"applicationId": "app-sf"}})
		}
		yaz(l)
	case "POST /api/application.cleanQueues":
		w.bekleyen = false
		yaz(true)
	default:
		w.t.Errorf("beklenmeyen Dokploy isteği %s %s", r.Method, r.URL.Path)
		http.NotFound(rw, r)
	}
}

// github ajanın durum ve check run yazdığı uçtur.
func (w *canliDunya) github(rw http.ResponseWriter, r *http.Request) {
	yaz := func(v any) { _ = json.NewEncoder(rw).Encode(v) }
	govde, _ := io.ReadAll(r.Body)
	g := map[string]any{}
	_ = json.Unmarshal(govde, &g)
	switch r.Method + " " + r.URL.Path {
	case fmt.Sprintf("GET %s/deployments/%d/statuses", depoYolu, dagitimNo):
		l := slices.Clone(w.durumlar)
		slices.Reverse(l)
		if l == nil {
			l = []map[string]any{}
		}
		yaz(l)
	case fmt.Sprintf("POST %s/deployments/%d/statuses", depoYolu, dagitimNo):
		if w.durumKodu != 0 {
			rw.WriteHeader(w.durumKodu)
			return
		}
		w.durum("skylab-deployer[bot]", fmt.Sprint(g["state"]), fmt.Sprint(g["description"]))
		if w.yanitYok {
			rw.WriteHeader(http.StatusBadGateway)
			return
		}
		rw.WriteHeader(http.StatusCreated)
		yaz(map[string]any{})
	case "POST " + depoYolu + "/check-runs":
		w.kontroler = append(w.kontroler, g)
		rw.WriteHeader(http.StatusCreated)
		yaz(map[string]any{})
	default:
		w.t.Errorf("beklenmeyen GitHub isteği %s %s", r.Method, r.URL.Path)
		http.NotFound(rw, r)
	}
}

func (w *canliDunya) durum(kim, durum, aciklama string) {
	w.durumlar = append(w.durumlar, map[string]any{"id": len(w.durumlar) + 1, "state": durum, "description": aciklama,
		"creator": map[string]any{"login": kim, "type": "Bot", "id": len(kim)}, "created_at": w.simdi.UTC().Format(time.RFC3339)})
}

// terfi toplu yayının yaptıklarıdır: production dalı ve GHCR ilerler, kayda "terfi tamam" yazılır.
func (w *canliDunya) terfi() {
	w.prod, w.konu = hedef, fmt.Sprintf("Yayın: main production'a (toplu %d)", kosuNo)
	w.durum("skylab-release[bot]", "in_progress", "terfi tamam")
}

func (w *canliDunya) Servis(context.Context, string) (docker.Servis, error) {
	w.ilerle()
	return docker.Servis{Imaj: w.tanim, Guncelleme: "completed"}, nil
}

func (w *canliDunya) KosanGorevler(context.Context, string, string) ([]docker.Gorev, error) {
	w.ilerle()
	s := "healthy"
	if w.kosan == w.kotu {
		s = "unhealthy"
	}
	g := []docker.Gorev{{Ozet: w.kosan, Saglik: s}, {Ozet: w.kosan, Saglik: s}}
	if w.simdi.Before(w.yeniden) {
		g[1] = docker.Gorev{Saglik: docker.KapYok}
	}
	return g, nil
}
func (w *canliDunya) Ozet(context.Context, string, string) (string, error)     { return w.prod, nil }
func (w *canliDunya) ProductionKonusu(context.Context, string) (string, error) { return w.konu, nil }
func (w *canliDunya) Derleme(context.Context, string) (string, error) {
	if w.kosan == hedef {
		return sahtegithub.SHA(0xc3), nil
	}
	return strings.Repeat("b", 40), nil
}
func (w *canliDunya) Kod(context.Context, string) (int, error) {
	if w.simdi.Before(w.disKesik) {
		return 0, errors.New("dial tcp 192.0.2.7:443")
	}
	if w.bozuk != nil && w.bozuk() {
		return 503, nil
	}
	return w.urun.SaglikKod, nil
}

// tur ajanın bir yoklama turudur. Süreç turda ölürse doğru döner.
func (w *canliDunya) tur() (oldu bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(surecOldu); !ok {
				panic(r)
			}
			oldu = true
			// Ölen sürecin kilidini çekirdek bırakır. Testte süreç aynı olduğundan kilit dosyası yenilenir.
			_ = os.Remove(w.a.OrtakKilit)
		}
	}()
	w.simdi = w.simdi.Add(30 * time.Second)
	w.a.SurenleriSur(w.t.Context(), w.a.Yokla(w.t.Context()))
	return false
}

func (w *canliDunya) kayit() (*gunluk.Kayit, gunluk.Bilgi) {
	w.t.Helper()
	k, err := w.a.Gunluk.Kayit(dagitimNo)
	if err != nil {
		w.t.Fatal(err)
	}
	b, err := k.Bilgi()
	if err != nil {
		w.t.Fatal(err)
	}
	return k, b
}

func (w *canliDunya) durumDizisi() string {
	var l []string
	for _, d := range w.durumlar {
		l = append(l, fmt.Sprintf("%s: %s", d["state"], d["description"]))
	}
	return strings.Join(l, " | ")
}

// bek kaydın, production'ın ve GitHub'a giden son sözün halini denetler.
func (w *canliDunya) bek(durum, alan, kosan, durumlar string) {
	w.t.Helper()
	_, b := w.kayit()
	if b.Durum != durum || w.alan != alan || w.kosan != kosan || w.durumDizisi() != durumlar {
		w.t.Fatalf("kayıt %q, alan %s, koşan %s\ndurumlar %s\nbeklenen %s\n%s", b.Durum, w.alan, rapor.KisaOzet(w.kosan), w.durumDizisi(), durumlar, w.cikti)
	}
	// Dışarı giden hiçbir metinde IP, e-posta, anahtar ya da ortam değeri yok.
	kontrol, _ := json.Marshal(w.kontroler)
	disari := w.cikti.String() + w.durumDizisi() + string(kontrol) + strings.Join(w.postalar, "\n")
	if m := regexp.MustCompile(`[0-9]{1,3}(\.[0-9]{1,3}){3}|@|GIZLI|dokploy-anahtari|` + strings.Repeat("d", 20)).FindString(disari); m != "" {
		w.t.Fatalf("dışarı giden metinde %q var:\n%s", m, disari)
	}
	// Kilit her durumda bırakılmıştır.
	if k, err := kilit.Dene(w.a.OrtakKilit); err != nil {
		w.t.Fatalf("ortak kilit bırakılmamış: %v", err)
	} else {
		_ = k.Birak()
	}
}

const (
	yazilmadi   = "terfi edilen imaj sunucuya yazılmadı (skymail-frontend), kurtarma gerekir"
	hazirDurumu = "in_progress: hazırlık tamam"
	terfiDurumu = hazirDurumu + " | in_progress: terfi tamam"
	basarili    = "success: yayin: GEÇTİ — 1 ürün yayında ve doğrulandı"
)

func dustu(neden string) string {
	return "failure: " + rapor.DurumAciklamasi(rapor.Yeni("yayin", "", rapor.Kaldi, neden))
}

// Başarı: hazırlık → "hazırlık tamam" → terfi → uygulama → success. Durum dizisi toplu yayının beklediği dizidir.
func TestCanliUctanUca(t *testing.T) {
	w := yeniCanli(t)
	w.tur()
	w.bek(gunluk.DurumSuruyor, alanOn, onceki, hazirDurumu)
	if _, b := w.kayit(); b.Kip != gunluk.KipCanli {
		t.Fatalf("kip %q", b.Kip)
	}
	w.tur() // terfi yok: bekler, ikinci kez yazmaz
	w.bek(gunluk.DurumSuruyor, alanOn, onceki, hazirDurumu)
	if len(w.imajIstekleri) != 0 {
		t.Fatal("terfiden önce production'a yazdı")
	}
	w.terfi()
	// Uygulama boyunca ortak kilit ajandadır: bir sihirbaz kilidi alamaz.
	denendi := 0
	w.uyku = func() {
		denendi++
		if k, err := kilit.Dene(w.a.OrtakKilit); !errors.Is(err, kilit.ErrTutuluyor) {
			t.Errorf("ajan yazarken kilit alınabildi: %v", err)
			_ = k.Birak()
		}
	}
	w.tur()
	if denendi == 0 {
		t.Fatal("kilit denenmedi")
	}
	son := terfiDurumu + " | " + basarili
	w.bek(gunluk.DurumBitti, imaj+"@"+hedef, hedef, son)
	if len(w.imajIstekleri) != 1 || w.dagitIstekleri != 1 || len(w.postalar) != 0 {
		t.Fatalf("yazım %v %d, posta %v", w.imajIstekleri, w.dagitIstekleri, w.postalar)
	}
	if len(w.kontroler) != 1 || w.kontroler[0]["conclusion"] != "success" || w.kontroler[0]["head_sha"] != sha {
		t.Fatalf("check run %v", w.kontroler)
	}
	if b, err := os.ReadFile(w.a.Canli.SahipDosyasi); err != nil || !strings.Contains(string(b), "ajan|production/9001 skymail-frontend|") {
		t.Fatalf("sahip satırı %q %v", b, err)
	}
	k, _ := w.kayit()
	if isler, _ := k.Sonra(); len(isler) != 1 {
		t.Fatalf("sonra denetimleri %v", isler)
	}
	// Tekrar çalıştırma: yeniden başlayan ajan bitmiş kayıtta hiçbir şey yazmaz.
	w.uyku = nil
	w.yenidenBaslat()
	w.tur()
	w.bek(gunluk.DurumBitti, imaj+"@"+hedef, hedef, son)
	if w.dagitIstekleri != 1 || len(w.kontroler) != 1 {
		t.Fatal("ikinci kez yazdı")
	}
}

// Anahtarlardan biri kapalıysa kayıt gölgede izlenir, hiçbir şey yazılmaz.
func TestCanliAnahtarKapali(t *testing.T) {
	for ad, kapat := range map[string]func(*Ajan){
		"genel anahtar kapalı": func(a *Ajan) { a.Canli = nil },
		"ürün anahtarı kapalı": func(a *Ajan) { a.Canli.Urunler = nil },
		"başka ürün açık":      func(a *Ajan) { a.Canli.Urunler = []string{"core-backend"} },
	} {
		t.Run(ad, func(t *testing.T) {
			w := yeniCanli(t)
			kapat(w.a)
			w.tur()
			w.terfi()
			durumlar := w.durumDizisi()
			w.tur()
			w.bek(gunluk.DurumSuruyor, alanOn, onceki, durumlar)
			if _, b := w.kayit(); b.Kip != gunluk.KipGolge {
				t.Fatalf("kip %q", b.Kip)
			}
			if len(w.imajIstekleri)+w.dagitIstekleri+len(w.kontroler)+w.gh.YazimSayisi() != 0 {
				t.Fatal("kapalıyken yazdı")
			}
		})
	}
}

// Anahtar yayın sürerken kapatılırsa ajan kayda dokunmaz; yeniden açılınca kaldığı yerden sürer.
func TestCanliAnahtarSurerkenKapanir(t *testing.T) {
	w := yeniCanli(t)
	w.tur()
	w.terfi()
	acik := w.a.Canli
	for _, kapali := range []*Canli{nil, {}} {
		w.cikti.Reset()
		w.a.Canli = kapali
		w.yenidenBaslat()
		w.tur()
		w.tur()
		w.bek(gunluk.DurumSuruyor, alanOn, onceki, terfiDurumu)
		if n := strings.Count(w.cikti.String(), "canlı kip kapalı"); n != 1 {
			t.Fatalf("%d kez yazıldı", n)
		}
	}
	w.a.Canli = acik
	w.tur()
	w.bek(gunluk.DurumBitti, imaj+"@"+hedef, hedef, terfiDurumu+" | "+basarili)
}

// Yeni özet sağlıklı olmazsa ürün kendi başına önceki özete döner; yayın düşmüş sayılır, check run ve posta gider.
func TestCanliGeriDonus(t *testing.T) {
	w := yeniCanli(t)
	w.kotu = hedef
	w.tur()
	w.terfi()
	w.tur()
	_, b := w.kayit()
	w.bek(gunluk.DurumKaldi, imaj+"@"+onceki, onceki, terfiDurumu+" | "+dustu(b.Neden))
	if !strings.Contains(b.Neden, "geri alındı; neden: görevler süresinde") || w.dagitIstekleri != 2 {
		t.Fatalf("neden %q, dağıtım %d", b.Neden, w.dagitIstekleri)
	}
	if len(w.kontroler) != 1 || w.kontroler[0]["conclusion"] != "failure" || len(w.postalar) != 1 ||
		!strings.Contains(w.postalar[0], "--send-alert Production yayını durdu, kayıt 9001") {
		t.Fatalf("check run %v, posta %v", w.kontroler, w.postalar)
	}
	if y, _ := w.a.Gunluk.YarimKalanlar(); len(y) != 0 {
		t.Fatal("yarım yayın işareti kaldı")
	}
}

// GHCR'daki özet onaylanan plandaki değilse hazırlıkta durur; terfiden sonra değişmişse production'a yazmadan durur.
func TestCanliOzetUyusmazligi(t *testing.T) {
	yabanci := "sha256:" + strings.Repeat("9", 64)
	t.Run("hazırlıkta", func(t *testing.T) {
		w := yeniCanli(t)
		w.prod = yabanci
		w.tur()
		w.bek(gunluk.DurumKaldi, alanOn, onceki, dustu("hazırlık denetimi tutmadı: skymail-frontend; production'a yazılmadı"))
	})
	t.Run("terfiden sonra", func(t *testing.T) {
		w := yeniCanli(t)
		w.tur()
		w.terfi()
		w.prod = yabanci
		w.tur()
		_, b := w.kayit()
		w.bek(gunluk.DurumKaldi, alanOn, onceki, terfiDurumu+" | "+dustu(b.Neden))
		if len(w.imajIstekleri) != 0 || !strings.Contains(b.Neden, "test edilmiş özeti değil (999999999999)") || !strings.Contains(b.Neden, yazilmadi) {
			t.Fatalf("%q %v", b.Neden, w.imajIstekleri)
		}
	})
}

// Ortak kilit bir sihirbazdayken ajan hiçbir şey yazmaz, bekler; en uzun bekleme dolunca kaydı hatayla kapatır.
func TestCanliKilitDolu(t *testing.T) {
	const bekliyor = "queued: kilit: BEKLE — ortak kilit bekleniyor"
	al := func(w *canliDunya) *kilit.Kilit {
		k, err := kilit.Dene(w.a.OrtakKilit)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	t.Run("hazırlıkta bekler, boşalınca sürer", func(t *testing.T) {
		w := yeniCanli(t)
		k, n := al(w), 0
		w.uyku = func() {
			if n++; n == 5 {
				_ = k.Birak()
			}
		}
		w.tur()
		w.bek(gunluk.DurumSuruyor, alanOn, onceki, bekliyor+" | "+hazirDurumu)
		w.uyku = nil
		w.terfi()
		w.tur()
		w.bek(gunluk.DurumBitti, imaj+"@"+hedef, hedef, bekliyor+" | "+terfiDurumu+" | "+basarili)
	})
	t.Run("iki kez beklerse durum bir kez yazılır", func(t *testing.T) {
		w := yeniCanli(t)
		w.dokployKapali = true
		for range 2 {
			k := al(w)
			w.uyku = func() { _ = k.Birak(); w.uyku = nil }
			w.tur()
		}
		w.bek(gunluk.DurumSuruyor, alanOn, onceki, bekliyor)
		w.dokployKapali = false
		w.tur()
		w.bek(gunluk.DurumSuruyor, alanOn, onceki, bekliyor+" | "+hazirDurumu)
	})
	t.Run("hazırlıkta hiç boşalmaz", func(t *testing.T) {
		w := yeniCanli(t)
		k := al(w)
		bas := w.simdi
		w.tur()
		_ = k.Birak()
		w.bek(gunluk.DurumKaldi, alanOn, onceki, bekliyor+" | "+dustu("ortak kilit boşalmadı; production'a yazılmadı"))
		if s := w.simdi.Sub(bas); s < 60*time.Minute || s > 62*time.Minute {
			t.Fatalf("bekleme %s", s)
		}
	})
	t.Run("uygulamada bekler, boşalınca sürer", func(t *testing.T) {
		w := yeniCanli(t)
		w.tur()
		w.terfi()
		k, n := al(w), 0
		w.uyku = func() {
			if n++; n == 5 {
				_ = k.Birak()
			}
		}
		w.tur()
		w.bek(gunluk.DurumBitti, imaj+"@"+hedef, hedef, terfiDurumu+" | "+bekliyor+" | "+basarili)
	})
	t.Run("iki evrede de bekler, her birinde bir kez yazar", func(t *testing.T) {
		w := yeniCanli(t)
		bekle := func() {
			k := al(w)
			w.uyku = func() { _ = k.Birak(); w.uyku = nil }
			w.tur()
		}
		bekle()
		w.terfi()
		bekle()
		w.bek(gunluk.DurumBitti, imaj+"@"+hedef, hedef, bekliyor+" | "+terfiDurumu+" | "+bekliyor+" | "+basarili)
	})
	t.Run("uygulamada hiç boşalmaz", func(t *testing.T) {
		w := yeniCanli(t)
		w.tur()
		w.terfi()
		k := al(w)
		w.tur()
		_ = k.Birak()
		w.bek(gunluk.DurumKaldi, alanOn, onceki, terfiDurumu+" | "+bekliyor+" | "+dustu("ortak kilit boşalmadı; "+yazilmadi))
		if len(w.imajIstekleri)+w.dagitIstekleri != 0 {
			t.Fatal("kilit doluyken yazdı")
		}
	})
}

// Dokploy isteği kabul ettikten sonra süreç ölür: kilit boşalır ama dağıtım sürer. Yeniden başlayan ajan işareti görür,
// kilidi alır, dağıtımın bitmesini bekler ya da bitmiş bulur; ikinci kez dağıtım istemez.
func TestCanliSurecOlur(t *testing.T) {
	for ad, gecen := range map[string]time.Duration{"dağıtım sürüyor": 0, "dağıtım bitmiş": 10 * time.Minute} {
		t.Run(ad, func(t *testing.T) {
			w := yeniCanli(t)
			w.tur()
			w.terfi()
			w.uyku = func() {
				if w.dagitIstekleri == 1 {
					panic(surecOldu{})
				}
			}
			if !w.tur() {
				t.Fatal("süreç ölmedi")
			}
			if y, _ := w.a.Gunluk.YarimKalanlar(); !slices.Equal(y, []int64{dagitimNo}) {
				t.Fatalf("yarım yayın işareti yok: %v", y)
			}
			w.uyku = nil
			w.simdi = w.simdi.Add(gecen)
			w.yenidenBaslat()
			w.tur()
			w.bek(gunluk.DurumBitti, imaj+"@"+hedef, hedef, terfiDurumu+" | "+basarili)
			if w.dagitIstekleri != 1 || len(w.imajIstekleri) != 1 {
				t.Fatalf("yeniden başlayınca yazdı: %v %d", w.imajIstekleri, w.dagitIstekleri)
			}
		})
	}
}

// Ajan ölüyken kurtarma sihirbazı işi bitirdiyse ajan production'a dokunmaz, kaydı tek bir durumla kapatır.
func TestCanliElleKurtarildi(t *testing.T) {
	for isaret, bek := range map[string]string{"tamamlandi": "success: yayin: GEÇTİ — elle kurtarıldı (tamamlandi)", "geri-donuldu": "failure: yayin: KALDI — elle kurtarıldı (geri-donuldu)"} {
		t.Run(isaret, func(t *testing.T) {
			w := yeniCanli(t)
			w.tur()
			w.terfi()
			w.uyku = func() { panic(surecOldu{}) }
			w.tur()
			w.uyku = nil
			w.simdi = w.simdi.Add(time.Hour)
			w.ilerle()
			if err := os.WriteFile(filepath.Join(w.a.Gunluk.Kok, fmt.Sprint(dagitimNo), "elle-kurtarildi"), []byte(isaret+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			w.yenidenBaslat()
			w.tur()
			w.tur()
			w.bek(gunluk.DurumElleKurtarildi, imaj+"@"+hedef, hedef, terfiDurumu+" | "+bek)
			if w.dagitIstekleri != 1 || len(w.kontroler)+len(w.postalar) != 0 {
				t.Fatal("elle kurtarılan kayıtta yazdı")
			}
			if y, _ := w.a.Gunluk.YarimKalanlar(); len(y) != 0 {
				t.Fatal("yarım yayın işareti kaldı")
			}
		})
	}
}

// Yarım kalmış ve durmuş bir yayın varken yeni yayın başlamaz.
func TestCanliYarimKayitVarken(t *testing.T) {
	w := yeniCanli(t)
	k, err := w.a.Gunluk.Sahiplen(gunluk.Bilgi{ID: 8999, Tur: "toplu", Kosu: 1, Deneme: 1, Kip: gunluk.KipCanli}, []byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(k.YarimYaz(gunluk.Yarim{Urun: "skymail-frontend", Yon: gunluk.YonIleri, Ozet: hedef}), k.DurumYaz(gunluk.DurumKaldi, "x")); err != nil {
		t.Fatal(err)
	}
	w.tur()
	w.bek(gunluk.DurumKaldi, alanOn, onceki, dustu("önceki bir yayın yarım kalmış; önce o kurtarılmalı; production'a yazılmadı"))
}

// Toplu yayın terfi yerine durduysa ya da terfi süresinde gelmediyse ajan yazmadan kapatır.
func TestCanliTerfiGelmez(t *testing.T) {
	t.Run("toplu yayın durdu", func(t *testing.T) {
		w := yeniCanli(t)
		w.tur()
		w.durum("skylab-release[bot]", "failure", "durdu")
		w.tur()
		w.bek(gunluk.DurumKaldi, alanOn, onceki, hazirDurumu+" | failure: durdu | "+dustu("toplu yayın durdu; production'a yazılmadı"))
	})
	t.Run("üç saat geçti", func(t *testing.T) {
		w := yeniCanli(t)
		w.tur()
		w.simdi = w.simdi.Add(3 * time.Hour)
		w.tur()
		w.bek(gunluk.DurumKaldi, alanOn, onceki, hazirDurumu+" | "+dustu("terfi süresinde gelmedi; production'a yazılmadı"))
	})
	t.Run("terfi geldi ama ajan geç kaldı", func(t *testing.T) {
		w := yeniCanli(t)
		w.tur()
		w.terfi()
		w.simdi = w.simdi.Add(3 * time.Hour)
		w.tur()
		w.bek(gunluk.DurumKaldi, alanOn, onceki, terfiDurumu+" | "+dustu("hazırlığın ya da planın süresi doldu; "+yazilmadi))
	})
}

// GitHub'a ulaşılamıyorsa sonuç kaybolmaz: kayıt "sürüyor" kalır, bildirim sonraki turda gider ve production'a yeniden
// yazılmaz.
func TestCanliSonucBildirilemez(t *testing.T) {
	w := yeniCanli(t)
	w.tur()
	w.terfi()
	w.durumKodu = 502
	w.tur()
	w.tur()
	w.bek(gunluk.DurumSuruyor, imaj+"@"+hedef, hedef, terfiDurumu)
	w.durumKodu = 0
	w.yenidenBaslat()
	w.tur()
	w.bek(gunluk.DurumBitti, imaj+"@"+hedef, hedef, terfiDurumu+" | "+basarili)
	if w.dagitIstekleri != 1 {
		t.Fatal("yeniden dağıttı")
	}
}

// Durum GitHub'a yazılmış ama yanıtı gelmemişse ikinci kez yazılmaz: fazladan bir durum toplu yayının beklediği diziyi bozar.
func TestCanliYanitGelmez(t *testing.T) {
	w := yeniCanli(t)
	w.yanitYok = true
	w.tur()
	w.tur()
	w.bek(gunluk.DurumSuruyor, alanOn, onceki, hazirDurumu)
	w.terfi()
	w.tur()
	w.tur()
	w.bek(gunluk.DurumBitti, imaj+"@"+hedef, hedef, terfiDurumu+" | "+basarili)
}

// Dokploy'a ulaşılamıyorsa hazırlık bir saat bekler, sonra düşer.
func TestCanliDokployYok(t *testing.T) {
	w := yeniCanli(t)
	w.dokployKapali = true
	w.tur()
	w.bek(gunluk.DurumSuruyor, alanOn, onceki, "")
	w.simdi = w.simdi.Add(time.Hour)
	w.tur()
	w.bek(gunluk.DurumKaldi, alanOn, onceki, dustu("Dokploy API'sine ulaşılamadı; production'a yazılmadı"))
}

// Ajan durdurulurken (SIGTERM) yayın düşmez: kayıt "sürüyor", işaret yerinde kalır, yeniden başlayınca sürer.
func TestCanliAjanDurduruluyor(t *testing.T) {
	w := yeniCanli(t)
	w.tur()
	w.terfi()
	ctx, dur := context.WithCancel(t.Context())
	w.uyku = dur
	w.simdi = w.simdi.Add(30 * time.Second)
	w.a.SurenleriSur(ctx, nil)
	w.bek(gunluk.DurumSuruyor, imaj+"@"+hedef, onceki, terfiDurumu)
	k, _ := w.kayit()
	if s, _, _ := k.SonAdim("uygula-skymail-frontend"); s.Sonuc != gunluk.SonucBasladi {
		t.Fatalf("yarıda kalan adım %q", s.Sonuc)
	}
	w.uyku = nil
	w.yenidenBaslat()
	w.tur()
	w.bek(gunluk.DurumBitti, imaj+"@"+hedef, hedef, terfiDurumu+" | "+basarili)
}

// Önceki yayın geri alınmış: GHCR ve dal düşen imajda, sunucu eski özette. Düzeltme yayını yine de çıkar; tutmazsa düşen
// imaja değil koşan özete dönülür.
func TestCanliGeriDonustenSonraYayin(t *testing.T) {
	eski := "sha256:" + strings.Repeat("7", 64)
	for _, kotu := range []bool{false, true} {
		w := yeniCanli(t)
		w.kosan, w.alan = eski, imaj+"@"+eski // w.prod düşen yayının özeti (planın yayın öncesi özeti)
		if kotu {
			w.kotu = hedef
		}
		w.tur()
		w.terfi()
		w.yenidenBaslat()
		w.tur()
		_, b := w.kayit()
		if !kotu {
			w.bek(gunluk.DurumBitti, imaj+"@"+hedef, hedef, terfiDurumu+" | "+basarili)
			continue
		}
		w.bek(gunluk.DurumKaldi, imaj+"@"+eski, eski, terfiDurumu+" | "+dustu(b.Neden))
		if !strings.Contains(b.Neden, "geri alındı") {
			t.Fatalf("neden %q", b.Neden)
		}
	}
}

// Terfiden sonra Dokploy meşgulse ya da siteye bağlanılamıyorsa ajan yazmadan bekler; kilit arada boştur.
func TestCanliYazimdanOnceBekler(t *testing.T) {
	for ad, engel := range map[string]func(w *canliDunya, son time.Time){
		"kuyruk dolu":       func(w *canliDunya, son time.Time) { w.mesgul = son },
		"siteye ulaşılamaz": func(w *canliDunya, son time.Time) { w.disKesik = son },
	} {
		t.Run(ad, func(t *testing.T) {
			w := yeniCanli(t)
			w.tur()
			w.terfi()
			engel(w, w.simdi.Add(100*time.Second))
			for range 3 {
				w.tur()
				w.bek(gunluk.DurumSuruyor, alanOn, onceki, terfiDurumu)
			}
			w.tur()
			w.bek(gunluk.DurumBitti, imaj+"@"+hedef, hedef, terfiDurumu+" | "+basarili)
		})
	}
}

// İmaj terfi etmişken sitenin ilk yazımdan önceki kötü yanıtı yayını hemen durdurmaz: beş dakika düzelmesi beklenir.
func TestCanliYazimdanOnceSagliksiz(t *testing.T) {
	kur := func(t *testing.T) *canliDunya {
		w := yeniCanli(t)
		w.tur()
		w.terfi()
		return w
	}
	t.Run("süre dolmadan düzelir", func(t *testing.T) {
		w := kur(t)
		bas := w.simdi
		w.bozuk = func() bool { return w.simdi.Sub(bas) < 8*time.Minute }
		for gecen := time.Duration(0); gecen < 450*time.Second; gecen = w.simdi.Sub(bas) {
			if gecen == 4*time.Minute { // araya başka bir uygulamanın dağıtımı girer; süre baştan sayılır
				w.mesgul = w.simdi.Add(45 * time.Second)
			}
			w.tur()
			w.bek(gunluk.DurumSuruyor, alanOn, onceki, terfiDurumu)
		}
		w.tur()
		w.bek(gunluk.DurumBitti, imaj+"@"+hedef, hedef, terfiDurumu+" | "+basarili)
	})
	t.Run("düzelmez", func(t *testing.T) {
		w := kur(t)
		w.bozuk = func() bool { return true }
		bas := w.simdi
		for {
			w.tur()
			if _, b := w.kayit(); b.Durum != gunluk.DurumSuruyor {
				break
			}
		}
		w.bek(gunluk.DurumKaldi, alanOn, onceki, terfiDurumu+" | "+dustu("site yayından önce sağlıklı değil (5 dakikadır); "+yazilmadi))
		if gecen := w.simdi.Sub(bas); gecen < 5*time.Minute || gecen > 6*time.Minute || w.dagitIstekleri != 0 {
			t.Fatalf("%s sonra durdu, %d dağıtım", gecen, w.dagitIstekleri)
		}
		if n := strings.Count(w.cikti.String(), "dış sağlık art arda 3 kez 200 vermedi"); n != 2 {
			t.Fatalf("site satırı %d kez yazıldı", n)
		}
	})
}

// Site yayından önce bozuksa olağan plan hazırlıkta düşer; onaylı planda düzeltme işareti varsa yayın çıkar. O da
// tutmazsa bozuk eski imaja dönülmez.
func TestCanliDuzeltmeYayini(t *testing.T) {
	for ad, tc := range map[string]struct {
		isaretli, tutmaz, saglam bool
		durum                    string
	}{
		"işaretsiz":             {false, false, false, gunluk.DurumKaldi},
		"işaretli":              {true, false, false, gunluk.DurumBitti},
		"işaretli ama tutmuyor": {true, true, false, gunluk.DurumKaldi},
		"işaretli ama site iyi": {true, false, true, gunluk.DurumKaldi},
	} {
		t.Run(ad, func(t *testing.T) {
			w := yeniCanli(t)
			if !tc.saglam {
				w.kotu = onceki
				w.bozuk = func() bool { return w.kosan == w.kotu }
			}
			if tc.isaretli {
				topluPlan(t, w.gh, func(u map[string]any) { u["duzeltme"] = true })
			}
			w.tur()
			if !tc.isaretli || tc.saglam {
				w.bek(tc.durum, alanOn, onceki, dustu("hazırlık denetimi tutmadı: skymail-frontend; production'a yazılmadı"))
				return
			}
			if tc.tutmaz {
				w.kotu = hedef
			}
			w.terfi()
			w.tur()
			if !tc.tutmaz {
				w.bek(tc.durum, imaj+"@"+hedef, hedef, terfiDurumu+" | "+basarili)
				return
			}
			_, b := w.kayit()
			w.bek(tc.durum, imaj+"@"+hedef, hedef, terfiDurumu+" | "+dustu(b.Neden))
			if w.dagitIstekleri != 1 || !strings.Contains(b.Neden, "geri dönüş elle") || !strings.Contains(b.Neden, "kurtarma gerekir") {
				t.Fatalf("neden %q, dağıtım %d", b.Neden, w.dagitIstekleri)
			}
		})
	}
}

// Dokploy isteği sırada bekletirse yayın düşmez, yeniden denenir. Üç denemede başlamazsa ajan durur; production
// değişmemiştir.
func TestCanliDagitimBaslamaz(t *testing.T) {
	t.Run("ikinci denemede başlar", func(t *testing.T) {
		w := yeniCanli(t)
		w.dagitinca = func() {
			if w.dagitIstekleri == 1 {
				w.mesgul = w.simdi.Add(6 * time.Minute)
			}
		}
		w.tur()
		w.terfi()
		w.tur()
		w.bek(gunluk.DurumSuruyor, imaj+"@"+onceki, onceki, terfiDurumu)
		if y, _ := w.a.Gunluk.YarimKalanlar(); len(y) != 0 {
			t.Fatal("yarım yayın işareti kaldı")
		}
		w.yenidenBaslat()
		for range 3 {
			w.tur()
		}
		w.bek(gunluk.DurumBitti, imaj+"@"+hedef, hedef, terfiDurumu+" | "+basarili)
	})
	t.Run("hiç başlamaz", func(t *testing.T) {
		w := yeniCanli(t)
		w.dagitinca = func() { w.mesgul = w.simdi.Add(6 * time.Minute) }
		w.tur()
		w.terfi()
		for range 12 {
			w.tur()
		}
		w.bek(gunluk.DurumKaldi, imaj+"@"+onceki, onceki, terfiDurumu+" | "+dustu("Dokploy istenen dağıtımı 3 denemede başlatmadı; "+yazilmadi))
		if w.dagitIstekleri != 3 || len(w.postalar) != 1 || !strings.Contains(w.postalar[0], "kurtarma gerekir") {
			t.Fatalf("dağıtım %d, posta %v", w.dagitIstekleri, w.postalar)
		}
	})
}

// Yayın doğrulandıktan sonra ajan yeniden başlar ve o an görevlerden biri de yeniden başlıyordur: sağlam yayın düşmüş
// sayılmaz. Görev başka bir imajdaysa ajan durur.
func TestCanliYayindanSonraGorevYenidenBaslar(t *testing.T) {
	for _, baska := range []bool{false, true} {
		w := yeniCanli(t)
		w.tur()
		w.terfi()
		w.durumKodu = 502 // sonuç bildirilemez; kayıt açık kalır
		w.tur()
		// Son adım ("sonra") yazılmadan ölmüş gibi: günlükten son satırlar düşer.
		yol := filepath.Join(w.a.Gunluk.Kok, fmt.Sprint(dagitimNo), "adimlar.jsonl")
		ham, err := os.ReadFile(yol)
		if err != nil {
			t.Fatal(err)
		}
		i := bytes.Index(ham, []byte(`{"adim":"sonra"`))
		if i < 0 {
			t.Fatalf("günlük:\n%s", ham)
		}
		if err := os.WriteFile(yol, ham[:i], 0o600); err != nil {
			t.Fatal(err)
		}
		w.durumKodu, w.yeniden = 0, w.simdi.Add(time.Hour)
		if baska {
			w.kosan = onceki
		}
		w.yenidenBaslat()
		w.tur()
		_, b := w.kayit()
		if (b.Durum == gunluk.DurumBitti) == baska || w.dagitIstekleri != 1 {
			t.Fatalf("başka=%v: kayıt %q (%s), dağıtım %d", baska, b.Durum, b.Neden, w.dagitIstekleri)
		}
	}
}
