package uygula

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

// vt sahte veritabanıdır: kayda kadar olan göçlerin nesneleri vardır (doğrulama sorgusu = sürüm). uygula yeni imaj
// açılınca kayda ne olduğudur.
type vt struct {
	kayit  veritabani.GocKaydi
	mesgul veritabani.Mesguliyet
	uygula func(*vt)
	hata   error
	indeks veritabani.Indeksler
	// bakinca kayıt her okunmadan önce koşar: o ana dek veritabanında olanlar.
	bakinca func(*vt)
	// ayri: ürün göç yapamayan rolle koşar; rol denetimi koşar ve rol'ü verir.
	ayri bool
	rol  error
}

const eskiGoc, yeniGoc = "20261201120000", "20261202120000"

func (v *vt) GocKaydi(context.Context, politika.Veritabani) (veritabani.GocKaydi, error) {
	if v.bakinca != nil {
		v.bakinca(v)
	}
	return v.kayit, v.hata
}
func (v *vt) Dogrula(_ context.Context, _, sorgu string) (bool, error) {
	return v.kayit.Uygulandi(sorgu), v.hata
}
func (v *vt) Mesgul(context.Context, string, []string) (veritabani.Mesguliyet, error) {
	return v.mesgul, v.hata
}
func (v *vt) TabloBoylari(context.Context, string, []string) (veritabani.Boylar, error) {
	return veritabani.Boylar{}, v.hata
}
func (v *vt) Indeksler(context.Context, string) (veritabani.Indeksler, error) {
	return v.indeks, v.hata
}

// RolDenetimi göçünü açılışta uygulayan üründe koşmaz; koşarsa testler düşer.
func (v *vt) RolDenetimi(context.Context, politika.Veritabani) error {
	if !v.ayri {
		return errors.New("rol denetimi beklenmiyordu")
	}
	return v.rol
}
func (v *vt) OrtamdaMi(context.Context, string, string, string, bool) (bool, error) {
	return true, nil
}
func (v *vt) SaglikPayi(context.Context, string) (time.Duration, error) { return time.Minute, nil }
func (v *vt) KokDizin(context.Context) (string, error)                  { return "/", nil }
func (v *vt) Uygun(context.Context, politika.Urun) error                { return nil }

// goclu veritabanı olan bir ürün ve planıdır.
func goclu(d *dunya, yeni ...string) (politika.Urun, plan.Urun) {
	d.goc = &vt{kayit: veritabani.GocKaydi{Surum: eskiGoc}, uygula: func(v *vt) {
		if len(yeni) > 0 {
			v.kayit.Surum = yeni[len(yeni)-1]
		}
	}}
	u, p := urun, pl
	u.Goc, u.Veritabani = true, politika.Veritabani{Ad: "deneme", Duzen: politika.GocAcilista, Kayit: politika.KayitGolangMigrate,
		AracKilidi: "deneme", GocTablosu: "schema_migrations"}
	p.Gocler = &plan.Gocler{ProductionSon: eskiGoc, OncekiAcilir: true}
	for _, s := range yeni {
		p.Gocler.Yeni = append(p.Gocler.Yeni, plan.Goc{Surum: s, Dogrulama: s})
	}
	return u, p
}

func TestGocluYayin(t *testing.T) {
	d := yeni(t)
	u, p := goclu(d, yeniGoc)
	s, _ := d.kosPlan(u, p)
	d.bek(s, Yayinda, false, alanHedef, hedef)
	if m := rapor.Ozet(d.satirlar); !strings.Contains(m, "göç kaydı "+eskiGoc) || !strings.Contains(m, "göç kaydı "+yeniGoc) {
		t.Fatal(m)
	}
}

// Önceki deneme göçü uygulayıp düştüyse göç geri alınmaz: sonraki yayın veritabanını ileride bulur ve çıkar.
func TestGocOncedenUygulanmis(t *testing.T) {
	d := yeni(t)
	u, p := goclu(d, yeniGoc)
	d.goc.kayit.Surum = yeniGoc
	s, _ := d.kosPlan(u, p)
	d.bek(s, Yayinda, false, alanHedef, hedef)
}

func TestGocKapisiTutmazsaYazilmaz(t *testing.T) {
	for ad, tc := range map[string]struct {
		boz   func(*vt)
		tur   Tur
		neden string
	}{
		"kayıt başka sürümde":   {func(v *vt) { v.kayit.Surum = "20261115000000" }, Yazilmadi, "göç kapısı tutmadı"},
		"yarıda kalmış göç":     {func(v *vt) { v.kayit.Kirli = true }, Yazilmadi, "göç kapısı tutmadı"},
		"uzun açık işlem":       {func(v *vt) { v.mesgul.UzunIslem = 1 }, Bekle, "1 uzun açık işlem"},
		"veritabanı okunamıyor": {func(v *vt) { v.hata = errors.New("Postgres: 57P03 başlıyor") }, Bekle, "Postgres 57P03"},
	} {
		t.Run(ad, func(t *testing.T) {
			d := yeni(t)
			u, p := goclu(d, yeniGoc)
			tc.boz(d.goc)
			s, _ := d.kosPlan(u, p)
			d.bek(s, tc.tur, false, alanEtiket, onceki)
			if len(d.yazimlar) != 0 || len(s.Sagliksiz) != 0 || !strings.Contains(s.Neden, tc.neden) {
				t.Fatalf("neden %q, yazımlar %v, sağlıksız %v", s.Neden, d.yazimlar, s.Sagliksiz)
			}
		})
	}
}

// Göç taşıyan yayın tutmazsa ajan geri dönmez: durur, göç kaydını ve adımları yazar.
func TestGocluYayinGeriDonmez(t *testing.T) {
	bas := func(d *dunya) time.Duration { return d.simdi.Sub(saat0) }
	for ad, tc := range map[string]struct {
		boz   func(*dunya)
		metin string
		hizli bool
	}{
		"görevler sağlıksız":  {func(d *dunya) { d.kotu, d.kotuluk = hedef, "sagliksiz" }, yeniGoc + ", temiz", false},
		"site yanıt vermiyor": {func(d *dunya) { d.kotu, d.kotuluk = hedef, "dis" }, yeniGoc + ", temiz", false},
		"göç yarıda kaldı": {func(d *dunya) {
			d.kotu, d.kotuluk = hedef, "sagliksiz"
			d.goc.uygula = func(v *vt) { v.kayit = veritabani.GocKaydi{Surum: yeniGoc, Kirli: true} }
		}, yeniGoc + ", dirty", true},
		"göç uygulanmadı": {func(d *dunya) { d.goc.uygula = nil }, eskiGoc + ", temiz", false},
	} {
		t.Run(ad, func(t *testing.T) {
			d := yeni(t)
			u, p := goclu(d, yeniGoc)
			tc.boz(d)
			s, _ := d.kosPlan(u, p)
			d.bek(s, Yarim, true, alanHedef, hedef)
			m := rapor.Ozet(d.satirlar)
			if d.dagitimSayisi() != 1 || !strings.Contains(m, tc.metin) || !strings.Contains(m, "ajan kendiliğinden geri dönmez") {
				t.Fatalf("dağıtım %d\n%s", d.dagitimSayisi(), m)
			}
			// Yarıda kalan göçte yerleşme süresinin dolması beklenmez.
			if tc.hizli && bas(d) > 2*time.Minute {
				t.Fatalf("%s sürdü", bas(d))
			}
		})
	}
}

// Şema değişmediyse veritabanı olan üründe de önceki özete dönülür; kayıt beklenen yerde değilse dönülmez.
func TestGocsuzYayinVeritabanliUrun(t *testing.T) {
	d := yeni(t)
	u, p := goclu(d)
	d.kotu, d.kotuluk = hedef, "sagliksiz"
	s, _ := d.kosPlan(u, p)
	d.bek(s, GeriAlindi, false, alanOnceki, onceki)
	for ad, uygula := range map[string]func(*vt){
		"yarıda kalmış göç": func(v *vt) { v.kayit.Kirli = true },
		"başka sürüm":       func(v *vt) { v.kayit.Surum = yeniGoc },
		"okunamıyor":        func(v *vt) { v.hata = errors.New("Postgres: 57P03") },
	} {
		t.Run(ad, func(t *testing.T) {
			d := yeni(t)
			u, p := goclu(d)
			d.kotu, d.kotuluk, d.goc.uygula = hedef, "sagliksiz", uygula
			s, _ := d.kosPlan(u, p)
			d.bek(s, Yarim, true, alanHedef, hedef)
			if d.dagitimSayisi() != 1 {
				t.Fatal("şema değişmişken geri dönüldü")
			}
		})
	}
}

// Ajan göçü başlatacak dağıtımdan önce ölürse kapıların geçerliliği kalmamıştır: yazılan imaj alanı geri alınır ve yayın
// baştan denenir. Dağıtım başlamışsa sonucu izlenir.
func TestGocluYaridaKesilme(t *testing.T) {
	t.Run("dağıtım istenmedi", func(t *testing.T) {
		d := yeni(t)
		u, p := goclu(d, yeniGoc)
		d.imajYaz = func() error { d.alan = alanHedef; panic(oldu{}) }
		if _, oldu_ := d.kosPlan(u, p); !oldu_ {
			t.Fatal("süreç ölmedi")
		}
		d.imajYaz = nil
		d.goc.mesgul.UzunIslem = 1 // o arada uzun bir işlem başlamış
		s, _ := d.kosPlan(u, p)
		d.bek(s, Baslamadi, false, alanOnceki, onceki)
		s, _ = d.kosPlan(u, p)
		d.bek(s, Bekle, false, alanOnceki, onceki)
		d.goc.mesgul.UzunIslem = 0
		s, _ = d.kosPlan(u, p)
		d.bek(s, Yayinda, false, alanHedef, hedef)
		if d.dagitimSayisi() != 1 {
			t.Fatalf("yazımlar %v", d.yazimlar)
		}
	})
	t.Run("dağıtım sürüyor", func(t *testing.T) {
		d := yeni(t)
		u, p := goclu(d, yeniGoc)
		d.olum = func() bool { return d.dagitimSayisi() == 1 }
		if _, oldu_ := d.kosPlan(u, p); !oldu_ {
			t.Fatal("süreç ölmedi")
		}
		d.olum = nil
		s, _ := d.kosPlan(u, p)
		d.bek(s, Yayinda, false, alanHedef, hedef)
		if d.dagitimSayisi() != 1 {
			t.Fatalf("yazımlar %v", d.yazimlar)
		}
	})
}

// Yeni görev göçleri uygularken geçen süre düşüş sayılmaz: veritabanı olan üründe yerleşme daha uzun beklenir.
func TestGocluSure(t *testing.T) {
	d := yeni(t)
	u, p := goclu(d, yeniGoc)
	d.gorevler = yavasGorevler(d, 9*time.Minute)
	s, _ := d.kosPlan(u, p)
	d.bek(s, Yayinda, false, alanHedef, hedef)
}
