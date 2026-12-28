package akis

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/kapi"
)

type okuma func(Girdi) ([]Kanit, error)

func (f okuma) Oku(_ context.Context, g Girdi) ([]Kanit, error) { return f(g) }

func istek() Girdi {
	return Girdi{
		Kosu: 312, Deneme: 2, KaynakCommit: strings.Repeat("1", 40), AjanSurumu: AjanSurumu,
		Urunler: []Istek{{Ad: "skymail-frontend"}}, Ekip: []string{"ekip"},
		Simdi: time.Date(2026, time.December, 11, 12, 10, 0, 0, time.UTC),
	}
}

// gercekIstek onaydan sonra yazan koşudur.
func gercekIstek() Girdi {
	g := istek()
	g.Gercek = true
	return g
}

func ornek(Girdi) ([]Kanit, error) {
	u := plan.Urun{
		Ad: "skymail-frontend", KaynakSHA: strings.Repeat("a", 40), Agac: strings.Repeat("b", 40),
		HedefOzet: "sha256:" + strings.Repeat("c", 64), OncekiOzet: "sha256:" + strings.Repeat("d", 64),
		OncekiProduction: strings.Repeat("e", 40),
	}
	return []Kanit{{
		Urun: u, Kapsam: []PR{{No: 32, Yazar: "katkici", Birlestiren: "ekip", SHA: u.KaynakSHA, BasSHA: strings.Repeat("f", 40), KanitOzeti: strings.Repeat("2", 64)}},
		Girmeyen: []int{33}, UyariSayisi: 1, Surum: "v1.2.0", SurumNotu: "### Yeni\n\n- örnek (#32)\n",
	}}, nil
}

func hazir(t *testing.T, g Girdi) Cikti {
	t.Helper()
	c, err := Hazirla(t.Context(), g, okuma(ornek))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAjaninOkuduguPlan(t *testing.T) {
	g := istek()
	c := hazir(t, g)
	p, err := plan.Ayristir(c.Plan)
	if err != nil {
		t.Fatal(err)
	}
	if p.Kosu != g.Kosu || p.Deneme != g.Deneme || p.KaynakCommit != g.KaynakCommit ||
		p.AjanSurumu != AjanSurumu || p.Ortam != politika.OrtamProduction || p.Tur != string(politika.Toplu) ||
		!p.Olusturma.Equal(g.Simdi) || p.SonGecerlilik.Sub(p.Olusturma) > politika.EnUzunPlanOmru ||
		plan.Ozet(c.Plan) != c.Ozet || len(c.KanitOzeti) != 64 {
		t.Fatalf("ajan sözleşmesi: %+v", p)
	}
	for _, beklenen := range []string{c.Ozet, c.KanitOzeti, "Kapsam", "#32", "Yazar `katkici`", "Birleştiren `ekip`", "Girmeyen", "#33",
		"Göç", "lint", "Kapı", "kesinti", "Geri alma", "gölge"} {
		if !strings.Contains(c.OnayMetni, beklenen) {
			t.Errorf("onay ekranında %q yok", beklenen)
		}
	}
	g.Simdi = g.Simdi.Add(time.Hour)
	sabit := okuma(func(x Girdi) ([]Kanit, error) {
		if x.Urunler[0].KaynakSHA != p.Urunler[0].KaynakSHA {
			t.Fatal("onaylanan kaynak yeniden seçim için boşa bırakıldı")
		}
		return ornek(x)
	})
	yeni, err := Dogrula(t.Context(), g, sabit, c.Plan, c.Ozet, c.KanitOzeti)
	if err != nil || !bytes.Equal(yeni.Plan, c.Plan) || g.Urunler[0].KaynakSHA != "" {
		t.Fatalf("aynı plan doğrulanmadı veya giriş değişti: %v", err)
	}
}

func TestGirdiHatasiOkumadanDurur(t *testing.T) {
	for ad, degistir := range map[string]func(*Girdi){
		"eksik ekip":      func(g *Girdi) { g.Ekip = nil },
		"ürün yok":        func(g *Girdi) { g.Urunler = nil },
		"başka ürün":      func(g *Girdi) { g.Urunler[0].Ad = "yabanci" },
		"tekrar":          func(g *Girdi) { g.Urunler = append(g.Urunler, g.Urunler[0]) },
		"deneme":          func(g *Girdi) { g.Deneme = 0 },
		"koşu":            func(g *Girdi) { g.Kosu = -1 },
		"geçersiz commit": func(g *Girdi) { g.KaynakCommit = "a" },
		"dal":             func(g *Girdi) { g.Urunler[0].KaynakSHA = "main" },
		"geri alma":       func(g *Girdi) { g.GeriAl = true },
		"yasak göç":       func(g *Girdi) { g.YasakGoc = []string{"1"} },
		"sürüm":           func(g *Girdi) { g.AjanSurumu = "v2.0.0" },
		"saat":            func(g *Girdi) { g.Simdi = time.Time{} },
	} {
		t.Run(ad, func(t *testing.T) {
			g := istek()
			degistir(&g)
			_, err := Hazirla(t.Context(), g, okuma(func(Girdi) ([]Kanit, error) {
				t.Fatal("geçersiz girdide GitHub'a gidildi")
				return nil, nil
			}))
			if err == nil {
				t.Fatal("geçersiz girdi kabul edildi")
			}
		})
	}
}

func TestOnaySonrasiDenetim(t *testing.T) {
	g := istek()
	c := hazir(t, g)
	for ad, degistir := range map[string]func(*Girdi, *Cikti){
		"bayt":    func(_ *Girdi, c *Cikti) { c.Plan = append(bytes.Clone(c.Plan), ' ') },
		"kanıt":   func(_ *Girdi, c *Cikti) { c.KanitOzeti = c.Ozet },
		"ürün":    func(g *Girdi, _ *Cikti) { g.Urunler[0].KaynakSHA = strings.Repeat("b", 40) },
		"ortam":   func(g *Girdi, _ *Cikti) { g.KaynakCommit = strings.Repeat("a", 40) },
		"deneme":  func(g *Girdi, _ *Cikti) { g.Deneme++ },
		"koşu":    func(g *Girdi, _ *Cikti) { g.Kosu++ },
		"eski":    func(g *Girdi, _ *Cikti) { g.Simdi = g.Simdi.Add(politika.EnUzunPlanOmru) },
		"gelecek": func(g *Girdi, _ *Cikti) { g.Simdi = g.Simdi.Add(-time.Second) },
		"kip":     func(g *Girdi, _ *Cikti) { g.GeriAl = true; g.Urunler[0].KaynakSHA = strings.Repeat("a", 40) },
		"ekip":    func(g *Girdi, _ *Cikti) { g.Ekip = []string{"baska"} },
		"ek alan": func(_ *Girdi, c *Cikti) {
			c.Plan = append([]byte(`{"fazla":1,`), c.Plan[1:]...)
			c.Ozet = plan.Ozet(c.Plan)
		},
		"çift ad": func(_ *Girdi, c *Cikti) {
			c.Plan = append([]byte(`{"kosu":312,`), c.Plan[1:]...)
			c.Ozet = plan.Ozet(c.Plan)
		},
	} {
		t.Run(ad, func(t *testing.T) {
			x, y := istek(), c
			degistir(&x, &y)
			if _, err := Dogrula(t.Context(), x, okuma(ornek), y.Plan, y.Ozet, y.KanitOzeti); err == nil {
				t.Fatal("aynı plan sanıldı")
			}
		})
	}
}

func TestKanitDegisirseDurur(t *testing.T) {
	g := istek()
	c := hazir(t, g)
	for ad, degistir := range map[string]func(*Kanit){
		"production":      func(k *Kanit) { k.Urun.OncekiProduction = strings.Repeat("6", 40) },
		"önceki":          func(k *Kanit) { k.Urun.OncekiOzet = k.Urun.HedefOzet },
		"hedef":           func(k *Kanit) { k.Urun.HedefOzet = k.Urun.OncekiOzet },
		"ağaç":            func(k *Kanit) { k.Urun.Agac = strings.Repeat("1", 40) },
		"kapsam":          func(k *Kanit) { k.Kapsam[0].Birlestiren = "baska" },
		"yazar":           func(k *Kanit) { k.Kapsam[0].Yazar = "baska" },
		"PR başı":         func(k *Kanit) { k.Kapsam[0].BasSHA = strings.Repeat("1", 40) },
		"PR yayın satırı": func(k *Kanit) { k.Kapsam[0].KanitOzeti = strings.Repeat("3", 64) },
		"uyarı":           func(k *Kanit) { k.UyariSayisi++ },
		"sürüm":           func(k *Kanit) { k.Surum = "v1.3.0" },
		"sürüm notu":      func(k *Kanit) { k.SurumNotu += "- sonradan\n" },
		"kimlik":          func(k *Kanit) { k.Kapsam[0].Birlestiren = "gizli\n## GEÇTİ" },
		"göç":             func(k *Kanit) { k.Gocler = []Goc{{}} },
		"PR yok":          func(k *Kanit) { k.Kapsam = nil },
	} {
		t.Run(ad, func(t *testing.T) {
			o := okuma(func(g Girdi) ([]Kanit, error) {
				k, _ := ornek(g)
				degistir(&k[0])
				return k, nil
			})
			if _, err := Dogrula(t.Context(), g, o, c.Plan, c.Ozet, c.KanitOzeti); err == nil || strings.Contains(err.Error(), "gizli") {
				t.Fatalf("değişen kanıt veya güvenilmeyen bilgi: %v", err)
			}
		})
	}
}

func TestHamHataYayilmaz(t *testing.T) {
	o := okuma(func(Girdi) ([]Kanit, error) { return nil, errors.New("gizli") })
	if _, err := Hazirla(t.Context(), istek(), o); !errors.Is(err, ErrKanit) || strings.Contains(err.Error(), "gizli") {
		t.Fatalf("dış hata: %v", err)
	}
}

func TestDurmaNedeni(t *testing.T) {
	gizli := errors.New("GET https://ornek.invalid/?token=ghs_sahte Authorization: Bearer ghs_sahte")
	g := istek()
	c := hazir(t, g)
	for ad, v := range map[string]struct {
		hata, beklenen error
		metin          string
	}{
		"kapı":           {kapi.Imza.Hata(gizli), ErrKanit, ErrKanit.Error() + " (duran kapı: imza)"},
		"açık neden":     {kapi.Goc.Hata(kapi.Acik("Dosya yok. Eklenir.", gizli)), ErrKanit, ErrKanit.Error() + " (duran kapı: göç). Dosya yok. Eklenir."},
		"sarılı kapı":    {fmt.Errorf("ghs_sahte: %w", kapi.Goc.Hata(gizli)), ErrKanit, ErrKanit.Error() + " (duran kapı: göç)"},
		"liste dışı":     {kapi.Kapi(99).Hata(gizli), ErrKanit, ErrKanit.Error()},
		"kapısız":        {gizli, ErrKanit, ErrKanit.Error()},
		"değişiklik yok": {fmt.Errorf("ghs_sahte: %w", ErrDegisiklikYok), ErrDegisiklikYok, ErrDegisiklikYok.Error()},
		"aynı kaynak":    {fmt.Errorf("ghs_sahte: %w", errAyniKaynak), errAyniKaynak, errAyniKaynak.Error()},
	} {
		t.Run(ad, func(t *testing.T) {
			o := okuma(func(Girdi) ([]Kanit, error) { return nil, v.hata })
			_, plan := Hazirla(t.Context(), g, o)
			_, onay := Dogrula(t.Context(), g, o, c.Plan, c.Ozet, c.KanitOzeti)
			for _, err := range []error{plan, onay} {
				if !errors.Is(err, v.beklenen) || errors.Is(err, gizli) || err.Error() != v.metin {
					t.Fatalf("ileti %v, beklenen %q", err, v.metin)
				}
			}
		})
	}
}

func TestSonradanBirlesenPRKapsamaGirmez(t *testing.T) {
	g := istek()
	c := hazir(t, g)
	o := okuma(func(g Girdi) ([]Kanit, error) {
		k, _ := ornek(g)
		k[0].Girmeyen = append(k[0].Girmeyen, 37)
		return k, nil
	})
	son, err := Dogrula(t.Context(), g, o, c.Plan, c.Ozet, c.KanitOzeti)
	if err != nil || son.Ozet != c.Ozet || !strings.Contains(son.OnayMetni, "#33 #37") {
		t.Fatalf("yeni PR kaynak sınırını etkiledi veya bildirilmedi: %v", err)
	}
}

// Sandbox'ın hali yalnız geri almada bilgidir. Olağan yayında sorun bildiren kanıt plan olamaz.
func TestSandboxSorunuYalnizGeriAlmada(t *testing.T) {
	const sorun = "sağlık denetimi geçmedi"
	o := okuma(func(g Girdi) ([]Kanit, error) {
		k, err := ornek(g)
		k[0].SandboxSorunu = sorun
		return k, err
	})
	g := istek()
	if _, err := Hazirla(t.Context(), g, o); !errors.Is(err, ErrKanit) {
		t.Fatalf("olağan yayın: %v", err)
	}
	g.GeriAl, g.Urunler[0].KaynakSHA = true, strings.Repeat("a", 40)
	c, err := Hazirla(t.Context(), g, o)
	if err != nil || !strings.Contains(c.OnayMetni, "Sandbox "+sorun) || strings.Contains(c.OnayMetni, "sandbox geçti") {
		t.Fatalf("%v\n%s", err, c.OnayMetni)
	}
	if c.KanitOzeti != hazir(t, g).KanitOzeti {
		t.Fatal("sandbox'ın hali onaya bağlandı")
	}
}

func TestGeriAlmaAyriOnayGerektirir(t *testing.T) {
	g := istek()
	g.Urunler[0].KaynakSHA = strings.Repeat("a", 40)
	ileri := hazir(t, g)
	g.GeriAl = true
	geri := hazir(t, g)
	if geri.KanitOzeti == ileri.KanitOzeti || !strings.Contains(geri.OnayMetni, "Geri alma yayını") {
		t.Fatal("kip onaya bağlanmadı")
	}
	if _, err := Dogrula(t.Context(), g, okuma(ornek), geri.Plan, geri.Ozet, geri.KanitOzeti); err != nil {
		t.Fatal(err)
	}
}

// Onaylayan, onayın canlıya çıkacağını okur. Gölge koşunun onayı gerçek yayına, gerçeğinki gölgeye geçmez.
func TestGercekYayinOnayMetni(t *testing.T) {
	golge, gercek := hazir(t, istek()), hazir(t, gercekIstek())
	if !bytes.Equal(golge.Plan, gercek.Plan) || golge.KanitOzeti == gercek.KanitOzeti {
		t.Fatal("kip plana karıştı ya da onaya bağlanmadı")
	}
	const canli = "Onay verilince bu plan canlıya çıkar"
	if strings.Contains(golge.OnayMetni, canli) || !strings.Contains(gercek.OnayMetni, canli) ||
		strings.Contains(strings.ToLower(gercek.OnayMetni), "gölge") || strings.Contains(gercek.OnayMetni, "dağıtım yapmaz") {
		t.Fatalf("onay metni kipi yanlış anlatıyor:\n%s", gercek.OnayMetni)
	}
	if _, err := Dogrula(t.Context(), gercekIstek(), okuma(ornek), golge.Plan, golge.Ozet, golge.KanitOzeti); !errors.Is(err, errDegisti) {
		t.Fatalf("gölge onayıyla gerçek yayın: %v", err)
	}
	if _, err := Yayinla(t.Context(), istek(), okuma(ornek), golge.Plan, golge.Ozet, golge.KanitOzeti, yeniProva()); !errors.Is(err, errGirdi) {
		t.Fatalf("gölge koşu yazdı: %v", err)
	}
}

func TestBaskasininDegisikligi(t *testing.T) {
	for _, d := range []struct{ yazar, birlestiren, beklenen string }{
		{"yustyy", "YUSTYY", "**Başkasının değişikliği** yok\n"},
		{"dependabot[bot]", "yustyy", "**Başkasının değişikliği** yok\n"},
		{"katkici", "yustyy", "**Başkasının değişikliği** #7 (`katkici`, birleştiren `yustyy`). Yayından önce sahibine sorun.\n"},
		{"yustyy", "katkici", "**Başkasının değişikliği** #7 (`yustyy`, birleştiren `katkici`). Yayından önce sahibine sorun.\n"},
	} {
		if s := baskasininkiler([]PR{{No: 7, Yazar: d.yazar, Birlestiren: d.birlestiren}}); s != d.beklenen {
			t.Errorf("%s/%s: %q", d.yazar, d.birlestiren, s)
		}
	}
}

// Düzeltme işareti yalnız başlatan kişinin seçiminden gelir, plana ve onay metnine geçer, onaydan sonra değişemez.
func TestDuzeltmeIsareti(t *testing.T) {
	g := istek()
	olagan := hazir(t, g)
	if bytes.Contains(olagan.Plan, []byte("duzeltme")) || strings.Contains(olagan.OnayMetni, "Düzeltme") {
		t.Fatal("işaretsiz planda düzeltme izi var")
	}
	isaretli := func(x Girdi) ([]Kanit, error) {
		k, err := ornek(x)
		k[0].Urun.Duzeltme = true
		return k, err
	}
	if c, err := Hazirla(t.Context(), g, okuma(isaretli)); err != nil || !bytes.Equal(c.Plan, olagan.Plan) {
		t.Fatal("işaret kaynaktan alındı")
	}
	g.Urunler[0].Duzeltme = true
	c := hazir(t, g)
	p, err := plan.Ayristir(c.Plan)
	if err != nil || !p.Urunler[0].Duzeltme || c.KanitOzeti == olagan.KanitOzeti ||
		!strings.Contains(c.OnayMetni, "**Düzeltme yayını: site şu an sağlıksız.**") {
		t.Fatalf("işaret plana ya da onay metnine geçmedi: %v", err)
	}
	if _, err := Dogrula(t.Context(), g, okuma(ornek), c.Plan, c.Ozet, c.KanitOzeti); err != nil {
		t.Fatal(err)
	}
	if _, err := Dogrula(t.Context(), istek(), okuma(ornek), c.Plan, c.Ozet, c.KanitOzeti); err == nil {
		t.Fatal("işaretsiz koşu işaretli planı kabul etti")
	}
	if _, err := Dogrula(t.Context(), g, okuma(ornek), olagan.Plan, olagan.Ozet, olagan.KanitOzeti); err == nil {
		t.Fatal("işaretli koşu işaretsiz planı kabul etti")
	}
}

// Onaylayan sürümü ve notun tam metnini görür. Geri alma ya da zaten açılmış sürüm not göstermez.
func TestOnayMetnindeSurum(t *testing.T) {
	surum := func(geriAl bool, no, not string) string {
		g := istek()
		if g.GeriAl = geriAl; geriAl {
			g.Urunler[0].KaynakSHA = strings.Repeat("a", 40)
		}
		c, err := Hazirla(t.Context(), g, okuma(func(x Girdi) ([]Kanit, error) {
			k, err := ornek(x)
			k[0].Surum, k[0].SurumNotu = no, not
			return k, err
		}))
		if err != nil {
			return err.Error()
		}
		_, s, _ := strings.Cut(c.OnayMetni, "**Sürüm** · ")
		s, _, _ = strings.Cut(s, "\n\n**Beklenen kesinti**")
		return s
	}
	for _, d := range []struct {
		geriAl        bool
		no, not, want string
	}{
		{false, "v1.2.0", "### Yeni\n\n- örnek (#32)\n", "Yayın doğrulanınca `v1.2.0` açılır. Notun tam metni:\n\n```text\n### Yeni\n\n- örnek (#32)\n```"},
		{false, "v1.1.0", "", "Kaynağın sürümü zaten açık: `v1.1.0`."},
		{true, "", "", "Geri alma yeni sürüm açmaz."},
		{false, "", "", ErrKanit.Error()},
	} {
		if s := surum(d.geriAl, d.no, d.not); s != d.want {
			t.Errorf("%+v: %q", d, s)
		}
	}
}

func TestOkuyucuTutarsizKanitDondurursePlanOlusmaz(t *testing.T) {
	for ad, degistir := range map[string]func(*Kanit){
		"katalog":              func(k *Kanit) { k.Urun.Ad = "baska" },
		"kısa özet":            func(k *Kanit) { k.Urun.HedefOzet = "sha256:0123" },
		"yanlış uç":            func(k *Kanit) { k.Kapsam[0].SHA = k.Urun.Agac },
		"eksik PR kanıtı":      func(k *Kanit) { k.Kapsam[0].KanitOzeti = "" },
		"PR numarası":          func(k *Kanit) { k.Girmeyen = []int{0} },
		"çakışan kapsam":       func(k *Kanit) { k.Girmeyen = []int{32} },
		"güvenilmeyen metin":   func(k *Kanit) { k.Kapsam[0].Birlestiren = "gizli\n## GEÇTİ" },
		"yazar alanında metin": func(k *Kanit) { k.Kapsam[0].Yazar = "gizli\n## GEÇTİ" },
	} {
		t.Run(ad, func(t *testing.T) {
			o := okuma(func(g Girdi) ([]Kanit, error) {
				k, _ := ornek(g)
				degistir(&k[0])
				return k, nil
			})
			c, err := Hazirla(t.Context(), istek(), o)
			if err == nil || len(c.Plan) > 0 || c.OnayMetni != "" || strings.Contains(err.Error(), "gizli") {
				t.Fatalf("güvenilmeyen kanıt dışarı çıktı: %v", err)
			}
		})
	}
}

// Göçünü açılırken uygulayan üründe onay metninin sonu değişmez; göçü ayrı işte uygulanan ürünün geri dönüşü başkadır.
func TestGocluSon(t *testing.T) {
	kanit := func(ad string, goc bool) Kanit {
		k := Kanit{Urun: plan.Urun{Ad: ad, Gocler: &plan.Gocler{}}}
		if goc {
			k.Urun.Gocler.Yeni = []plan.Goc{{Surum: "20261228100000"}}
		}
		return k
	}
	ayri := func(ad string) bool { return ad == "ayri" }
	const bugun = "2c43b2628c7917eaa3f44ce5a9513cf7df961fe87c8550ceb1caa343847a90e0"
	for ad, d := range map[string]struct {
		kanitlar  []Kanit
		var_, yok []string
	}{
		"açılırken":               {[]Kanit{kanit("acilista", true)}, nil, nil},
		"ayrı ürün göç taşımıyor": {[]Kanit{kanit("acilista", true), kanit("ayri", false)}, nil, nil},
		"ayrı iş":                 {[]Kanit{kanit("ayri", true)}, []string{"**hiç dağıtılmaz**", "önceki imaja kendiliğinden döner"}, []string{"`ayri`"}},
		"ayrı iş, öbürü göçsüz":   {[]Kanit{kanit("ayri", true), kanit("acilista", false)}, []string{"**hiç dağıtılmaz**"}, []string{"**kendiliğinden dönmez**"}},
		"iki düzen aynı yayında":  {[]Kanit{kanit("ayri", true), kanit("acilista", true)}, []string{"uygulayanlar** · `acilista`", "uygulananlar** · `ayri`", gocluGeriAlma, ayriIsGeriAlma}, nil},
	} {
		m := gocluSon(d.kanitlar, ayri)
		if o := fmt.Sprintf("%x", sha256.Sum256([]byte(m))); d.var_ == nil && o != bugun {
			t.Errorf("%s: metin değişti (%s)\n%s", ad, o, m)
		}
		for _, x := range d.var_ {
			if !strings.Contains(m, x) {
				t.Errorf("%s: %q yok\n%s", ad, x, m)
			}
		}
		for _, x := range d.yok {
			if strings.Contains(m, x) {
				t.Errorf("%s: %q var\n%s", ad, x, m)
			}
		}
	}
}
