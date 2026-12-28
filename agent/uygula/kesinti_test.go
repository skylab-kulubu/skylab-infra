package uygula

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/dokploy"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/sunucu"
)

// bellekIsaret bellekte duran işarettir. an, dünyadaki her yazımın ve işaret değişikliğinin önünde ve arkasında koşar.
type bellekIsaret struct {
	y  *gunluk.Yarim
	an func()
}

func (b *bellekIsaret) arasinda(is func() error) error {
	b.an()
	err := is()
	b.an()
	return err
}

func (b *bellekIsaret) YarimOku() (gunluk.Yarim, bool, error) {
	if b.y == nil {
		return gunluk.Yarim{}, false, nil
	}
	return *b.y, true, nil
}
func (b *bellekIsaret) YarimYaz(y gunluk.Yarim) error {
	return b.arasinda(func() error { b.y = &y; return nil })
}
func (b *bellekIsaret) Kapat(Tur) error { return b.arasinda(func() error { b.y = nil; return nil }) }

type kesilenDokploy struct{ *dunya }

func (k kesilenDokploy) ImajYaz(ctx context.Context, id, imaj string) error {
	return k.bellek.arasinda(func() error { return k.dunya.ImajYaz(ctx, id, imaj) })
}
func (k kesilenDokploy) DagitimIste(ctx context.Context, id, baslik string) error {
	return k.bellek.arasinda(func() error { return k.dunya.DagitimIste(ctx, id, baslik) })
}
func (k kesilenDokploy) SiradanCikar(ctx context.Context, id string) error {
	return k.bellek.arasinda(func() error { return k.dunya.SiradanCikar(ctx, id) })
}

type kesilenIs struct {
	GocIsi
	d *dunya
}

func (k kesilenIs) Hazirla(ctx context.Context, u politika.Urun, ozet string) error {
	return k.d.bellek.arasinda(func() error { return k.GocIsi.Hazirla(ctx, u, ozet) })
}

func (k kesilenIs) Kos(ctx context.Context, u politika.Urun, ozet string) error {
	return k.d.bellek.arasinda(func() error { return k.GocIsi.Kos(ctx, u, ozet) })
}

var (
	alanYabanc       = urun.Imaj + "@" + yabanc
	kesintiDuzenleri = map[string]func(*dunya) (politika.Urun, plan.Urun){
		"göçsüz ürün":                 func(*dunya) (politika.Urun, plan.Urun) { return urun, pl },
		"açılışta göçlü, göç var":     func(d *dunya) (politika.Urun, plan.Urun) { return goclu(d, yeniGoc) },
		"açılışta göçlü, göç yok":     func(d *dunya) (politika.Urun, plan.Urun) { return goclu(d) },
		"göçü ayrı işte, göç var":     func(d *dunya) (politika.Urun, plan.Urun) { return ayriIsKesilen(d, yeniGoc) },
		"göçü ayrı işte, göç yok":     func(d *dunya) (politika.Urun, plan.Urun) { return ayriIsKesilen(d) },
		"göçü ayrı işte, iş tutmamış": func(d *dunya) (politika.Urun, plan.Urun) { return isTutmaz(d) },
	}
	kesintiHalleri = map[string]func(*dunya){
		"yayın tutuyor":       func(*dunya) {},
		"yeni özet sağlıksız": func(d *dunya) { d.kotu, d.kotuluk = hedef, "sagliksiz" },
		"istek kayboluyor": func(d *dunya) {
			d.dagit = func() (bool, error) { d.dagit = nil; return false, errors.New("zaman aşımı") }
		},
		"kuyruk tıkalı": func(d *dunya) {
			d.dagit = func() (bool, error) { d.dagit, d.mesgul = nil, d.simdi.Add(6*time.Minute); return true, nil }
		},
		"istek kayboluyor, kuyruk okunamıyor": func(d *dunya) {
			d.dagit = func() (bool, error) {
				d.dagit, d.hata["kuyruk"] = nil, errors.New("zaman aşımı")
				return false, nil
			}
		},
		"alan yazılınca eski imaj yeniden dağıtılıyor": func(d *dunya) {
			d.imajYaz = func() error {
				d.imajYaz, d.suren, d.bitis = nil, onceki, d.simdi.Add(time.Minute)
				d.kayitli = append(d.kayitli, dokploy.Dagitim{Durum: "running", Olusturma: damga(d.simdi)})
				return nil
			}
		},
	}
	// elleYayin araya giren yayının alanı yazdıktan sonra vardığı yerdir.
	elleYayin = map[string]func(*dunya){
		"yalnız alan yazılmış": func(*dunya) {},
		"dağıtımı sırada":      func(d *dunya) { d.bekleyen = append(d.bekleyen, d.simdi.Add(24*time.Hour)) },
		"dağıtımı bitmiş": func(d *dunya) {
			d.kosan, d.tanim, d.suren, d.bekleyen = yabanc, alanYabanc, "", nil
			d.kayitli = append(d.kayitli, dokploy.Dagitim{Durum: "done", Olusturma: damga(d.simdi)})
		},
	}
)

// Ajan her yazımın ve işaret değişikliğinin önünde ve arkasında bir kez ölür. O arada kimse bir şey yapmadıysa yeniden başlayan
// ajan ürünü hiç ölmemiş gibi aynı yere getirir. Araya elle bir yayın girdiyse onun yazdığı imaj alanının üstüne yazmaz,
// sıradaki işini silmez, dağıtım istemez ve yayını tutmuş saymaz.
func TestHerAndaKesinti(t *testing.T) {
	for duzen, kur := range kesintiDuzenleri {
		for hal, boz := range kesintiHalleri {
			t.Run(duzen+", "+hal, func(t *testing.T) {
				t.Parallel()
				// dunyaKur ajanı n'inci anda öldürür (0: hiç) ve o ana dek geçen anları sayar.
				dunyaKur := func(n int) (d *dunya, u politika.Urun, p plan.Urun, anlar *int) {
					d, anlar = kayitsiz(t), new(int)
					d.bellek = &bellekIsaret{an: func() {
						if *anlar++; *anlar == n {
							panic(oldu{})
						}
					}}
					u, p = kur(d)
					boz(d)
					return d, u, p, anlar
				}
				// bitir ürünü sonuna götürür: başlamayan yayın yeniden denenir.
				bitir := func(d *dunya, u politika.Urun, p plan.Urun) string {
					for range 4 {
						d.simdi = d.simdi.Add(time.Minute)
						if s, _ := d.kosPlan(u, p); s.Tur != Baslamadi && s.Tur != Bekle {
							return fmt.Sprintf("sonuç %d, alan %s, koşan %s", s.Tur, d.alan, d.kosan)
						}
					}
					return "bitmedi"
				}
				d, u, p, anlar := dunyaKur(0)
				beklenen := bitir(d, u, p)
				if *anlar < 8 || beklenen == "bitmedi" {
					t.Fatalf("%d an, %s", *anlar, beklenen)
				}
				olum := func(n int) (*dunya, politika.Urun, plan.Urun, bool) {
					d, u, p, _ := dunyaKur(n)
					for range 4 {
						d.simdi = d.simdi.Add(time.Minute)
						s, oldu_ := d.kosPlan(u, p)
						if oldu_ {
							d.bellek.an = func() {}
							return d, u, p, true
						}
						if s.Tur != Baslamadi && s.Tur != Bekle {
							break
						}
					}
					return nil, u, p, false
				}
				for n := 1; ; n++ {
					d, u, p, oldu_ := olum(n)
					if !oldu_ {
						if n <= *anlar {
							t.Errorf("an %d: ajan ölmedi", n)
						}
						return
					}
					onceki_ := strings.Join(d.yazimlar, ", ")
					if m := bitir(d, u, p); m != beklenen {
						t.Errorf("an %d (%s): %s\nbeklenen %s\n%s", n, onceki_, m, beklenen, rapor.Ozet(d.satirlar))
					}
					for ad, gir := range elleYayin {
						d, u, p, _ := olum(n)
						y, yarim, _ := d.yarimOku()
						d.alan = alanYabanc
						gir(d)
						yazilan, sirada := len(d.yazimlar), len(d.bekleyen)
						s, _ := d.kosPlan(u, p)
						kalan := slices.DeleteFunc(slices.Clone(d.yazimlar[yazilan:]), func(x string) bool { return x == "göç işini topla" })
						tamam := s.Tur == Yazilmadi
						if yarim {
							tamam = s.Tur == Yarim && (s.Donus == sunucu.DonusAraya || s.Donus == sunucu.DonusBaskaAlan)
						}
						if !tamam || d.alan != alanYabanc || len(kalan) != 0 || len(d.bekleyen) != sirada {
							t.Errorf("an %d (%s), %s: sonuç %d (%s), dönüş %q, alan %s, yazılan %v, işaret %+v", n, onceki_, ad, s.Tur, s.Neden, s.Donus, d.alan, d.yazimlar[yazilan:], y)
						}
					}
				}
			})
		}
	}
}

// Ajan yaşarken elle yayın yapılır: yeni imaj çekilirken, son kapı okunurken, göç işi koşarken ya da ajanın herhangi bir
// beklemesinde. Ajan ondan sonra imaj alanını yazmaz, dağıtım istemez, sıradaki işi silmez ve yayını tutmuş saymaz.
func TestBeklerkenElleYayin(t *testing.T) {
	for duzen, kur := range kesintiDuzenleri {
		for hal, boz := range kesintiHalleri {
			for ad, gir := range elleYayin {
				t.Run(duzen+", "+hal+", "+ad, func(t *testing.T) {
					t.Parallel()
					for n := 1; ; n++ {
						d := kayitsiz(t)
						d.bellek = &bellekIsaret{an: func() {}}
						u, p := kur(d)
						boz(d)
						an, yazilan, cekilirken, kapida := 0, -1, false, false
						bekle := func() bool {
							if an++; an == n {
								d.alan = alanYabanc
								gir(d)
								yazilan = len(d.yazimlar)
							}
							return false
						}
						d.olum, d.kapida = bekle, func() { once := yazilan; bekle(); kapida = kapida || once != yazilan }
						if x, ayri := d.gocIsi.(*sahteIs); ayri {
							isi := x.uygula
							if x.kos != nil {
								isi = x.kos
							}
							x.hazirla = func() error { bekle(); cekilirken = yazilan >= 0; return nil }
							x.kos = func() error { bekle(); return isi() }
						}
						var s Sonuc
						for range 4 {
							d.simdi = d.simdi.Add(time.Minute)
							if s, _ = d.kosPlan(u, p); yazilan >= 0 || s.Tur != Baslamadi && s.Tur != Bekle {
								break
							}
						}
						if yazilan < 0 {
							if n < 3 {
								t.Errorf("%d bekleme", n-1)
							}
							return
						}
						tamam := s.Tur == Yazilmadi || s.Tur == Yarim && (s.Donus == sunucu.DonusAraya || s.Donus == sunucu.DonusBaskaAlan)
						if kapida && s.Tur == Yayinda { // yayın o okumadan önce doğrulanmıştı
							tamam = true
						}
						if cekilirken { // hiçbir yazım başlamadı: kurtarma da gerekmez
							tamam = s.Tur == Yazilmadi && !d.isaret()
						}
						if !tamam || d.alan != alanYabanc || len(d.yazimlar) != yazilan {
							t.Errorf("bekleme %d (%v): sonuç %d (%s), dönüş %q, alan %s, sonra yazılan %v", n, d.yazimlar[:yazilan], s.Tur, s.Neden, s.Donus, d.alan, d.yazimlar[yazilan:])
						}
					}
				})
			}
		}
	}
}

// ayriIsKesilen göç kabı ajanla birlikte ölmeyen iştir: başlamışsa göçü uygulanmıştır, başlamamışsa kap yoktur.
func ayriIsKesilen(d *dunya, goc ...string) (politika.Urun, plan.Urun) {
	u, p, x := ayriIs(d, goc...)
	x.topla = func() error {
		if d.goc.kayit.Surum == yeniGoc {
			return nil
		}
		return belirsiz("göç kabı yok")
	}
	return u, p
}

// isTutmaz ilk denemesinde hiçbir göç uygulamadan düşen iştir.
func isTutmaz(d *dunya) (politika.Urun, plan.Urun) {
	u, p := ayriIsKesilen(d, yeniGoc)
	x := d.gocIsi.(*sahteIs)
	x.kos = func() error { x.kos = nil; return hata("göç komutu 1 koduyla bitti") }
	return u, p
}
