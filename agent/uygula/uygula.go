// Package uygula, yayın ajanının yayını production'a yazdığı tek yerdir: bir ürünü onaylı plandaki özete getirir, doğrular;
// doğrulama tutmazsa ürünü yayın öncesi özete döndürür.
//
// Yazılan iki şey vardır ve ikisi de aynı makinedeki Dokploy API'sine kısa birer istektir: imaj alanı ve dağıtım.
// Çağıran, ortak yayın kilidini Kos'un başından sonuna tutar; kilit bırakıldığında ürün ya yeni özette doğrulanmıştır,
// ya geri dönmüştür, ya da yarım yayın işareti (gunluk.Yarim) yerindedir.
//
// Dağıtım istekten sonra Dokploy'da, ajanın dışında sürer. Bu yüzden işaret ilk yazımdan önce diske yazılır ve ancak
// sonuç doğrulanınca silinir. Ajan arada ölürse yeniden başlayınca Kos'u aynı kayıtla çağırır: Kos işareti görür, önce
// Dokploy'daki dağıtımın bitmesini bekler ve koşan özeti okur; yalnız eksik kalanı yazar.
//
// Yanıtı gelmeyen bir istek körlemesine yinelenmez: imaj alanı geri okunur, dağıtım kaydı ve kuyruk aranır.
//
// Dokploy'un kuyruğu bütün uygulamalar için ortaktır. Kuyruk doluyken yazım başlamaz. İstekten sonra araya başka bir
// uygulamanın dağıtımı girerse sırada geçen süre yayının süresinden sayılmaz; sıra Sira süresinde gelmezse istek kuyruktan
// silinir, imaj alanı eski özete döner ve yayın sonra yeniden denenir (koşan görevlere hiç dokunulmamıştır).
//
// Göçü ayrı işte uygulanan üründe (politika.GocAyriIs) dağıtımdan önce göç işi koşar (gocKos). İş boyunca imaj alanı eski
// özete sabittir; yeni özet ancak göç kaydı, nesneler ve roller doğrulanınca yazılır.
package uygula

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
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

// Dokploy okunan ve yazılan uçlardır (testte sahte).
type Dokploy interface {
	sunucu.Dokploy
	SiraOku(ctx context.Context, id string) (dokploy.Sira, error)
	ImajYaz(ctx context.Context, id, imaj string) error
	DagitimIste(ctx context.Context, id, baslik string) error
	SiradanCikar(ctx context.Context, id string) error
}

// Isaret yarım yayın işaretinin durduğu günlük kaydıdır (gunluk.Kayit). Kapat ürünün sonucunu yazar, sonra işareti kaldırır.
// Sonuç işaretten çıkarılmaz: dağıtım istemeden bırakılan yayının işareti de yeni özete doğru yazılmıştır.
type Isaret interface {
	YarimOku() (gunluk.Yarim, bool, error)
	YarimYaz(gunluk.Yarim) error
	Kapat(Tur) error
}

// Tur bir ürünün sonucudur.
type Tur int

const (
	// Yazilmadi: bir kapı tutmadı; production'a hiçbir şey yazılmadı.
	Yazilmadi Tur = iota
	// Bekle: hiçbir şey yazılmadı ve o an yazılamıyor (bir kaynak okunamadı ya da Dokploy meşgul); sonra yeniden denenir.
	Bekle
	// Baslamadi: Dokploy istenen dağıtımı başlatmadı; istek geri alındı, koşan görevler değişmedi. Sonra yeniden denenebilir.
	Baslamadi
	// Yayinda: ürün yeni özette ve doğrulandı.
	Yayinda
	// GeriAlindi: yeni özet doğrulanamadı; ürün yayın öncesi özete döndü ve o doğrulandı.
	GeriAlindi
	// Yarim: yazım başladı ama ne yeni ne eski özet doğrulanabildi. İşaret yerinde kalır; insan bakmalı.
	Yarim
)

// Sonuc ürünün sonucu ve kısa nedenidir (rapora girebilir).
type Sonuc struct {
	Tur   Tur
	Neden string
	// Sagliksiz yalnız Bekle'de doludur: ilk yazımdan önce site dışarıdan yanıt verdi ama sağlıklı değil; denetimin
	// satırlarıdır. Kısa sürebilir, ne kadar bekleneceğine çağıran karar verir.
	Sagliksiz []rapor.Satir
	// Donus yalnız Yarim'da anlamlıdır: önceki imaj için verilen karar.
	Donus sunucu.Donus
}

// Sureler en uzun beklemelerdir.
type Sureler struct {
	// Aralik iki okuma arasındaki bekleme.
	Aralik time.Duration
	// Dagitim bir Dokploy dağıtımının bitmesi için.
	Dagitim time.Duration
	// Yerlesme bütün görevlerin yeni özete geçip sağlıklı olması için.
	Yerlesme time.Duration
	// Dogrulama yerleşmeden sonra geçici bir denetim sonucunun geçmesi için.
	Dogrulama time.Duration
	// Sira istenen dağıtımın Dokploy kuyruğunda sırasını beklemesi için; Yon'dan sayılmaz.
	Sira time.Duration
	// Yon bir yönün bütünü için: yeni özete gitmek bu kadar, tutmazsa geri dönmek ayrıca bu kadar sürebilir. Süreler
	// ajanın o işe başladığı andan sayılır; ajanın kapalı kaldığı zaman sayılmaz. Kesin sınır değildir: süre iki okuma
	// arasında denetlenir, başlamış bir denetim ortasında kesilmez. Yanıt vermeyen sitede bu yaklaşık 3 dakika ekler.
	Yon time.Duration
}

// UrunSureleri ürünün süreleridir; ortak kilit bir üründe iki Yon süresi kadar tutulur (kuyruk beklemesi ve süreyi aşan
// son denetim hariç). Göçsüz üründe dağıtım 4, yerleşme 4, doğrulama 2 dakika: yön başına 10, toplam 20 dakika. Veritabanı
// olan üründe yeni görev açılırken göçleri uygular; dağıtım ve yerleşme üç kat uzun beklenir, yön başına 26 dakika. Göçü ayrı
// işte uygulanan üründe görev göç uygulamaz: süreler göçsüz üründeki gibidir, göç işi (en çok 15 dakika) ayrıca sürer.
func UrunSureleri(u politika.Urun) Sureler {
	s := Sureler{Aralik: 10 * time.Second, Dagitim: 4 * time.Minute, Yerlesme: 4 * time.Minute, Dogrulama: 2 * time.Minute,
		Sira: 5 * time.Minute}
	if u.Goc && u.Veritabani.Duzen != politika.GocAyriIs {
		s.Dagitim, s.Yerlesme = 3*s.Dagitim, 3*s.Yerlesme
	}
	s.Yon = s.Dagitim + s.Yerlesme + s.Dogrulama
	return s
}

// GocIsi göçü ayrı işte uygulanan ürünün göç işidir. Hataları *gocisi.Hata'dır; ajan duruyorsa bağlamın hatası da olabilir.
type GocIsi interface {
	// Hazirla ilk yazımdan önce yeni imajı çeker.
	Hazirla(ctx context.Context, u politika.Urun, ozet string) error
	// Kos göçleri sahip girişiyle uygular; döndüğünde göç kabı bitmiş, giriş kapanmıştır.
	Kos(ctx context.Context, u politika.Urun, ozet string) error
	// Topla ajan iş sürerken durduysa koşan aynı kabın bitmesini bekler, girişi kapatır ve sonucu Kos gibi söyler; yeni iş
	// başlatmaz.
	Topla(ctx context.Context, u politika.Urun) error
}

// kayipOkuma: kuyrukta da dağıtım kayıtlarında da olmayan bir istek art arda bu kadar okumadan sonra kaybolmuş sayılır.
const kayipOkuma = 6

// Uygulayici ürünleri uygular.
type Uygulayici struct {
	Dokploy Dokploy
	Denetci *sunucu.Denetci
	Sureler Sureler
	// GocIsi yalnız göçü ayrı işte uygulanan üründe gerekir.
	GocIsi GocIsi
	// Yaz rapor satırlarını, Ayrinti yalnız sunucuda kalan ham hata metinlerini alır.
	Yaz     func(...rapor.Satir)
	Ayrinti func(format string, a ...any)
	// Uyu ve Saat testte değişir.
	Uyu  func(ctx context.Context, d time.Duration) error
	Saat func() time.Time
}

// gecici: o an yazılamıyor ya da okunamıyor. durdu: bir kapı ya da denetim tutmadı. baslamadi: Dokploy istenen dağıtımı
// başlatmadı ve artık başlatmayacak. ulasilmaz: yeni görevler yerinde ve sağlıklı ama yönün süresi boyunca siteye
// dışarıdan bağlanılamadı; eski imaj da aynı kesintinin arkasında olacağı için geri dönülmez. gocDustu: göç işi tutmadı ve
// veritabanına dokunmuş olabilir; yeni imaj hiç dağıtılmadı. araya: imaj alanında bu yayının yazmadığı bir değer var.
type (
	gecici struct {
		neden     string
		sagliksiz []rapor.Satir
	}
	durdu     struct{ neden string }
	baslamadi struct{ neden string }
	gocDustu  struct{ neden string }
	araya     struct{}
	ulasilmaz struct{}
)

func (g *gecici) Error() string    { return g.neden }
func (d *durdu) Error() string     { return d.neden }
func (b *baslamadi) Error() string { return b.neden }
func (g *gocDustu) Error() string  { return g.neden }
func (*araya) Error() string       { return "imaj alanını başkası değiştirmiş" }
func (*ulasilmaz) Error() string {
	return "görevler sağlıklı ama siteye dışarıdan bağlanılamıyor"
}

// errSure yönün en uzun süresi doldu.
var errSure = errors.New("yazımın en uzun süresi doldu")

func dur(format string, a ...any) error { return &durdu{fmt.Sprintf(format, a...)} }

// is bir ürünün bir uygulamasıdır.
type is struct {
	*Uygulayici
	isaret Isaret
	u      politika.Urun
	p      plan.Urun
	kosu   int64
	id     string    // Dokploy uygulamasının kimliği
	bitis  time.Time // içinde olunan yönün süresinin sonu
	// okunmayan: ilk yazımdan sonra okunamadığı bir kez yazılmış dış kaynaklar.
	okunmayan map[string]bool
	// isGocu göç işinin uygulayacağı göçlerin sayısı, isOncesi kaydın işten önceki izidir (yalnız GocAyriIs).
	isGocu   int
	isOncesi string
}

// Kos ürünü plandaki özete getirir. Ortak kilit tutulurken çağrılır. Bağlam iptal edilirse (ajan duruyor) hata döner;
// işaret olduğu gibi kalır ve ajan yeniden başlayınca aynı kayıtla yeniden çağırır.
func (y *Uygulayici) Kos(ctx context.Context, isaret Isaret, u politika.Urun, p plan.Urun, kosu int64) (Sonuc, error) {
	i := &is{Uygulayici: y, isaret: isaret, u: u, p: p, kosu: kosu, okunmayan: map[string]bool{}}
	s, err := i.kos(ctx)
	if ctx.Err() != nil {
		return Sonuc{}, ctx.Err()
	}
	return s, err
}

func (i *is) kos(ctx context.Context) (Sonuc, error) {
	yarim, var_, err := i.isaret.YarimOku()
	if err != nil || var_ && yarim.Urun != i.u.Ad {
		i.ayrinti("yarım yayın işareti: %v", err)
		return i.yarim(sunucu.DonusBelirsiz, "yarım yayın işareti okunamadı ya da başka bir ürünün")
	}
	if var_ && yarim.Yon == gunluk.YonGeri {
		return i.geri(ctx)
	}
	if var_ && yarim.Yon == gunluk.YonIptal {
		return i.iptal(ctx, yarim, "Dokploy istenen dağıtımı başlatmadı")
	}
	err = i.getir(ctx, gunluk.YonIleri)
	if err == nil {
		return i.bitti(Yayinda, "yeni özet yayında ve doğrulandı")
	}
	if ctx.Err() != nil {
		return Sonuc{}, ctx.Err()
	}
	yarim, basladi, okuma := i.isaret.YarimOku()
	var g *gecici
	var b *baslamadi
	var u *ulasilmaz
	var gd *gocDustu
	var ar *araya
	switch {
	case okuma != nil:
		return i.yarim(sunucu.DonusBelirsiz, "yarım yayın işareti okunamadı")
	case !basladi && errors.As(err, &g):
		s, err := i.son(Bekle, g.neden)
		s.Sagliksiz = g.sagliksiz
		return s, err
	case !basladi:
		return i.son(Yazilmadi, err.Error())
	case errors.As(err, &b) && yarim.Goc != "" && !yarim.DagitimIstendi:
		return i.vazgec(ctx, yarim, b.neden)
	case errors.As(err, &b):
		return i.iptal(ctx, yarim, b.neden)
	case errors.As(err, &gd):
		i.satir(sunucu.GocDurdu(i.u, i.gocKaydi(ctx))...)
		return i.yarim(sunucu.DonusGoc, "yeni imaj dağıtılmadı: "+gd.neden)
	case errors.As(err, &ar) || i.arayaGirmis(ctx, err):
		return i.arayaGirdi(sunucu.DonusBaskaAlan, "yeni özet yayına alınamadı: "+ar.Error())
	case errors.As(err, &u):
		return i.yarim(sunucu.DonusUlasilmaz, "yeni özet koşuyor, geri dönülmedi: "+u.Error())
	}
	i.yaz(rapor.Kaldi, "yeni özet yayına alınamadı: "+err.Error())
	otomatik, satirlar := sunucu.GeriAlma(i.u, i.p, i.gocKaydi(ctx))
	i.satir(satirlar...)
	if !otomatik {
		return i.yarim(sunucu.DonusKarari(i.p), "geri dönüş elle: "+err.Error())
	}
	neden := err.Error()
	if err := i.don(yarim, gunluk.YonGeri); err != nil {
		return i.yarim(sunucu.DonusVar, "geri dönüş başlamadı: "+err.Error())
	}
	s, err := i.geri(ctx)
	if err == nil && s.Tur == GeriAlindi {
		s.Neden += "; neden: " + neden
	}
	return s, err
}

// don yönü diske yazar: ajan burada ölürse yeniden başlayınca yayını yeniden denemez, dönüşü sürdürür.
func (i *is) don(y gunluk.Yarim, yon string) error {
	if err := i.isaret.YarimYaz(gunluk.Yarim{Urun: i.u.Ad, Yon: yon, Ozet: i.p.OncekiOzet, Baslama: y.Baslama, Goc: y.Goc}); err != nil {
		i.ayrinti("yarım yayın işareti: %v", err)
		return dur("yarım yayın işareti diske yazılamadı")
	}
	return nil
}

func (i *is) geri(ctx context.Context) (Sonuc, error) {
	err := i.getir(ctx, gunluk.YonGeri)
	switch {
	case err == nil:
		neden := "geri alındı"
		// İleri yönün silinemeyen isteği hâlâ sırada olabilir. İmaj alanı artık eski özet olduğu için zararsızdır.
		if s, err := i.Dokploy.SiraOku(ctx, i.id); err == nil && s.Bekleyen {
			neden += "; kuyrukta bekleyen istek eski imajı dağıtacak"
		}
		return i.bitti(GeriAlindi, neden)
	case ctx.Err() != nil:
		return Sonuc{}, ctx.Err()
	}
	if ar := (*araya)(nil); errors.As(err, &ar) || i.arayaGirmis(ctx, err) {
		return i.arayaGirdi(sunucu.DonusBaskaAlan, "geri dönüş yapılmadı: "+ar.Error())
	}
	return i.yarim(sunucu.DonusVar, "geri dönüş tamamlanamadı: "+err.Error())
}

// alanBizim imaj alanında bu yayından önceki ya da bu yayının yazdığı bir değer olduğunu söyler. Değilse araya başka bir
// yayın girmiştir: alanın üstüne yazılmaz, sıradaki iş de onundur ve silinmez.
func (i *is) alanBizim(a dokploy.Uygulama) bool {
	return slices.Contains([]string{i.u.Imaj + ":production", i.u.Imaj + "@" + i.p.OncekiOzet, i.u.Imaj + "@" + i.p.HedefOzet}, a.Imaj)
}

// tazeAlan uygulamayı yeniden okur ve alanın hâlâ bu yayının olduğuna bakar. Ajanın Dokploy'a her yazımından hemen önce
// çağrılır: önceki okumadan beri imaj çekilmiş, süren bir dağıtım ya da kuyruk beklenmiş olabilir ve ortak kilit elle
// yapılan bir yayını durdurmaz.
func (i *is) tazeAlan(ctx context.Context) (a dokploy.Uygulama, err error) {
	err = i.okuyana(ctx, func() (err error) { a, err = i.uygulama(ctx); return err })
	if err == nil && !i.alanBizim(a) {
		err = &araya{}
	}
	return a, err
}

// arayaGirmis tutmayan bir yazımdan sonra alana bir kez bakar: beklenirken elle yayın yapılmışsa neden odur ve operatöre
// önceki imaja dönme adımları yazılmaz. Alan okunamazsa beklemez, bilinen neden kalır: bozuk imaj koşuyor olabilir.
func (i *is) arayaGirmis(ctx context.Context, neden error) bool {
	if a, err := i.uygulama(ctx); err != nil || i.alanBizim(a) {
		return false
	}
	i.ayrinti("araya giren yayından önceki neden: %v", neden)
	return true
}

func (i *is) arayaGirdi(d sunucu.Donus, neden string) (Sonuc, error) {
	i.satir(sunucu.ArayaGirdi(i.u, d)...)
	return i.yarim(d, neden)
}

// iptal başlamamış bir dağıtımdan sonra imaj alanını eski özete döndürür. Görevlere dokunulmamış olmalı; dokunulmuşsa
// (ör. iptal sırasında başlamış) ürün geri dönüşle toplanır. Alanı başkası değiştirmişse hiçbir şey yazmaz: ajan iptalden
// önce ya da iptalin ortasında ölmüş, o arada elle yayın yapılmış olabilir.
func (i *is) iptal(ctx context.Context, y gunluk.Yarim, neden string) (Sonuc, error) {
	if err := i.don(y, gunluk.YonIptal); err != nil {
		return i.yarim(sunucu.DonusVar, "başlamayan dağıtım iptal edilemedi: "+err.Error())
	}
	i.bitis = i.simdi().Add(i.Sureler.Dogrulama)
	err := i.okuyana(ctx, func() error {
		a, err := i.uygulama(ctx)
		if err != nil {
			return err
		}
		if !i.alanBizim(a) {
			return &araya{}
		}
		i.bekleyeniSil(ctx, a.ID)
		if err := i.imajAlani(ctx, i.p.OncekiOzet); err != nil {
			return err
		}
		dokunulmadi, err := i.dokunulmadi(ctx)
		if err == nil && !dokunulmadi {
			err = dur("koşan görevler yayın öncesi özette değil")
		}
		return err
	})
	if ctx.Err() != nil {
		return Sonuc{}, ctx.Err()
	}
	if ar := (*araya)(nil); errors.As(err, &ar) {
		return i.arayaGirdi(sunucu.DonusBaskaAlan, neden+"; "+ar.Error())
	}
	if err != nil {
		if otomatik, satirlar := sunucu.GeriAlma(i.u, i.p, i.gocKaydi(ctx)); !otomatik {
			i.satir(satirlar...)
			return i.yarim(sunucu.DonusKarari(i.p), "başlamayan dağıtım iptal edilemedi: "+err.Error())
		}
		i.yaz(rapor.Kaldi, "başlamayan dağıtım iptal edilemedi: "+err.Error())
		if err := i.don(y, gunluk.YonGeri); err != nil {
			return i.yarim(sunucu.DonusVar, "geri dönüş başlamadı: "+err.Error())
		}
		return i.geri(ctx)
	}
	return i.bitti(Baslamadi, neden+"; istek geri alındı, koşan görevler değişmedi")
}

// vazgec göç işinden sonra, ajan dağıtım istemeden bırakılan yayını kapatır. Ürün ajanın bıraktığı gibi değilse araya başka
// bir yayın girmiş sayılır ve hiçbir şey yazılmaz: alanı eski özete döndürmek o yayını bozardı. Sıradaki iş de ajanın
// değildir, silinmez. İşaretin yönü değişmez: ajan burada ölürse yeniden başlayınca aynı denetimden yine geçer.
func (i *is) vazgec(ctx context.Context, y gunluk.Yarim, neden string) (Sonuc, error) {
	i.bitis = i.simdi().Add(i.Sureler.Dogrulama)
	var son error
	err := i.okuyana(ctx, func() error { son = i.eskiHaline(ctx, y); return son })
	if ctx.Err() != nil {
		return Sonuc{}, ctx.Err()
	}
	if err != nil {
		if errors.Is(err, errSure) && son != nil {
			err = son
		}
		if !strings.Contains(neden, err.Error()) {
			neden += "; " + err.Error()
		}
		return i.arayaGirdi(sunucu.DonusAraya, "yeni imaj dağıtılmadı: "+neden)
	}
	return i.bitti(Baslamadi, neden+"; dağıtım istenmedi, koşan görevler değişmedi")
}

// eskiHaline ürünün göç işinden önceki halinde olduğuna bakar; alanda ajanın kendi yazdığı yeni özet duruyorsa eskisini
// yazar. Başka bir yayını gösteren bulgu kesindir. Güncelleme sürüyorsa ya da bir görev sağlıklı değilse (yeniden başlamış
// olabilir) beklenir.
func (i *is) eskiHaline(ctx context.Context, y gunluk.Yarim) error {
	a, err := i.uygulama(ctx)
	if err != nil {
		return err
	}
	eski := a.Imaj == i.u.Imaj+"@"+i.p.OncekiOzet
	// Göç işi bitti işaretinden sonra ajan alanı yazmış, dağıtımı isteyememiş olabilir.
	if !eski && (a.Imaj != i.u.Imaj+"@"+i.p.HedefOzet || y.Goc != gunluk.GocBitti) {
		return &araya{}
	}
	s, g, err := i.swarm(ctx)
	if err != nil {
		return err
	}
	if i.p.OncekiOzet != i.p.HedefOzet && sabit(s, i.p.HedefOzet) ||
		slices.ContainsFunc(g, func(x docker.Gorev) bool { return x.Ozet != "" && x.Ozet != i.p.OncekiOzet }) {
		return dur("koşan görevler yayın öncesi özette değil")
	}
	if !eski {
		if err := i.imajAlani(ctx, i.p.OncekiOzet); err != nil {
			return err
		}
	}
	if !i.oncekiHalde(s, g) {
		return okunmadi("önceki imajın görevleri sağlıklı değil")
	}
	return nil
}

func (i *is) bitti(t Tur, neden string) (Sonuc, error) {
	if err := i.isaret.Kapat(t); err != nil {
		// Ürün doğrulandı ama işaret silinemedi (disk): sonuç değişmez, yalnız sonraki yayın bekletilir.
		i.ayrinti("yarım yayın işareti silinemedi: %v", err)
	}
	return i.son(t, neden)
}

func (i *is) yarim(d sunucu.Donus, neden string) (Sonuc, error) {
	s, err := i.son(Yarim, neden)
	s.Donus = d
	return s, err
}

func (i *is) son(t Tur, neden string) (Sonuc, error) {
	r := map[Tur]rapor.Sonuc{Yazilmadi: rapor.Kaldi, Bekle: rapor.Bekle, Baslamadi: rapor.Bekle, Yayinda: rapor.Gecti, GeriAlindi: rapor.Bilgi, Yarim: rapor.Kaldi}[t]
	i.yaz(r, neden)
	return Sonuc{Tur: t, Neden: neden}, nil
}

// getir ürünü yönün özetine getirir ve doğrular: süren dağıtımı bekle, kapılar, işaret, imaj alanı, dağıtım, yerleşme,
// doğrulama. İşaret bu yönde zaten duruyorsa (ajan yeniden başladı) aynı sıra yalnız eksik kalanı yazar.
func (i *is) getir(ctx context.Context, yon string) error {
	i.bitis = i.simdi().Add(i.Sureler.Yon)
	ozet := i.p.HedefOzet
	if yon == gunluk.YonGeri {
		ozet = i.p.OncekiOzet
	}
	yarim, suren, err := i.isaret.YarimOku()
	if err != nil {
		return err
	}
	var a dokploy.Uygulama
	dagitimBitti := false
	if !suren {
		if a, err = i.ilkKapilar(ctx); err != nil {
			return err
		}
		// Yazım evresi buradan başlar. İşaret diske yazılamazsa hiçbir şey yazılmaz.
		yarim = gunluk.Yarim{Urun: i.u.Ad, Yon: yon, Ozet: ozet, Baslama: i.simdi().UTC()}
		if err := i.isaret.YarimYaz(yarim); err != nil {
			i.ayrinti("yarım yayın işareti: %v", err)
			return dur("yarım yayın işareti diske yazılamadı")
		}
		i.bitis = i.simdi().Add(i.Sureler.Yon)
		if i.isGocu > 0 {
			if a, yarim, err = i.gocKos(ctx, a, yarim); err != nil {
				return err
			}
		}
	} else {
		if yon == gunluk.YonIleri && yarim.Goc == gunluk.GocBasladi {
			i.isOncesi = yarim.GocOncesi
			return i.gocTopla(ctx)
		}
		if yon == gunluk.YonIleri && yarim.Goc == gunluk.GocBitti && !yarim.DagitimIstendi {
			return &baslamadi{"ajan dağıtımdan önce durmuştu"}
		}
		if a, err = i.tazeAlan(ctx); err != nil { // ajan ölüyken elle yayın yapıldıysa sıradaki ya da biten dağıtım da onundur
			return err
		}
		if yon == gunluk.YonGeri && !yarim.DagitimIstendi {
			// İleri yönün hâlâ sırada bekleyen isteği varsa silinir; başlamışsa aşağıda bitmesi beklenir.
			i.bekleyeniSil(ctx, a.ID)
		}
		// Ajan ölmeden önce istediği ya da başkasının başlattığı bir dağıtım sürüyorsa bitmesi beklenir.
		if _, _, err := i.dagitimBitsin(ctx, a.ID); err != nil {
			return err
		}
		if yarim.DagitimIstendi {
			// Görünmediyse istek Dokploy'a ulaşmamıştır; aşağıda koşan özete bakılıp gerekirse yeniden istenir.
			if dagitimBitti, err = i.istenen(ctx, a.ID, yarim.OncekiDagitim, yon); err != nil {
				return err
			}
			if dagitimBitti {
				i.yaz(rapor.Bilgi, "önceden istenmiş Dokploy dağıtımı bitmiş; ikinci kez istenmedi")
			}
		}
		if yon == gunluk.YonIleri && !dagitimBitti && i.p.Gocler.Var() {
			// Göçü dağıtım başlatır ve kapılar yazımdan hemen önceki an için geçerliydi: istek geri alınır, yayın baştan
			// (taze döküm ve kapılarla) denenir. Göç ayrı işte bitmişse yeni deneme uygulanacak göç bulmaz.
			if i.ayri() {
				return &baslamadi{"ajan dağıtımdan önce durmuştu"}
			}
			return &baslamadi{"ajan göçü başlatacak dağıtımdan önce durmuştu"}
		}
		if err := i.okuyana(ctx, func() error { a, err = i.kapilar(ctx, yon, true); return err }); err != nil {
			return err
		}
		if err := i.izKapisi(ctx, true); err != nil {
			return err
		}
	}
	i.id = a.ID
	if err := i.imajAlani(ctx, ozet); err != nil {
		return err
	}
	if !dagitimBitti {
		if err := i.dagit(ctx, a.ID, yarim, ozet); err != nil {
			return err
		}
	}
	if err := i.yerlesme(ctx, yon, ozet); err != nil {
		return err
	}
	return i.dogrula(ctx, yon)
}

// okuyana yazım başladıktan sonra okunamayan bir kaynağı yönün süresi dolana dek yineler. Yazım başlamadan önce
// kullanılmaz: orada kilit bırakılır ve sonra yeniden denenir.
func (i *is) okuyana(ctx context.Context, is func() error) error {
	for {
		err := is()
		var g *gecici
		if !errors.As(err, &g) {
			return err
		}
		if err := i.uyu(ctx); err != nil {
			return err
		}
	}
}

// ilkKapilar ilk yazımdan önceki kapılardır; hiçbirinde kilit altında beklenmez.
func (i *is) ilkKapilar(ctx context.Context) (dokploy.Uygulama, error) {
	if i.ayri() { // imajın inmesi dakikalar sürebilir: kapılar ondan sonra okunur
		if err := i.gocHazirla(ctx); err != nil {
			return dokploy.Uygulama{}, err
		}
	}
	a, err := i.kapilar(ctx, gunluk.YonIleri, false)
	if err != nil {
		return a, err
	}
	// Kuyruk ortak ve tek işçili: doluyken istenen dağıtım öbürlerini beklerdi.
	son, var_, err := i.Dokploy.SonDagitim(ctx, a.ID)
	if err != nil {
		i.ayrinti("Dokploy dağıtımları: %v", err)
		return a, okunmadi("Dokploy dağıtımları okunamadı")
	}
	sira, err := i.Dokploy.SiraOku(ctx, a.ID)
	if err != nil {
		// Kuyruk yalnız bekleme kararını iyileştirir; okunamıyorsa yayın durmaz.
		i.ayrinti("Dokploy kuyruğu: %v", err)
	}
	if var_ && son.Durum == "running" || sira.Toplam > 0 {
		return a, okunmadi("Dokploy'da başka bir dağıtım sürüyor")
	}
	s := i.Denetci.YazimOncesi(ctx, i.u, i.p)
	okunamadi, sagliksiz := "site dışarıdan okunamadı", "site dışarıdan sağlıklı yanıt vermiyor"
	if i.u.Saglik == "" {
		okunamadi, sagliksiz = "görevlerin sağlığı okunamadı", "görevler sağlıklı değil"
	}
	switch {
	case s.Gecici:
		return a, okunmadi(okunamadi)
	case !s.Gecti:
		return a, &gecici{neden: sagliksiz, sagliksiz: s.Satirlar}
	}
	if i.u.Goc {
		g := i.Denetci.GocOncesi(ctx, i.u, i.p, "yazim-oncesi", false)
		if g.Gecici {
			return a, okunmadi("göç şimdi başlayamaz: " + g.Bekleten())
		}
		if !g.Gecti {
			i.satir(g.Satirlar...)
			return a, dur("göç kapısı tutmadı")
		}
		s.Satirlar = append(s.Satirlar, g.Satirlar...)
	}
	if err := i.izKapisi(ctx, false); err != nil {
		return a, err
	}
	i.satir(s.Satirlar...)
	return a, nil
}

// ayri göçün dağıtımdan önce ayrı bir işte uygulandığını söyler.
func (i *is) ayri() bool { return i.u.Goc && i.u.Veritabani.Duzen == politika.GocAyriIs }

// gocHazirla kayda göre bekleyen göç varsa yeni imajı çeker. Kayıt plana uymuyorsa bir şey yapmaz, onu kapılar söyler.
func (i *is) gocHazirla(ctx context.Context) error {
	k := i.gocKaydi(ctx)
	if k == nil {
		return okunmadi("göç kaydı okunamadı")
	}
	kalan, err := i.p.Gocler.Kalan(k.Surum, k.Uygulanan)
	if err != nil || len(kalan) == 0 {
		return nil
	}
	if i.GocIsi == nil {
		return dur("ajan göç işini koşturamıyor")
	}
	if err := i.GocIsi.Hazirla(ctx, i.u, i.p.HedefOzet); err != nil {
		var h *gocisi.Hata
		if errors.As(err, &h) && !h.Belirsiz {
			return dur("%s", h.Neden)
		}
		return okunmadi("göç işi hazırlanamadı: " + err.Error())
	}
	i.isGocu, i.isOncesi = len(kalan), k.Iz()
	return nil
}

// gocKos bekleyen göçleri ayrı işte uygular ve sonucu doğrular; nil dönerse veritabanı yeni imaja hazırdır. İşten önce imaj
// alanı eski özete sabitlenir: iş yarıda kalırsa ondan sonraki hiçbir dağıtım (ör. gece sır yenilemesi) yeni imajı açmaz.
// Hata dönen hiçbir yolda dağıtım istenmez.
func (i *is) gocKos(ctx context.Context, a dokploy.Uygulama, y gunluk.Yarim) (dokploy.Uygulama, gunluk.Yarim, error) {
	if err := i.imajAlani(ctx, i.p.OncekiOzet); err != nil {
		if ctx.Err() != nil {
			return a, y, ctx.Err()
		}
		return a, y, &baslamadi{err.Error()}
	}
	a.Imaj = i.u.Imaj + "@" + i.p.OncekiOzet
	y.Goc, y.GocOncesi = gunluk.GocBasladi, i.isOncesi
	if err := i.isaret.YarimYaz(y); err != nil {
		i.ayrinti("yarım yayın işareti: %v", err)
		return a, y, &baslamadi{"yarım yayın işareti diske yazılamadı"}
	}
	i.yaz(rapor.Bilgi, fmt.Sprintf("göç işi başladı: %d göç, yeni imajın tek seferlik kabında; önceki imaj koşuyor", i.isGocu))
	err := i.GocIsi.Kos(ctx, i.u, i.p.HedefOzet)
	if ctx.Err() != nil {
		return a, y, ctx.Err()
	}
	i.bitis = i.simdi().Add(i.Sureler.Dogrulama)
	if err != nil {
		return a, y, i.gocBitmedi(ctx, err)
	}
	var s sunucu.Sonuc
	err = i.okuyana(ctx, func() error {
		if s = i.Denetci.GocSonrasi(ctx, i.u, i.p, false); s.Gecici {
			return okunmadi(s.Bekleten())
		}
		return nil
	})
	if ctx.Err() != nil {
		return a, y, ctx.Err()
	}
	i.satir(s.Satirlar...)
	if err != nil || !s.Gecti {
		return a, y, &gocDustu{"göç işinden sonra veritabanı beklenen halde değil"}
	}
	i.yaz(rapor.Gecti, "göç işi bitti; sahip girişi kapalı")
	i.bitis = i.simdi().Add(i.Sureler.Yon)
	if a, err = i.dagitimaHazir(ctx); err != nil {
		return a, y, err
	}
	y.Goc = gunluk.GocBitti
	if err := i.isaret.YarimYaz(y); err != nil {
		i.ayrinti("yarım yayın işareti: %v", err)
		return a, y, &baslamadi{"yarım yayın işareti diske yazılamadı"}
	}
	return a, y, nil
}

// dagitimaHazir göç işinden sonra kapıları yeniden okur: iş dakikalar sürebilir ve ortak kilit elle yapılan bir yayını
// durdurmaz. Biri tutmazsa dağıtım istenmez; ürünün bırakıldığı gibi olup olmadığına vazgec bakar.
func (i *is) dagitimaHazir(ctx context.Context) (a dokploy.Uygulama, err error) {
	if err = i.okuyana(ctx, func() (err error) { a, err = i.kapilar(ctx, gunluk.YonIleri, true); return err }); err == nil {
		err = i.izKapisi(ctx, true)
	}
	switch {
	case ctx.Err() != nil:
		return a, ctx.Err()
	case err != nil:
		return a, &baslamadi{"göç işinden sonra kapı tutmadı: " + err.Error()}
	case a.Imaj != i.u.Imaj+"@"+i.p.OncekiOzet:
		return a, &baslamadi{"göç işinden sonra imaj alanı değişmiş"}
	}
	return a, nil
}

// gocTopla ajan göç işi sürerken durduktan sonraki ilk iştir: aynı kabın bitmesi beklenir, ikincisi başlatılmaz. Bu denemede
// dağıtım istenmez; iş tutmuşsa yayın baştan, bütün kapılarla denenir ve uygulanacak göç bulmaz.
func (i *is) gocTopla(ctx context.Context) error {
	i.yaz(rapor.Bilgi, "ajan göç işi sürerken durmuştu; göç kabı koşuyorsa bitmesi bekleniyor")
	if i.GocIsi == nil {
		return &gocDustu{"ajan göç işini koşturamıyor"}
	}
	err := i.GocIsi.Topla(ctx, i.u)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	i.bitis = i.simdi().Add(i.Sureler.Dogrulama)
	if err == nil {
		err = &gocisi.Hata{Neden: "ajan göç işi sürerken durmuştu", Belirsiz: true}
	}
	return i.gocBitmedi(ctx, err)
}

// gocBitmedi başarılı sayılmayan göç işinden sonra ne yapılacağına veritabanından karar verir. Yayın yalnız kayıt temizse
// yeniden denenir ve yalnız şu iki halde: iş hiçbir göç uygulamadı ya da nasıl bittiği bilinmiyor (yeni denemede bütün
// kapılar kayda, nesnelere ve rollere yeniden bakar). İş göç uygulayıp hata verdiyse durulur.
func (i *is) gocBitmedi(ctx context.Context, neden error) error {
	var k *veritabani.GocKaydi
	var yarimIndeks bool
	err := i.okuyana(ctx, func() (err error) {
		if k = i.gocKaydi(ctx); k == nil {
			return okunmadi("göç kaydı okunamadı")
		}
		if k.KilitTutan > 0 { // girişi kapatılan oturum kilidini birazdan bırakır
			return okunmadi("göç sürüyor")
		}
		if yarimIndeks, err = i.Denetci.YarimIndeks(ctx, i.u); err != nil {
			i.ayrinti("indeksler: %v", err)
			return okunmadi("indeksler okunamadı")
		}
		return nil
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return &gocDustu{neden.Error() + "; göç kaydı okunamadı ya da göç hâlâ sürüyor"}
	}
	_, taninmayan := i.p.Gocler.Kalan(k.Surum, k.Uygulanan)
	var h *gocisi.Hata
	switch belirsiz := errors.As(neden, &h) && h.Belirsiz; {
	case k.Kirli:
		return &gocDustu{fmt.Sprintf("%s; göç %s yarıda kaldı (dirty)", neden, k.Surum)}
	case yarimIndeks:
		return &gocDustu{neden.Error() + "; tamamlanmamış indeks kaldı"}
	case taninmayan == nil && (belirsiz || k.Iz() == i.isOncesi):
		return &baslamadi{neden.Error()}
	}
	return &gocDustu{fmt.Sprintf("%s; göç kaydı %s", neden, k.Surum)}
}

// gocKaydi göç kaydının o anki halidir; göçsüz üründe ve okunamazsa nil.
func (i *is) gocKaydi(ctx context.Context) *veritabani.GocKaydi {
	k, err := i.Denetci.GocKaydi(ctx, i.u)
	if err != nil {
		i.ayrinti("göç kaydı: %v", err)
	}
	return k
}

func okunmadi(neden string) error { return &gecici{neden: neden} }

func (i *is) uygulama(ctx context.Context) (dokploy.Uygulama, error) {
	a, err := i.Dokploy.UygulamaBul(ctx, i.u.Uygulama)
	if err != nil {
		i.ayrinti("Dokploy uygulaması: %v", err)
		return a, okunmadi("Dokploy uygulaması okunamadı")
	}
	return a, nil
}

// kapilar yazmadan hemen önce, kilit altında, dünyanın plandaki dünya olduğunu doğrular. Dönen uygulama tazedir. suren:
// yazım daha önce başlamış; GHCR ve GitHub o zaman doğrulanmıştı, şimdi okunamamaları sağlam bir yayını durdurmaz.
func (i *is) kapilar(ctx context.Context, yon string, suren bool) (dokploy.Uygulama, error) {
	ileri := yon == gunluk.YonIleri
	prod, err := i.Denetci.GHCR.Ozet(ctx, i.u.Imaj, "production")
	switch {
	case err != nil && !suren:
		i.ayrinti("GHCR: %v", err)
		return dokploy.Uygulama{}, okunmadi("GHCR :production okunamadı")
	case err != nil:
		i.ayrinti("GHCR: %v", err)
		i.okunamadi("GHCR :production")
	case ileri && prod != i.p.HedefOzet:
		return dokploy.Uygulama{}, dur("GHCR :production planın test edilmiş özeti değil (%s)", rapor.KisaOzet(prod))
	case prod != i.p.HedefOzet && prod != i.p.OncekiOzet:
		return dokploy.Uygulama{}, dur("GHCR :production planın iki özetinden biri değil (%s); araya yayın girmiş", rapor.KisaOzet(prod))
	}
	a, err := i.uygulama(ctx)
	if err != nil {
		return a, err
	}
	switch {
	case a.Kaynak != "docker":
		return a, dur("Dokploy kaynak türü docker değil")
	case a.KimlikVar:
		return a, dur("Dokploy kayıt defteri kimliği dolu; GHCR anonim çekilmeli")
	case !i.alanBizim(a):
		return a, &araya{}
	}
	s, err := i.Denetci.Docker.Servis(ctx, i.u.Uygulama)
	if err != nil {
		i.ayrinti("Swarm servisi: %v", err)
		return a, okunmadi("Swarm servisi okunamadı")
	}
	if !strings.HasPrefix(s.Imaj, i.u.Imaj+":production") && !strings.HasPrefix(s.Imaj, i.u.Imaj+"@sha256:") {
		return a, dur("Swarm servisinin imajı bu ürünün değil")
	}
	g, err := i.Denetci.Docker.KosanGorevler(ctx, i.u.Uygulama, i.u.Imaj)
	if err != nil {
		i.ayrinti("koşan görevler: %v", err)
		return a, okunmadi("koşan görevler okunamadı")
	}
	taninan := 0
	for _, x := range g {
		switch x.Ozet {
		case i.p.HedefOzet, i.p.OncekiOzet:
			taninan++
		case "": // kabı yeni açılan ya da düşen görev
		default:
			return a, dur("koşan görevlerde planda olmayan bir imaj var (%s)", rapor.KisaOzet(x.Ozet))
		}
	}
	if taninan == 0 && !suren && !i.p.Duzeltme {
		return a, dur("koşan görev yok; servis durdurulmuş olabilir")
	}
	return a, nil
}

// izKapisi ürünün production dalının başında bu yayının izini arar. GitHub'ın kimliksiz okuma sınırı dar olduğu için öbür
// kapılardan sonra çağrılır.
func (i *is) izKapisi(ctx context.Context, suren bool) error {
	konu, err := i.Denetci.Iz.ProductionKonusu(ctx, i.u.Ad)
	switch {
	case err != nil:
		i.ayrinti("production dalı: %v", err)
		if !suren {
			return okunmadi("production dalının başı okunamadı")
		}
		i.okunamadi("production dalının başı")
	case !strings.Contains(konu, fmt.Sprintf("(toplu %d)", i.kosu)):
		return dur("production dalının başı bu toplu yayının izini taşımıyor; araya yayın girmiş olabilir")
	}
	return nil
}

func (i *is) okunamadi(kaynak string) {
	if !i.okunmayan[kaynak] {
		i.okunmayan[kaynak] = true
		i.yaz(rapor.Bilgi, kaynak+" okunamadı; ilk yazımdan önce doğrulanmıştı")
	}
}

// imajAlani alanı yazar ve geri okur. Yanıtı gelmeyen istek de geri okumayla sonuçlanır.
func (i *is) imajAlani(ctx context.Context, ozet string) error {
	a, err := i.tazeAlan(ctx)
	if err != nil {
		return err
	}
	alan := i.u.Imaj + "@" + ozet
	if a.Imaj == alan {
		i.yaz(rapor.Gecti, "Dokploy imaj alanı zaten "+rapor.KisaOzet(ozet))
		return nil
	}
	if yazma := i.Dokploy.ImajYaz(ctx, a.ID, alan); yazma != nil {
		i.ayrinti("imaj alanı yazımı: %v", yazma)
	}
	var son dokploy.Uygulama
	err = i.okuyana(ctx, func() (err error) { son, err = i.uygulama(ctx); return err })
	if err != nil {
		return err
	}
	if son.Imaj != alan {
		return dur("Dokploy imaj alanını kaydetmedi")
	}
	if son.KimlikVar {
		return dur("imaj alanı yazıldı ama kayıt defteri kimliği dolu görünüyor")
	}
	i.yaz(rapor.Gecti, "Dokploy imaj alanı "+rapor.KisaOzet(ozet)+" oldu")
	return nil
}

// swarm servis tanımını ve koşan görevleri birlikte okur.
func (i *is) swarm(ctx context.Context) (docker.Servis, []docker.Gorev, error) {
	g, err := i.Denetci.Docker.KosanGorevler(ctx, i.u.Uygulama, i.u.Imaj)
	if err != nil {
		i.ayrinti("koşan görevler: %v", err)
		return docker.Servis{}, nil, okunmadi("koşan görevler okunamadı")
	}
	s, err := i.Denetci.Docker.Servis(ctx, i.u.Uygulama)
	if err != nil {
		i.ayrinti("Swarm servisi: %v", err)
		return docker.Servis{}, nil, okunmadi("Swarm servisi okunamadı")
	}
	return s, g, nil
}

// sabit servis tanımının etikete değil bu özete baktığını söyler. Tanım ":production" ise yeniden başlayan bir görev
// etiketin o an gösterdiği imajla gelir; düşen bir yayından sonra o etiket hâlâ düşen imajdadır.
func sabit(s docker.Servis, ozet string) bool { return strings.HasSuffix(s.Imaj, "@"+ozet) }

// yerinde yeni bir dağıtımın gerekmediğini söyler: bütün görevler özette ve servis tanımı da o özete sabit. Geri dönüşte
// görevler sağlıklı da olmalı; tanım sabitse Swarm'ın kendi geri dönüşü de yeterlidir.
func (i *is) yerinde(ctx context.Context, yon, ozet string) (bool, error) {
	s, g, err := i.swarm(ctx)
	if err != nil || !docker.HepsiOzette(g, ozet) || !sabit(s, ozet) {
		return false, err
	}
	if yon == gunluk.YonIleri {
		return slices.Contains([]string{"", "completed", "updating"}, s.Guncelleme), nil
	}
	return saglikli(g) && slices.Contains([]string{"", "completed", "rollback_completed"}, s.Guncelleme), nil
}

// dokunulmadi başlamamış bir dağıtımdan sonra servisin yayından önceki halinde olduğunu söyler. Tanımın özete sabit
// olması aranmaz: yayından önce de değildi. Düzeltme yayınında görevler zaten sağlıksızdı; yalnız yeni özetin
// başlamadığına bakılır.
func (i *is) dokunulmadi(ctx context.Context) (bool, error) {
	s, g, err := i.swarm(ctx)
	return err == nil && i.oncekiHalde(s, g), err
}

func (i *is) oncekiHalde(s docker.Servis, g []docker.Gorev) bool {
	ayni := i.p.OncekiOzet == i.p.HedefOzet
	if !ayni && sabit(s, i.p.HedefOzet) || !slices.Contains([]string{"", "completed", "rollback_completed"}, s.Guncelleme) {
		return false
	}
	if i.p.Duzeltme {
		return ayni || !slices.ContainsFunc(g, func(x docker.Gorev) bool { return x.Ozet == i.p.HedefOzet })
	}
	return docker.HepsiOzette(g, i.p.OncekiOzet) && saglikli(g)
}

func saglikli(g []docker.Gorev) bool {
	return !slices.ContainsFunc(g, func(x docker.Gorev) bool { return x.Saglik != "healthy" && x.Saglik != "yok" })
}

// dagit Dokploy'dan dağıtım ister ve bitmesini bekler. Koşan görevler zaten özetteyse istemez; ileri yönde bunun için
// son dağıtımın da bitmiş olması gerekir (yarım ya da düşmüş olabilir).
func (i *is) dagit(ctx context.Context, id string, y gunluk.Yarim, ozet string) error {
	son, var_, err := i.dagitimBitsin(ctx, id)
	if err != nil {
		return err
	}
	if y.Yon == gunluk.YonGeri || var_ && son.Durum == "done" {
		// Okunamıyorsa dağıtım istenir: gereksiz bir dağıtım zararsızdır.
		if tamam, err := i.yerinde(ctx, y.Yon, ozet); err == nil && tamam {
			i.yaz(rapor.Gecti, "koşan görevler zaten "+rapor.KisaOzet(ozet)+"; dağıtım istenmedi")
			return nil
		}
	}
	if _, err := i.tazeAlan(ctx); err != nil {
		return err
	}
	y.DagitimIstendi, y.OncekiDagitim = true, son.Olusturma
	if err := i.isaret.YarimYaz(y); err != nil {
		i.ayrinti("yarım yayın işareti: %v", err)
		return dur("yarım yayın işareti diske yazılamadı")
	}
	baslik := fmt.Sprintf("%s %s (toplu %d)", i.u.Ad, rapor.KisaOzet(ozet), i.kosu)
	if y.Yon == gunluk.YonGeri {
		baslik += " geri alma"
	}
	if err := i.Dokploy.DagitimIste(ctx, id, baslik); err != nil {
		i.ayrinti("dağıtım isteği: %v", err)
		var h *dokploy.HTTPHatasi
		if errors.As(err, &h) && h.Kod < 500 {
			return dur("Dokploy dağıtım isteğini reddetti (HTTP %d)", h.Kod)
		}
		// Yanıt gelmedi ya da sunucu hatası: istek işlenmiş olabilir. Yinelenmez, kayıt ve kuyruk aranır.
	}
	basladi, err := i.istenen(ctx, id, y.OncekiDagitim, y.Yon)
	if err != nil {
		return err
	}
	if !basladi {
		if y.Yon == gunluk.YonGeri {
			return dur("istenen dağıtım Dokploy'da başlamadı")
		}
		return &baslamadi{"istenen dağıtım Dokploy'da başlamadı"}
	}
	i.yaz(rapor.Gecti, "Dokploy dağıtımı bitti")
	return nil
}

// dagitimBitsin son Dokploy dağıtımı sürüyorsa bitmesini bekler ve son kaydı verir.
func (i *is) dagitimBitsin(ctx context.Context, id string) (dokploy.Dagitim, bool, error) {
	var son dokploy.Dagitim
	var var_ bool
	err := i.bekle(ctx, i.Sureler.Dagitim, "süren Dokploy dağıtımı süresinde bitmedi", func() (bool, error) {
		var err error
		if son, var_, err = i.Dokploy.SonDagitim(ctx, id); err != nil {
			i.ayrinti("Dokploy dağıtımları: %v", err)
			return false, nil
		}
		if var_ && son.Durum == "running" {
			return false, nil
		}
		// Sırası yeni gelmiş bir işin kaydı daha açılmamış olabilir.
		s, err := i.Dokploy.SiraOku(ctx, id)
		if err != nil {
			i.ayrinti("Dokploy kuyruğu: %v", err)
		}
		return err != nil || !s.Calisan, nil
	})
	return son, var_, err
}

// istenen daha önce istenmiş dağıtımın (sinir'dan yeni ilk kayıt) bitmesini bekler. Kayıt ancak kuyruktaki sırası
// gelince açılır; o zamana dek kuyruğa bakılır:
//   - sırada: geçen süre ne dağıtımın ne yönün süresinden sayılır. Sira süresinde sıra gelmezse istek kuyruktan silinir
//     (geri dönüşte silinmez: sırası gelince eski özeti dağıtsın).
//   - işleniyor ya da kuyruk okunamıyor: Dagitim süresi işler.
//   - ne kuyrukta ne kayıtlarda: istek kaybolmuştur, false döner.
//
// Dağıtım düşerse ya da süresinde bitmezse durur.
func (i *is) istenen(ctx context.Context, id, sinir, yon string) (bool, error) {
	son := i.simdi().Add(i.Sureler.Dagitim)
	siraSonu := i.simdi().Add(i.Sureler.Sira)
	kayip, silindi, basladi := 0, false, false
	for {
		once := i.simdi()
		d, var_, err := i.Dokploy.SonDagitim(ctx, id)
		if err != nil {
			i.ayrinti("Dokploy dağıtımları: %v", err)
		}
		sirada := false
		// Olusturma ISO 8601 metnidir; metin sırası zaman sırasıdır.
		if err == nil && var_ && d.Olusturma > sinir {
			basladi = true
			switch d.Durum {
			case "done":
				return true, nil
			case "error", "cancelled":
				return false, dur("Dokploy dağıtımı düştü")
			}
		} else if err == nil && !basladi {
			s, serr := i.Dokploy.SiraOku(ctx, id)
			if serr != nil {
				i.ayrinti("Dokploy kuyruğu: %v", serr)
			}
			sirada = serr == nil && s.Bekleyen && !s.Calisan
			if kayip++; serr != nil || s.Bekleyen || s.Calisan {
				kayip = 0
			}
			switch {
			case silindi && sirada:
				return false, dur("istenen dağıtım Dokploy kuyruğundan silinemedi")
			case silindi && !s.Calisan, kayip >= kayipOkuma:
				return false, nil
			case sirada && !i.simdi().Before(siraSonu):
				if yon == gunluk.YonGeri {
					return false, dur("Dokploy kuyruğu %d dakikada boşalmadı; bekleyen istek eski imajı dağıtacak", int(i.Sureler.Sira.Minutes()))
				}
				if _, err := i.tazeAlan(ctx); err != nil {
					return false, err
				}
				if silindi = i.sil(ctx, id); silindi {
					i.yaz(rapor.Bilgi, fmt.Sprintf("Dokploy kuyruğu %d dakikada boşalmadı; istek kuyruktan silindi", int(i.Sureler.Sira.Minutes())))
				}
			}
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if !i.simdi().Before(son) {
			if yon == gunluk.YonGeri && !basladi {
				return false, dur("geri dönüş dağıtımı süresinde başlamadı; bekleyen istek varsa eski imajı dağıtacak")
			}
			if _, err := i.tazeAlan(ctx); err != nil {
				return false, err
			}
			// Hiç başlamadıysa (kuyruk da okunamıyor) istek önce silinir; bekleyen bir istek yayından sonra çalışmasın.
			if basladi || silindi || !i.sil(ctx, id) {
				return false, dur("Dokploy dağıtımı süresinde bitmedi")
			}
			silindi = true
		}
		if err := i.uyu(ctx); err != nil {
			return false, err
		}
		if sirada && once.Before(siraSonu) {
			gecen := i.simdi().Sub(once)
			son, i.bitis = son.Add(gecen), i.bitis.Add(gecen)
		}
	}
}

// bekleyeniSil kuyrukta bekleyen bir istek görünüyorsa siler: kilit bırakıldıktan sonra kendi başına çalışmasın.
func (i *is) bekleyeniSil(ctx context.Context, id string) {
	if s, err := i.Dokploy.SiraOku(ctx, id); err != nil {
		i.ayrinti("Dokploy kuyruğu: %v", err)
	} else if s.Bekleyen {
		i.sil(ctx, id)
	}
}

// sil bekleyen isteği kuyruktan siler. Silinirken başlamış olabilir: çağıran kayda ve kuyruğa yeniden bakar.
func (i *is) sil(ctx context.Context, id string) bool {
	if err := i.Dokploy.SiradanCikar(ctx, id); err != nil {
		i.ayrinti("Dokploy kuyruğundan silme: %v", err)
		return false
	}
	return true
}

// yerlesme Swarm güncellemesinin bitmesini, bütün görevlerin özete geçmesini ve sağlıklı olmasını bekler.
func (i *is) yerlesme(ctx context.Context, yon, ozet string) error {
	var yarim *veritabani.GocKaydi
	var iz acilisGocu
	return i.bekle(ctx, i.Sureler.Yerlesme, "görevler süresinde "+rapor.KisaOzet(ozet)+" özetine geçip sağlıklı olmadı", func() (bool, error) {
		// Göçü yarıda kalan imaj hiç açılmaz; sürenin dolması beklenmez. İşaret koşan göçte de vardır: araç kilidi boşken
		// art arda iki okumada aynı kalmalı.
		k := i.gocKaydi(ctx)
		if k != nil && k.Kirli && k.KilitTutan == 0 {
			if yarim != nil && yarim.AyniKayit(*k) {
				return false, dur("göç %s yarıda kaldı (dirty)", k.Surum)
			}
			yarim = k
		} else {
			yarim = nil
		}
		if yon == gunluk.YonIleri && !i.ayri() && i.u.Veritabani.Kayit.SatirBasina() && k != nil {
			if err := i.acilisDustu(ctx, &iz, *k); err != nil {
				return false, err
			}
		}
		s, err := i.Denetci.Docker.Servis(ctx, i.u.Uygulama)
		if err != nil {
			i.ayrinti("Swarm servisi: %v", err)
			return false, nil
		}
		switch {
		case s.Guncelleme == "updating":
			return false, nil
		case yon == gunluk.YonGeri && s.Guncelleme == "rollback_completed":
		case strings.HasPrefix(s.Guncelleme, "rollback_"):
			return false, dur("Swarm yeni görevi tutamadı ve kendisi geri döndü")
		case s.Guncelleme == "paused":
			return false, dur("Swarm güncellemesi durdu")
		}
		g, err := i.Denetci.Docker.KosanGorevler(ctx, i.u.Uygulama, i.u.Imaj)
		if err != nil {
			i.ayrinti("koşan görevler: %v", err)
			return false, nil
		}
		return saglikli(g) && docker.HepsiOzette(g, ozet), nil
	})
}

// durgunOkuma: açılıştaki göçün düştüğüne bu kadar art arda okumada hiçbir şey ilerlemeyince karar verilir. Docker düşen görevi
// birkaç saniyede yeniden açar ve geçici bir hata ikinci denemede geçebilir; o denemenin kilidi bir okumada görülürse sayım
// baştan başlar. Kilidi iki okuma arasında alıp bırakan deneme görülmez: karar o zaman erken verilir ama yalnız durdurur.
const durgunOkuma = 3

// acilisGocu yeni imajın açılırken uyguladığı göçlerin okumalar arasındaki izidir.
type acilisGocu struct {
	once    *veritabani.GocKaydi
	basladi bool
	durgun  int
}

// acilisDustu düşen göçü kaydına yazmayan araçta açılıştaki göçün düştüğünü, sürenin dolmasını beklemeden anlar: göçler
// başlamış, araç kilidi boş, hâlâ uygulanmamış göç var ve kayıt ilerlemiyor. Araç kilidi ilk göçten önce alıp son göçten sonra
// bıraktığından, göçler başladıktan sonra boş kilit ve eksik göç birlikte ancak düşmüş bir koşuda görülür. Başladığını tutulan
// kilit, ilerleyen kayıt ya da yarım kalan indeks gösterir; üçü de görülmediyse imaj daha açılmamış olabilir, karar
// Swarm'a ve süreye kalır.
func (i *is) acilisDustu(ctx context.Context, z *acilisGocu, k veritabani.GocKaydi) error {
	kalan, err := i.p.Gocler.Kalan(k.Surum, k.Uygulanan)
	once := z.once
	z.once = &k
	if err != nil || len(kalan) == 0 || k.KilitTutan > 0 { // plana uymayan kaydı son doğrulama söyler
		z.basladi, z.durgun = z.basladi || k.KilitTutan > 0, 0
		return nil
	}
	yarimIndeks, err := i.Denetci.YarimIndeks(ctx, i.u)
	if err != nil {
		i.ayrinti("indeksler: %v", err)
		return nil
	}
	if once != nil && !once.AyniKayit(k) {
		z.basladi, z.durgun = true, 0
	}
	if z.basladi = z.basladi || yarimIndeks; !z.basladi {
		return nil
	}
	if z.durgun++; z.durgun < durgunOkuma {
		return nil
	}
	neden := fmt.Sprintf("göç %s uygulanamadı: araç kilidi boş ve kayıt ilerlemiyor", kalan[0].Surum)
	if yarimIndeks {
		neden += ", tamamlanmamış indeks kaldı"
	}
	return dur("%s", neden)
}

// dogrula son denetimleri koşar; geçici sonuç Dogrulama süresince yinelenir. Görevler yerinde ve sağlıklıyken yalnız siteye
// dışarıdan bağlanılamıyorsa yönün süresi dolana dek yinelenir: kesinti yayının değil yolun sorunudur.
func (i *is) dogrula(ctx context.Context, yon string) error {
	son := i.simdi().Add(i.Sureler.Dogrulama)
	for {
		var s sunucu.Sonuc
		if yon == gunluk.YonGeri {
			s = i.Denetci.GeriDonusDogrulama(ctx, i.u, i.p)
		} else {
			s = i.Denetci.Dogrulama(ctx, i.u, i.p, i.kosu, false)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if s.DisariYok {
			// Kesinti sürerken araya giren tek bir okuma hatası da süreyi doldurmuş sayılmasın.
			son = i.simdi().Add(i.Sureler.Dogrulama)
		}
		if !s.Gecici || !i.simdi().Before(son) {
			i.satir(s.Satirlar...)
			if !s.Gecti {
				return dur("doğrulama tutmadı")
			}
			return nil
		}
		if err := i.uyu(ctx); err != nil {
			i.satir(s.Satirlar...)
			if errors.Is(err, errSure) && s.DisariYok {
				return &ulasilmaz{}
			}
			return err
		}
	}
}

// bekle kosul doğru olana dek Aralik ile yoklar. enCok dolarsa asim nedeniyle, yönün süresi dolarsa errSure
// ile durur.
func (i *is) bekle(ctx context.Context, enCok time.Duration, asim string, kosul func() (bool, error)) error {
	son := i.simdi().Add(enCok)
	for {
		tamam, err := kosul()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || tamam {
			return err
		}
		if !i.simdi().Before(son) {
			return dur("%s", asim)
		}
		if err := i.uyu(ctx); err != nil {
			return err
		}
	}
}

func (i *is) uyu(ctx context.Context) error {
	if !i.simdi().Before(i.bitis) {
		return errSure
	}
	if i.Uyu != nil {
		return i.Uyu(ctx, i.Sureler.Aralik)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(i.Sureler.Aralik):
		return nil
	}
}

func (y *Uygulayici) simdi() time.Time {
	if y.Saat != nil {
		return y.Saat()
	}
	return time.Now()
}

func (i *is) yaz(s rapor.Sonuc, ileti string) { i.satir(rapor.Yeni("uygula", i.u.Ad, s, ileti)) }

func (i *is) satir(s ...rapor.Satir) {
	if i.Yaz != nil {
		i.Yaz(s...)
	}
}

func (i *is) ayrinti(format string, a ...any) {
	if i.Ayrinti != nil {
		i.Ayrinti(format, a...)
	}
}
