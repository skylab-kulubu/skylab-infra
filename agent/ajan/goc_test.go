package ajan

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/sunucu"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

const (
	eskiGoc   = "20261226040000"
	yeniGoc   = "20261228100000"
	gocluImaj = "ghcr.io/skylab-kulubu/skynotify-backend"
	dogrulama = "SELECT CASE WHEN EXISTS (SELECT SURUM) THEN 1 ELSE 0 END"
)

// gocluDunya sahte production'daki veritabanı ve dökümcüdür. Nesneler kayıttaki sürüme kadar vardır (yarıda kalan
// göçünkiler hariç); yeni özet açılınca kayıt sonra olur.
type gocluDunya struct {
	*canliDunya
	goc     veritabani.GocKaydi
	sonra   veritabani.GocKaydi
	mesgul  int
	vtHata  error
	dizin   string
	alinan  []time.Time
	dokHata error
	alirken func()
	ayri    bool // göç ayrı işte uygulanıyor
}

func (g *gocluDunya) GocKaydi(context.Context, politika.Veritabani) (veritabani.GocKaydi, error) {
	return g.goc, g.vtHata
}
func (g *gocluDunya) Dogrula(_ context.Context, _, sorgu string) (bool, error) {
	bitmis := g.goc.Surum
	if g.goc.Kirli {
		bitmis = eskiGoc
	}
	return sorgu <= strings.Replace(dogrulama, "SURUM", bitmis, 1), g.vtHata
}
func (g *gocluDunya) Mesgul(context.Context, string, []string) (veritabani.Mesguliyet, error) {
	return veritabani.Mesguliyet{UzunIslem: g.mesgul}, g.vtHata
}
func (g *gocluDunya) TabloBoylari(context.Context, string, []string) (veritabani.Boylar, error) {
	return veritabani.Boylar{}, g.vtHata
}
func (g *gocluDunya) Indeksler(context.Context, string) (veritabani.Indeksler, error) {
	return veritabani.Indeksler{}, g.vtHata
}
func (g *gocluDunya) RolDenetimi(context.Context, politika.Veritabani) error {
	if !g.ayri {
		g.t.Error("göçünü açılışta uygulayan üründe rol denetimi koştu")
	}
	return nil
}
func (g *gocluDunya) OrtamdaMi(context.Context, string, string, string, bool) (bool, error) {
	return true, nil
}
func (g *gocluDunya) SaglikPayi(context.Context, string) (time.Duration, error) {
	return time.Minute, nil
}
func (g *gocluDunya) KokDizin(context.Context) (string, error)   { return "/", nil }
func (g *gocluDunya) Uygun(context.Context, politika.Urun) error { return nil }

func (g *gocluDunya) Al(_ context.Context, v politika.Veritabani) (veritabani.Dokum, error) {
	g.alinan = append(g.alinan, g.simdi)
	if g.alirken != nil {
		g.alirken()
	}
	if g.dokHata != nil {
		return veritabani.Dokum{}, g.dokHata
	}
	yol := filepath.Join(g.dizin, "db-"+v.Ad+"-oncesi-"+g.simdi.UTC().Format("20060102T150405Z")+".dump.age")
	return veritabani.Dokum{Yol: yol, Boyut: 4096, SHA256: strings.Repeat("5", 64), Zaman: g.simdi}, os.WriteFile(yol, []byte("x"), 0o600)
}
func (g *gocluDunya) Saglam(x veritabani.Dokum) error {
	_, err := os.Stat(x.Yol)
	return err
}
func (g *gocluDunya) Taze(x veritabani.Dokum) bool { return g.simdi.Sub(x.Zaman) < time.Hour }
func (g *gocluDunya) Temizle() ([]string, error)   { return nil, nil }

// yeniGoclu skynotify-backend'i yeniler ürünün göçleriyle yayınlayan bir dünyadır.
func yeniGoclu(t *testing.T, yeniler ...string) *gocluDunya {
	t.Helper()
	return yeniGocluUrun(t, "skynotify-backend", eskiGoc, yeniler...)
}

func yeniGocluUrun(t *testing.T, ad, eski string, yeniler ...string) *gocluDunya {
	t.Helper()
	w := yeniCanli(t)
	w.urun, _ = politika.UrunBul(ad)
	w.alan, w.tanim = w.urun.Imaj+":production", w.urun.Imaj+":production"
	g := &gocluDunya{canliDunya: w, goc: veritabani.GocKaydi{Surum: eski}, dizin: t.TempDir()}
	gocler := map[string]any{"production_son": eski, "onceki_acilir": true}
	if w.urun.Veritabani.Kayit.SatirBasina() {
		g.goc.Uygulanan, gocler["onceki"] = []string{eski}, []string{eski}
	}
	g.sonra = g.goc
	var l []any
	for _, s := range yeniler {
		l = append(l, map[string]any{"surum": s, "sha256": strings.Repeat("7", 64), "kilit": []string{"mail_queue"}, "dogrulama": strings.Replace(dogrulama, "SURUM", s, 1)})
		if g.sonra.Surum = s; g.goc.Uygulanan != nil {
			g.sonra.Uygulanan = append(slices.Clone(g.sonra.Uygulanan), s)
		}
	}
	if l != nil {
		gocler["yeni"] = l
	}
	topluPlan(t, w.gh, func(u map[string]any) { u["ad"], u["gocler"] = w.urun.Ad, gocler })
	w.acilinca = func() {
		if w.kosan == hedef {
			g.goc = g.sonra
		}
	}
	w.a.Denetci.Goc = &sunucu.GocKaynaklari{Veritabani: g, Dokploy: g, Docker: g, GocIsi: g, DokumHazir: func() error { return nil },
		BosAlan: func(string) (int64, error) { return 1 << 40, nil }}
	w.a.Canli.Urunler, w.a.Canli.Dokum = []string{w.urun.Ad}, g
	return g
}

func (g *gocluDunya) yarimKaldi(neden string) string {
	return dustu(neden + "; yayın yarım kaldı, kurtarma gerekir")
}

// Başarı: kapılar, döküm, "hazırlık tamam", terfi, dağıtım (göçleri yeni imaj uygular), göç sonrası denetim. Döküm terfiden
// önce alınır ve yazım bir saat içinde başlarsa bir daha alınmaz; göç taşımayan yayında hiç alınmaz.
func TestGocluCanli(t *testing.T) {
	for ad, tc := range map[string]struct {
		goc   []string
		bekle time.Duration
		dokum int
	}{
		"hemen":                  {[]string{yeniGoc}, 0, 1},
		"terfi bir saat gecikir": {[]string{yeniGoc}, 61 * time.Minute, 2},
		"göç taşımayan yayın":    {nil, 0, 0},
	} {
		t.Run(ad, func(t *testing.T) {
			g := yeniGoclu(t, tc.goc...)
			g.tur()
			g.bek(gunluk.DurumSuruyor, gocluImaj+":production", onceki, hazirDurumu)
			if len(g.alinan) != min(tc.dokum, 1) {
				t.Fatalf("hazırlıkta %d döküm", len(g.alinan))
			}
			g.simdi = g.simdi.Add(tc.bekle)
			g.terfi()
			g.tur()
			g.bek(gunluk.DurumBitti, gocluImaj+"@"+hedef, hedef, terfiDurumu+" | "+basarili)
			if len(g.alinan) != tc.dokum || g.dagitIstekleri != 1 || len(g.postalar) != 0 {
				t.Fatalf("%d döküm, %d dağıtım, posta %v", len(g.alinan), g.dagitIstekleri, g.postalar)
			}
			if tc.dokum > 0 && !strings.Contains(g.cikti.String(), "yayın öncesi şifreli döküm alındı (4 KB)") {
				t.Fatal(g.cikti)
			}
		})
	}
}

// Göç kapısı tutmazsa ya da döküm alınamazsa yayın terfiden önce durur; meşgul veritabanı bir saat beklenir.
func TestGocluHazirlikDurur(t *testing.T) {
	for ad, tc := range map[string]struct {
		boz   func(*gocluDunya)
		neden string
		sure  time.Duration
	}{
		"yarıda kalmış göç": {func(g *gocluDunya) { g.goc.Kirli = true }, "hazırlık denetimi tutmadı: skynotify-backend", 0},
		"döküm alınamıyor":  {func(g *gocluDunya) { g.dokHata = errors.New("döküm: pg_dump düştü") }, "yayın öncesi döküm 3 denemede alınamadı", 0},
		"dökümcü yok":       {func(g *gocluDunya) { g.a.Canli.Dokum = nil }, "yayın öncesi döküm alınamıyor: dökümcü yok", 0},
		"veritabanı meşgul": {func(g *gocluDunya) { g.mesgul = 1 }, "hazırlık denetimi tamamlanamadı: göçü bekletecek iş var: 1 uzun açık işlem, tablolarda 0 eski kilit", time.Hour},
	} {
		t.Run(ad, func(t *testing.T) {
			g := yeniGoclu(t, yeniGoc)
			tc.boz(g)
			for range 3 {
				g.tur()
			}
			if tc.sure > 0 {
				g.bek(gunluk.DurumSuruyor, gocluImaj+":production", onceki, "")
				g.simdi = g.simdi.Add(tc.sure)
				g.tur()
			}
			g.bek(gunluk.DurumKaldi, gocluImaj+":production", onceki, dustu(tc.neden+"; production'a yazılmadı"))
			if g.dagitIstekleri != 0 || len(g.imajIstekleri) != 0 || len(g.postalar) != 1 {
				t.Fatalf("yazım %v %d, posta %v", g.imajIstekleri, g.dagitIstekleri, g.postalar)
			}
		})
	}
}

// Göç taşıyan yayın tutmazsa ajan geri dönmez: durur, check run ve postaya geri alma adımlarını, sunucuya komutların
// tamamını yazar. Kurtarma işareti konmadan yeni bir yayın başlamaz.
func TestGocluYarimKalir(t *testing.T) {
	g := yeniGoclu(t, yeniGoc)
	g.sonra = veritabani.GocKaydi{Surum: yeniGoc, Kirli: true}
	g.kotu = hedef
	g.tur()
	g.terfi()
	g.tur()
	g.bek(gunluk.DurumKaldi, gocluImaj+"@"+hedef, hedef, terfiDurumu+" | "+g.yarimKaldi("geri dönüş elle: göç "+yeniGoc+" yarıda kaldı (dirty)"))
	if g.dagitIstekleri != 1 || len(g.postalar) != 1 || len(g.kontroler) != 1 {
		t.Fatalf("%d dağıtım, posta %v", g.dagitIstekleri, g.postalar)
	}
	kontrol, _ := json.Marshal(g.kontroler[0])
	for _, disari := range []string{g.postalar[0], string(kontrol)} {
		for _, beklenen := range []string{"ajan kendiliğinden geri dönmez", yeniGoc + ", dirty", "geri-alma.txt", "dokum-skynotify-backend: GEÇTİ"} {
			if !strings.Contains(disari, beklenen) {
				t.Errorf("%q yok:\n%s", beklenen, disari)
			}
		}
		if strings.Contains(disari, ".dump.age") {
			t.Errorf("dökümün yeri dışarı çıktı:\n%s", disari)
		}
	}
	k, _ := g.kayit()
	yol := filepath.Join(filepath.Dir(k.KurtarmaYolu()), "geri-alma.txt")
	metin, err := os.ReadFile(yol)
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(yol); fi.Mode().Perm() != 0o600 {
		t.Errorf("dosya izni %v", fi.Mode())
	}
	for _, beklenen := range []string{gocluImaj + "@" + onceki, "SET version = " + eskiGoc + ", dirty = false WHERE version = " + yeniGoc, "db-skynotify-oncesi-", k.KurtarmaYolu()} {
		if !strings.Contains(string(metin), beklenen) {
			t.Errorf("%q yok:\n%s", beklenen, metin)
		}
	}
	yarim, err := g.a.Gunluk.YarimKalanlar()
	if err != nil || len(yarim) != 1 {
		t.Fatalf("yarım kayıt %v %v", yarim, err)
	}
	// Metindeki son adım kaydı kapatır.
	if err := os.WriteFile(k.KurtarmaYolu(), []byte("geri-donuldu\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if yarim, err = g.a.Gunluk.YarimKalanlar(); err != nil || len(yarim) != 0 {
		t.Fatalf("yarım kayıt %v %v", yarim, err)
	}
}

// Göçü uygulanmış ve sağlıklı koşan yeni imaja yalnız dışarıdan bağlanılamıyorsa metin de ajan gibi eski imaja döndürmez.
func TestGocluDisKesinti(t *testing.T) {
	g := yeniGoclu(t, yeniGoc)
	acilinca := g.acilinca
	g.acilinca = func() { acilinca(); g.disKesik = g.simdi.Add(24 * time.Hour) }
	g.tur()
	g.terfi()
	g.tur()
	g.bek(gunluk.DurumKaldi, gocluImaj+"@"+hedef, hedef, terfiDurumu+" | "+g.yarimKaldi("yeni özet koşuyor, geri dönülmedi: görevler sağlıklı ama siteye dışarıdan bağlanılamıyor"))
	k, _ := g.kayit()
	metin, err := os.ReadFile(filepath.Join(filepath.Dir(k.KurtarmaYolu()), "geri-alma.txt"))
	if err != nil || strings.Contains(string(metin), "     "+gocluImaj+"@"+onceki) || !strings.Contains(string(metin), "echo tamamlandi > ") {
		t.Fatalf("%v\n%s", err, metin)
	}
}

// Göç taşımayan yayın tutmazsa ve kayıt yerindeyse ajan veritabanı olan üründe de önceki özete döner.
func TestGocsuzYayinGeriDoner(t *testing.T) {
	g := yeniGoclu(t)
	g.kotu = hedef
	g.tur()
	g.terfi()
	g.tur()
	_, b := g.kayit()
	g.bek(gunluk.DurumKaldi, gocluImaj+"@"+onceki, onceki, terfiDurumu+" | "+dustu(b.Neden))
	if !strings.HasPrefix(b.Neden, "geri alındı") || g.dagitIstekleri != 2 {
		t.Fatalf("neden %q, %d dağıtım", b.Neden, g.dagitIstekleri)
	}
}

// Süreç döküm sürerken ölürse döküm baştan alınır; dağıtımı istedikten sonra ölürse sonucu izlenir, ikinci döküm alınmaz.
func TestGocluSurecOlur(t *testing.T) {
	g := yeniGoclu(t, yeniGoc)
	g.alirken = func() { panic(surecOldu{}) }
	if !g.tur() {
		t.Fatal("süreç ölmedi")
	}
	g.alirken = nil
	g.yenidenBaslat()
	g.tur()
	g.bek(gunluk.DurumSuruyor, gocluImaj+":production", onceki, hazirDurumu)
	if len(g.alinan) != 2 {
		t.Fatalf("%d döküm", len(g.alinan))
	}
	g.terfi()
	g.uyku = func() {
		if g.dagitIstekleri == 1 {
			panic(surecOldu{})
		}
	}
	if !g.tur() {
		t.Fatal("süreç ölmedi")
	}
	g.uyku = nil
	g.simdi = g.simdi.Add(2 * time.Hour)
	g.yenidenBaslat()
	g.tur()
	g.bek(gunluk.DurumBitti, gocluImaj+"@"+hedef, hedef, terfiDurumu+" | "+basarili)
	if len(g.alinan) != 2 || g.dagitIstekleri != 1 {
		t.Fatalf("%d döküm, %d dağıtım", len(g.alinan), g.dagitIstekleri)
	}
}

// Döküm yazımdan hemen önce yenilenemezse hiçbir şey yazılmaz.
func TestGocluDokumYenilenemez(t *testing.T) {
	g := yeniGoclu(t, yeniGoc)
	g.tur()
	g.terfi()
	g.simdi = g.simdi.Add(90 * time.Minute)
	g.dokHata = errors.New("döküm: age düştü")
	g.tur()
	g.bek(gunluk.DurumSuruyor, gocluImaj+":production", onceki, terfiDurumu)
	g.tur()
	g.tur()
	g.bek(gunluk.DurumKaldi, gocluImaj+":production", onceki,
		terfiDurumu+" | "+dustu("yayın öncesi döküm 3 denemede alınamadı; "+strings.Replace(yazilmadi, "skymail-frontend", "skynotify-backend", 1)))
	if len(g.imajIstekleri) != 0 || g.dagitIstekleri != 0 {
		t.Fatal("dökümsüz yazdı")
	}
}
