package uygula

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/docker"
	"github.com/skylab-kulubu/skylab-infra/agent/dokploy"
	"github.com/skylab-kulubu/skylab-infra/agent/gocisi"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/sunucu"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

// sahteIs sahte göç işidir. kos ve topla işin yaptığıdır; nil ise iş göçleri uygular ve tutar.
type sahteIs struct {
	d                   *dunya
	hazirla, kos, topla func() error
	hazirlanan          int
}

func (x *sahteIs) uygula() error {
	x.d.simdi = x.d.simdi.Add(2 * time.Minute)
	x.d.goc.kayit = veritabani.GocKaydi{Surum: yeniGoc}
	return nil
}

func (x *sahteIs) Hazirla(_ context.Context, _ politika.Urun, ozet string) error {
	if x.hazirlanan++; ozet != hedef || len(x.d.yazimlar) != 0 && x.d.isaret() {
		x.d.t.Errorf("imaj %s ilk yazımdan sonra çekiliyor", ozet)
	}
	if x.hazirla != nil {
		return x.hazirla()
	}
	return nil
}

func (x *sahteIs) bak(ne string) {
	y, _, _ := x.d.yarimOku()
	if x.d.yazdi(ne); y.Goc != gunluk.GocBasladi || y.Yon != gunluk.YonIleri {
		x.d.t.Errorf("%s sırasında işaret %+v", ne, y)
	}
}

func (x *sahteIs) Kos(_ context.Context, _ politika.Urun, ozet string) error {
	x.bak("göç işi")
	if x.d.alan != alanOnceki || ozet != hedef {
		x.d.t.Errorf("göç işi koşarken imaj alanı %s, iş %s", x.d.alan, ozet)
	}
	if x.kos != nil {
		return x.kos()
	}
	return x.uygula()
}

func (x *sahteIs) Topla(context.Context, politika.Urun) error {
	x.bak("göç işini topla")
	if x.topla != nil {
		return x.topla()
	}
	return x.uygula()
}

func ayriIs(d *dunya, goc ...string) (politika.Urun, plan.Urun, *sahteIs) {
	u, p := goclu(d, goc...)
	u.Veritabani.Duzen = politika.GocAyriIs
	d.goc.uygula, d.goc.ayri = nil, true // yeni imaj açılınca göç uygulamaz
	x := &sahteIs{d: d}
	d.gocIsi = x
	return u, p, x
}

const (
	sabitle, yaz = "imaj eeeeeeeeeeee", "imaj dddddddddddd"
	gocVeYayin   = sabitle + ", göç işi, " + yaz + ", dağıtım"
)

func (d *dunya) yazildi(t *testing.T, bek string) {
	t.Helper()
	bek = strings.NewReplacer("eeeeeeeeeeee", rapor.KisaOzet(onceki), "dddddddddddd", rapor.KisaOzet(hedef)).Replace(bek)
	if m := strings.Join(d.yazimlar, ", "); m != bek {
		t.Fatalf("yazımlar %q\nbeklenen %q\n%s", m, bek, rapor.Ozet(d.satirlar))
	}
}

// Göç, dağıtımdan önce ve imaj alanı eski özetteyken ayrı işte koşar; yeni özet ancak ondan sonra yazılır.
func TestGocIsiYayin(t *testing.T) {
	d := yeni(t)
	u, p, x := ayriIs(d, yeniGoc)
	s, _ := d.kosPlan(u, p)
	d.bek(s, Yayinda, false, alanHedef, hedef)
	d.yazildi(t, gocVeYayin)
	m := rapor.Ozet(d.satirlar)
	for _, bek := range []string{"göç işi başladı: 1 göç", "göç işi bitti; sahip girişi kapalı", "göç kaydı " + yeniGoc} {
		if !strings.Contains(m, bek) {
			t.Errorf("%q yok\n%s", bek, m)
		}
	}
	if x.hazirlanan != 1 {
		t.Errorf("imaj %d kez çekildi", x.hazirlanan)
	}
	// Yeniden denenince yapacak iş kalmamıştır.
	d.yazimlar = nil
	if s, _ = d.kosPlan(u, p); s.Tur != Yayinda || x.hazirlanan != 1 {
		t.Errorf("%d %s", s.Tur, s.Neden)
	}
	d.yazildi(t, "")
}

// Bekleyen göç yoksa imaj çekilmez, iş koşmaz, giriş açılmaz; yayın göçsüz üründeki gibidir.
func TestGocIsiGocYok(t *testing.T) {
	for ad, goc := range map[string][]string{"yayında göç yok": nil, "göç önceden uygulanmış": {yeniGoc}} {
		t.Run(ad, func(t *testing.T) {
			d := yeni(t)
			u, p, x := ayriIs(d, goc...)
			if goc != nil {
				d.goc.kayit.Surum = yeniGoc
			}
			s, _ := d.kosPlan(u, p)
			d.bek(s, Yayinda, false, alanHedef, hedef)
			d.yazildi(t, yaz+", dağıtım")
			if x.hazirlanan != 0 {
				t.Error("gereksiz yere imaj çekildi")
			}
		})
	}
}

func hata(neden string) error     { return &gocisi.Hata{Neden: neden} }
func belirsiz(neden string) error { return &gocisi.Hata{Neden: neden, Belirsiz: true} }

// Tutmayan göç işinden sonra dağıtım istenmez, imaj alanı eski özette ve koşan görevler eski kalır.
func TestGocIsiTutmaz(t *testing.T) {
	kaldi := func(surum string, kirli bool, err error) func(*sahteIs) error {
		return func(x *sahteIs) error {
			x.d.goc.kayit = veritabani.GocKaydi{Surum: surum, Kirli: kirli}
			return err
		}
	}
	for ad, tc := range map[string]struct {
		kos   func(*sahteIs) error
		tur   Tur
		metin string
	}{
		"çıkış 1, hiçbir şey uygulanmadı": {kaldi(eskiGoc, false, hata("göç komutu 1 koduyla bitti")), Baslamadi, "göç komutu 1 koduyla bitti; dağıtım istenmedi"},
		"çıkış 1, göç yarıda":             {kaldi(yeniGoc, true, hata("göç komutu 1 koduyla bitti")), Yarim, yeniGoc + " yarıda kaldı (dirty)"},
		"çıkış 1 ama göç uygulanmış":      {kaldi(yeniGoc, false, hata("göç komutu 1 koduyla bitti")), Yarim, "göç kaydı " + yeniGoc},
		"çıkış 0, rapor satırı yok":       {kaldi(yeniGoc, false, hata("göç komutu bittiğini söylemedi")), Yarim, "göç komutu bittiğini söylemedi"},
		"süre aşımı, göç yarıda":          {kaldi(yeniGoc, true, hata("göç komutu süresinde bitmedi")), Yarim, "yarıda kaldı (dirty)"},
		"süre aşımı, kilit beklemiş":      {kaldi(eskiGoc, false, hata("göç komutu süresinde bitmedi")), Baslamadi, "süresinde bitmedi"},
		"kayıt tanınmayan sürümde":        {kaldi("20261115000000", false, belirsiz("kap kayboldu")), Yarim, "göç kaydı 20261115000000"},
		"roller bozuk":                    {kaldi(yeniGoc, false, hata("göç işinden sonra veritabanının rolleri bozuk: sahip 1")), Yarim, "rolleri bozuk"},
		"giriş açılamadı":                 {kaldi(eskiGoc, false, belirsiz("sahip girişi açılamadı")), Baslamadi, "sahip girişi açılamadı"},
		"giriş kapatılamadı":              {kaldi(yeniGoc, false, belirsiz("sahip girişi kapatılamadı")), Baslamadi, "sahip girişi kapatılamadı"},
		"iş tuttu dedi, kayıt eski":       {kaldi(eskiGoc, false, nil), Yarim, "beklenen halde değil"},
		"iş tuttu dedi, roller bozuk": {func(x *sahteIs) error {
			x.d.goc.rol = &veritabani.RolSapmasi{}
			return x.uygula()
		}, Yarim, "beklenen halde değil"},
		"kayıt okunamıyor": {func(x *sahteIs) error { x.d.goc.hata = errors.New("Postgres: 57P03"); return belirsiz("kap kayboldu") }, Yarim, "göç kaydı okunamadı"},
		"göç hâlâ sürüyor": {func(x *sahteIs) error {
			x.d.goc.kayit.KilitTutan = 1
			return belirsiz("kap silinemedi")
		}, Yarim, "göç hâlâ sürüyor"},
	} {
		t.Run(ad, func(t *testing.T) {
			d := yeni(t)
			u, p, x := ayriIs(d, yeniGoc)
			x.kos = func() error { return tc.kos(x) }
			s, _ := d.kosPlan(u, p)
			d.bek(s, tc.tur, tc.tur == Yarim, alanOnceki, onceki)
			d.yazildi(t, sabitle+", göç işi")
			if !strings.Contains(s.Neden, tc.metin) || strings.Contains(rapor.Ozet(d.satirlar), "göç işi bitti") {
				t.Errorf("neden %q\n%s", s.Neden, rapor.Ozet(d.satirlar))
			}
			if tc.tur != Yarim {
				return
			}
			if s.Donus != sunucu.DonusGoc || !strings.HasPrefix(s.Neden, "yeni imaj dağıtılmadı: ") {
				t.Errorf("dönüş %q, neden %q", s.Donus, s.Neden)
			}
			// İnsan bakana dek yeniden denenmez; denenirse de aynı kaba bakılır, dağıtım istenmez.
			if y, _, _ := d.k.YarimOku(); y.Goc != gunluk.GocBasladi {
				t.Errorf("işaret %+v", y)
			}
		})
	}
}

// Yeniden denenen yayın bütün kapılardan yeniden geçer: göç uygulanmışsa iş koşmaz, uygulanmamışsa yeniden koşar.
func TestGocIsiYenidenDenenir(t *testing.T) {
	for ad, tc := range map[string]struct {
		surum, yazimlar string
	}{
		"uygulanmış":   {yeniGoc, yaz + ", dağıtım"},
		"uygulanmamış": {eskiGoc, "göç işi, " + yaz + ", dağıtım"}, // alan zaten eski özette,
	} {
		t.Run(ad, func(t *testing.T) {
			d := yeni(t)
			u, p, x := ayriIs(d, yeniGoc)
			x.kos = func() error { d.goc.kayit.Surum = tc.surum; return belirsiz("kap kayboldu") }
			s, _ := d.kosPlan(u, p)
			d.bek(s, Baslamadi, false, alanOnceki, onceki)
			d.yazimlar, x.kos = nil, nil
			s, _ = d.kosPlan(u, p)
			d.bek(s, Yayinda, false, alanHedef, hedef)
			d.yazildi(t, tc.yazimlar)
		})
	}
}

// Ajan iş sürerken ölür: sonraki açılışta ikinci iş başlamaz, aynısının sonucu beklenir ve dağıtım o denemede istenmez.
func TestGocIsiSurerkenOlum(t *testing.T) {
	olsun := func(t *testing.T) (*dunya, politika.Urun, plan.Urun, *sahteIs) {
		d := yeni(t)
		u, p, x := ayriIs(d, yeniGoc)
		x.kos = func() error { panic(oldu{}) }
		if _, oldu_ := d.kosPlan(u, p); !oldu_ {
			t.Fatal("süreç ölmedi")
		}
		if d.alan != alanOnceki || !d.isaret() {
			t.Fatalf("alan %s, işaret %v", d.alan, d.isaret())
		}
		d.yazimlar, x.kos = nil, nil
		return d, u, p, x
	}
	t.Run("iş tutmuş", func(t *testing.T) {
		d, u, p, _ := olsun(t)
		s, _ := d.kosPlan(u, p)
		d.bek(s, Baslamadi, false, alanOnceki, onceki)
		s, _ = d.kosPlan(u, p)
		d.bek(s, Yayinda, false, alanHedef, hedef)
		d.yazildi(t, "göç işini topla, "+yaz+", dağıtım")
	})
	t.Run("iş göçü yarıda bırakmış", func(t *testing.T) {
		d, u, p, x := olsun(t)
		x.topla = func() error {
			d.goc.kayit = veritabani.GocKaydi{Surum: yeniGoc, Kirli: true}
			return hata("göç komutu 1 koduyla bitti")
		}
		s, _ := d.kosPlan(u, p)
		d.bek(s, Yarim, true, alanOnceki, onceki)
		d.yazildi(t, "göç işini topla")
	})
	t.Run("iş hiçbir göç uygulamadan düşmüş", func(t *testing.T) {
		d, u, p, x := olsun(t)
		x.topla = func() error { return hata("göç komutu 1 koduyla bitti") }
		s, _ := d.kosPlan(u, p)
		d.bek(s, Baslamadi, false, alanOnceki, onceki)
	})
	t.Run("kap açılmadan ölmüş", func(t *testing.T) {
		d, u, p, x := olsun(t)
		x.topla = func() error { return belirsiz("göç kabı yok") }
		s, _ := d.kosPlan(u, p)
		d.bek(s, Baslamadi, false, alanOnceki, onceki)
		s, _ = d.kosPlan(u, p)
		d.bek(s, Yayinda, false, alanHedef, hedef)
		d.yazildi(t, "göç işini topla, göç işi, "+yaz+", dağıtım")
	})
	t.Run("yeniden ölmüş", func(t *testing.T) {
		d, u, p, x := olsun(t)
		x.topla = func() error { panic(oldu{}) }
		if _, oldu_ := d.kosPlan(u, p); !oldu_ {
			t.Fatal("süreç ölmedi")
		}
		x.topla = nil
		s, _ := d.kosPlan(u, p)
		d.bek(s, Baslamadi, false, alanOnceki, onceki)
		d.yazildi(t, "göç işini topla, göç işini topla")
	})
	t.Run("ajan düzgünce duruyor", func(t *testing.T) {
		d := yeni(t)
		u, p, x := ayriIs(d, yeniGoc)
		var iptal context.CancelFunc
		d.ctx, iptal = context.WithCancel(t.Context())
		x.kos = func() error { iptal(); return x.uygula() } // iş durmaya rağmen biter
		if _, durdu := d.kosPlan(u, p); !durdu || !d.isaret() {
			t.Fatal("yayın durmadı")
		}
		d.yazildi(t, sabitle+", göç işi")
		d.ctx = nil
		s, _ := d.kosPlan(u, p)
		d.bek(s, Baslamadi, false, alanOnceki, onceki)
	})
	t.Run("iş bittikten sonra, dağıtımdan önce", func(t *testing.T) {
		d := yeni(t)
		u, p, _ := ayriIs(d, yeniGoc)
		d.imajYaz = func() error {
			if d.goc.kayit.Surum == yeniGoc {
				panic(oldu{})
			}
			return nil
		}
		if _, oldu_ := d.kosPlan(u, p); !oldu_ {
			t.Fatal("süreç ölmedi")
		}
		d.yazimlar, d.imajYaz = nil, nil
		s, _ := d.kosPlan(u, p)
		d.bek(s, Baslamadi, false, alanOnceki, onceki)
		s, _ = d.kosPlan(u, p)
		d.bek(s, Yayinda, false, alanHedef, hedef)
		d.yazildi(t, yaz+", dağıtım")
	})
}

// Bir kapı tutmazsa iş koşmaz, giriş açılmaz, production'a bir şey yazılmaz.
func TestGocIsiKapilari(t *testing.T) {
	for ad, tc := range map[string]struct {
		boz   func(*dunya, *sahteIs)
		tur   Tur
		neden string
	}{
		"uygulamanın adresi uymuyor": {func(_ *dunya, x *sahteIs) {
			x.hazirla = func() error { return hata("uygulamanın veritabanı adresi beklenen biçimde değil") }
		}, Yazilmadi, "beklenen biçimde değil"},
		"imaj çekilemiyor": {func(_ *dunya, x *sahteIs) { x.hazirla = func() error { return belirsiz("imaj çekilemedi") } }, Bekle, "imaj çekilemedi"},
		"roller bozuk":     {func(d *dunya, _ *sahteIs) { d.goc.rol = &veritabani.RolSapmasi{} }, Yazilmadi, "göç kapısı tutmadı"},
		"kayıt dirty":      {func(d *dunya, _ *sahteIs) { d.goc.kayit.Kirli = true }, Yazilmadi, "göç kapısı tutmadı"},
		"uzun açık işlem":  {func(d *dunya, _ *sahteIs) { d.goc.mesgul.UzunIslem = 1 }, Bekle, "uzun açık işlem"},
		"kayıt okunamıyor": {func(d *dunya, _ *sahteIs) { d.goc.hata = errors.New("Postgres: 57P03") }, Bekle, "göç kaydı okunamadı"},
		"iş bağlı değil":   {func(d *dunya, _ *sahteIs) { d.gocIsi = nil }, Yazilmadi, "göç işini koşturamıyor"},
	} {
		t.Run(ad, func(t *testing.T) {
			d := yeni(t)
			u, p, x := ayriIs(d, yeniGoc)
			tc.boz(d, x)
			s, _ := d.kosPlan(u, p)
			d.bek(s, tc.tur, false, alanEtiket, onceki)
			d.yazildi(t, "")
			if !strings.Contains(s.Neden, tc.neden) {
				t.Errorf("neden %q", s.Neden)
			}
		})
	}
	// İmaj alanı eski özete sabitlenemezse de iş başlamaz.
	d := yeni(t)
	u, p, _ := ayriIs(d, yeniGoc)
	d.imajYaz = func() error { return errors.New("HTTP 500") }
	s, _ := d.kosPlan(u, p)
	if strings.Contains(strings.Join(d.yazimlar, " "), "göç") || d.dagitimSayisi() != 0 || s.Tur == Yayinda {
		t.Errorf("%d %q %v", s.Tur, s.Neden, d.yazimlar)
	}
}

// Göç işi dakikalar sürer ve ortak kilit elle yapılan bir yayını durdurmaz: işten sonra kapılar yeniden okunur. Araya giren
// yayının üstüne yazılmaz, dağıtım istenmez.
func TestGocIsiAraya(t *testing.T) {
	alanYabanc := urun.Imaj + "@" + yabanc
	alanDegis := func(d *dunya) { d.alan = alanYabanc }
	for ad, tc := range map[string]struct {
		araya       func(*dunya)
		is          error // işin sonucu
		tur         Tur
		alan, kosan string
		neden       string
	}{
		"GHCR :production başka özette":   {func(d *dunya) { d.ghcr = yabanc }, nil, Baslamadi, alanOnceki, onceki, "GHCR :production"},
		"production dalı ilerlemiş":       {func(d *dunya) { d.konu = "Yayın (toplu 4243)" }, nil, Baslamadi, alanOnceki, onceki, "izini taşımıyor"},
		"imaj alanı değişmiş":             {alanDegis, nil, Yarim, alanYabanc, onceki, "imaj alanını başkası değiştirmiş"},
		"imaj alanı etikete dönmüş":       {func(d *dunya) { d.alan = alanEtiket }, nil, Yarim, alanEtiket, onceki, "imaj alanını başkası değiştirmiş"},
		"imaj alanına yeni özet yazılmış": {func(d *dunya) { d.alan = alanHedef }, nil, Yarim, alanHedef, onceki, "imaj alanını başkası değiştirmiş"},
		"planda olmayan imaj koşuyor":     {func(d *dunya) { d.kosan, d.tanim = yabanc, alanYabanc }, nil, Yarim, alanOnceki, yabanc, "yayın öncesi özette değil"},
		"servis yeni özete geçiyor":       {func(d *dunya) { d.tanim, d.swarm = alanHedef, "updating" }, hata("göç komutu 1 koduyla bitti"), Yarim, alanOnceki, onceki, "yayın öncesi özette değil"},
		"önceki imaj sağlığını yitirmiş":  {func(d *dunya) { d.kotu, d.kotuluk = onceki, "sagliksiz" }, hata("göç komutu 1 koduyla bitti"), Yarim, alanOnceki, onceki, "görevleri sağlıklı değil"},
		"kayıt defteri girişi eklenmiş":   {func(d *dunya) { d.kimlik = true }, nil, Baslamadi, alanOnceki, onceki, "kimliği dolu"},
		"Dokploy okunamıyor":              {func(d *dunya) { d.hata["uygulama"] = errors.New("HTTP 502") }, nil, Yarim, alanOnceki, onceki, "en uzun süresi doldu"},
		"iş tutmamış, alan değişmiş":      {alanDegis, hata("göç komutu 1 koduyla bitti"), Yarim, alanYabanc, onceki, "1 koduyla bitti; imaj alanını"},
	} {
		t.Run(ad, func(t *testing.T) {
			d := yeni(t)
			u, p, x := ayriIs(d, yeniGoc)
			x.kos = func() error {
				tc.araya(d)
				d.bekleyen = append(d.bekleyen, d.simdi.Add(24*time.Hour)) // araya giren yayının sıradaki işi
				if tc.is != nil {
					return tc.is
				}
				return x.uygula()
			}
			s, _ := d.kosPlan(u, p)
			d.bek(s, tc.tur, tc.tur == Yarim, tc.alan, tc.kosan)
			if !strings.Contains(s.Neden, tc.neden) {
				t.Errorf("neden %q", s.Neden)
			}
			if len(d.bekleyen) != 1 {
				t.Error("başkasının sıradaki işi silindi")
			}
			if tc.tur == Baslamadi {
				if !strings.Contains(s.Neden, "dağıtım istenmedi") || d.dagitimSayisi() != 0 {
					t.Errorf("neden %q, yazımlar %v", s.Neden, d.yazimlar)
				}
				return
			}
			d.yazildi(t, sabitle+", göç işi")
			if s.Donus != sunucu.DonusAraya || !strings.Contains(rapor.Ozet(d.satirlar), "ajan başkasının yazdığı imaj alanının üstüne yazmadı") {
				t.Errorf("dönüş %q\n%s", s.Donus, rapor.Ozet(d.satirlar))
			}
		})
	}
	t.Run("ajan iş sürerken ölmüş, alan değişmiş", func(t *testing.T) {
		d := yeni(t)
		u, p, x := ayriIs(d, yeniGoc)
		x.kos = func() error { panic(oldu{}) }
		if _, oldu_ := d.kosPlan(u, p); !oldu_ {
			t.Fatal("süreç ölmedi")
		}
		alanDegis(d)
		s, _ := d.kosPlan(u, p)
		d.bek(s, Yarim, true, alanYabanc, onceki)
		d.yazildi(t, sabitle+", göç işi, göç işini topla")
	})
}

// Ajan iş sürerken ağı kesilen ya da yeniden başlayan önceki görevi araya giren yayın sanmaz: sağlıklı olmasını bekler.
func TestGocIsiGorevYenidenBasliyor(t *testing.T) {
	for ad, gorev := range map[string]docker.Gorev{
		"başlıyor":      {Ozet: onceki, Saglik: "starting"},
		"kabı açılmış":  {Saglik: "starting"},
		"güncelleniyor": {Ozet: onceki, Saglik: "healthy"},
	} {
		t.Run(ad, func(t *testing.T) {
			d := yeni(t)
			u, p, x := ayriIs(d, yeniGoc)
			var hazir time.Time
			x.kos = func() error {
				hazir = d.simdi.Add(90 * time.Second)
				if ad == "güncelleniyor" { // gece sır yenilemesi: aynı özet yeniden dağıtılıyor
					d.swarm = "updating"
				}
				return hata("göç komutu 1 koduyla bitti")
			}
			d.gorevler = func(ozet string) []docker.Gorev {
				if d.simdi.Before(hazir) {
					return []docker.Gorev{gorev}
				}
				d.swarm = "completed"
				return []docker.Gorev{{Ozet: ozet, Saglik: "healthy"}}
			}
			s, _ := d.kosPlan(u, p)
			d.bek(s, Baslamadi, false, alanOnceki, onceki)
			d.yazildi(t, sabitle+", göç işi")
			if d.simdi.Before(hazir) {
				t.Error("beklenmedi")
			}
		})
	}
}

// Ajan dağıtım istemeden bıraktığı yayını kapatırken ölür. Yeniden açılınca o arada yapılmış yayının üstüne yazmaz.
func TestGocIsiVazgecerkenOlum(t *testing.T) {
	alanYabanc := urun.Imaj + "@" + yabanc
	// İş tutmamış, ajan önceki görevin sağlıklı olmasını beklerken ölmüş.
	isTutmamis := func(d *dunya, x *sahteIs) {
		saglik := "starting"
		d.gorevler = func(ozet string) []docker.Gorev { return []docker.Gorev{{Ozet: ozet, Saglik: saglik}} }
		x.kos = func() error {
			d.olum = func() bool { saglik = "healthy"; return true }
			return hata("göç komutu 1 koduyla bitti")
		}
	}
	// Ajan yeni özeti alana yazmış, dağıtımı isteyemeden ölmüş.
	alanYazilmis := func(d *dunya, _ *sahteIs) {
		d.imajYaz = func() error {
			if d.goc.kayit.Surum == yeniGoc {
				d.alan = alanHedef
				panic(oldu{})
			}
			return nil
		}
	}
	for ad, tc := range map[string]struct {
		olum        func(*dunya, *sahteIs)
		arada       func(*dunya)
		tur         Tur
		alan, kosan string
	}{
		"iş tutmamış, araya giren yok":     {isTutmamis, nil, Baslamadi, alanOnceki, onceki},
		"iş tutmamış, alan değişmiş":       {isTutmamis, func(d *dunya) { d.alan = alanYabanc }, Yarim, alanYabanc, onceki},
		"iş tutmamış, başka yayın koşuyor": {isTutmamis, func(d *dunya) { d.alan, d.kosan, d.tanim = alanYabanc, yabanc, alanYabanc }, Yarim, alanYabanc, yabanc},
		"alan yazılmış, araya giren yok":   {alanYazilmis, nil, Baslamadi, alanOnceki, onceki},
		"alan yazılmış, alan değişmiş":     {alanYazilmis, func(d *dunya) { d.alan = alanYabanc }, Yarim, alanYabanc, onceki},
		"alan yazılmış, başka yayın sürüyor": {alanYazilmis, func(d *dunya) {
			d.alan, d.suren, d.bitis = alanYabanc, yabanc, d.simdi.Add(time.Hour)
			d.kayitli = append(d.kayitli, dokploy.Dagitim{Durum: "running", Olusturma: damga(d.simdi)})
		}, Yarim, alanYabanc, onceki},
		"alan yazılmış, biri yeni özeti dağıtmış": {alanYazilmis, func(d *dunya) { d.kosan, d.tanim = hedef, alanHedef }, Yarim, alanHedef, hedef},
	} {
		t.Run(ad, func(t *testing.T) {
			d := yeni(t)
			u, p, x := ayriIs(d, yeniGoc)
			tc.olum(d, x)
			if _, oldu_ := d.kosPlan(u, p); !oldu_ {
				t.Fatal("süreç ölmedi")
			}
			d.olum, d.imajYaz, x.kos, x.topla = nil, nil, nil, func() error { return belirsiz("göç kabı yok") }
			if tc.arada != nil {
				tc.arada(d)
			}
			d.bekleyen = append(d.bekleyen, d.simdi.Add(24*time.Hour)) // başkasının sıradaki işi
			s, _ := d.kosPlan(u, p)
			d.bek(s, tc.tur, tc.tur == Yarim, tc.alan, tc.kosan)
			if len(d.bekleyen) != 1 || d.dagitimSayisi() != 0 {
				t.Errorf("yazımlar %v", d.yazimlar)
			}
			if tc.tur == Yarim {
				if s.Donus != sunucu.DonusAraya {
					t.Errorf("dönüş %q", s.Donus)
				}
				return
			}
			d.bekleyen = nil
			s, _ = d.kosPlan(u, p)
			d.bek(s, Yayinda, false, alanHedef, hedef)
		})
	}
}

// İstenen dağıtımı Dokploy başlatmazsa yol göçsüz üründeki gibidir: sıradaki iş ajanındır, silinir.
func TestGocIsiDagitimBaslamadi(t *testing.T) {
	kayip := func(d *dunya) func() (bool, error) {
		return func() (bool, error) { return false, errors.New("zaman aşımı") }
	}
	t.Run("istek hiç ulaşmamış", func(t *testing.T) {
		d := yeni(t)
		u, p, _ := ayriIs(d, yeniGoc)
		d.dagit = kayip(d)
		s, _ := d.kosPlan(u, p)
		d.bek(s, Baslamadi, false, alanOnceki, onceki)
		d.yazildi(t, gocVeYayin+", "+sabitle)
		if !strings.Contains(s.Neden, "istek geri alındı") {
			t.Errorf("neden %q", s.Neden)
		}
		d.dagit = nil
		s, _ = d.kosPlan(u, p)
		d.bek(s, Yayinda, false, alanHedef, hedef)
	})
	t.Run("istek ajan iptal ederken ölünce sıraya girmiş", func(t *testing.T) {
		d := yeni(t)
		u, p, _ := ayriIs(d, yeniGoc)
		d.dagit = kayip(d)
		d.imajYaz = func() error {
			if d.dagitimSayisi() == 1 {
				panic(oldu{})
			}
			return nil
		}
		if _, oldu_ := d.kosPlan(u, p); !oldu_ {
			t.Fatal("süreç ölmedi")
		}
		if y, _, _ := d.k.YarimOku(); y.Yon != gunluk.YonIptal || y.Goc != gunluk.GocBitti {
			t.Fatalf("işaret %+v", y)
		}
		d.imajYaz, d.yazimlar, d.bekleyen = nil, nil, []time.Time{d.simdi.Add(time.Hour)}
		s, _ := d.kosPlan(u, p)
		d.bek(s, Baslamadi, false, alanOnceki, onceki)
		d.yazildi(t, "kuyruktan sil, "+sabitle)
	})
}

// Göç tutup dağıtım düşerse önceki imaj yeni şemayla açılabildiği için ajan kendiliğinden döner; ağır göçte dönmez.
func TestGocIsiGeriDonus(t *testing.T) {
	d := yeni(t)
	u, p, _ := ayriIs(d, yeniGoc)
	d.kotu, d.kotuluk = hedef, "sagliksiz"
	s, _ := d.kosPlan(u, p)
	d.bek(s, GeriAlindi, false, alanOnceki, onceki)
	if d.goc.kayit.Surum != yeniGoc {
		t.Error("göç geri alındı")
	}

	d = yeni(t)
	u, p, _ = ayriIs(d, yeniGoc)
	p.Gocler.Yeni[0].Agir = true
	d.kotu, d.kotuluk = hedef, "sagliksiz"
	s, _ = d.kosPlan(u, p)
	d.bek(s, Yarim, true, alanHedef, hedef)
}

// Görev göç uygulamadığı için dağıtım göçsüz üründeki kadar beklenir; göç işinin süresi ondan sayılmaz.
func TestGocIsiSuresi(t *testing.T) {
	d := yeni(t)
	u, p, x := ayriIs(d, yeniGoc)
	if UrunSureleri(u) != UrunSureleri(urun) {
		t.Error("göçü ayrı işte uygulanan ürünün süreleri uzun")
	}
	x.kos = func() error { d.simdi = d.simdi.Add(14 * time.Minute); return x.uygula() }
	s, _ := d.kosPlan(u, p)
	d.bek(s, Yayinda, false, alanHedef, hedef)
}
