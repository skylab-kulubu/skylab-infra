// Package uygula, yayın ajanının production'a yazan tek yeridir: bir ürünü onaylı plandaki özete getirir, doğrular;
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
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/sunucu"
)

// Dokploy okunan ve yazılan uçlardır (testte sahte).
type Dokploy interface {
	sunucu.Dokploy
	SiraOku(ctx context.Context, id string) (dokploy.Sira, error)
	ImajYaz(ctx context.Context, id, imaj string) error
	DagitimIste(ctx context.Context, id, baslik string) error
	SiradanCikar(ctx context.Context, id string) error
}

// Isaret yarım yayın işaretinin durduğu günlük kaydıdır (gunluk.Kayit).
type Isaret interface {
	YarimOku() (gunluk.Yarim, bool, error)
	YarimYaz(gunluk.Yarim) error
	YarimSil() error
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
	// ajanın o işe başladığı andan sayılır; ajanın kapalı kaldığı zaman sayılmaz.
	Yon time.Duration
}

// UrunSureleri ürünün süreleridir; ortak kilit bir üründe en çok iki Yon süresi tutulur (kuyruk beklemesi hariç). Göçsüz
// üründe dağıtım 4, yerleşme 4, doğrulama 2 dakika: yön başına 10, toplam 20 dakika. Göçlü bir ürün canlı kipe alınırken
// kendi değerini burada alır.
func UrunSureleri(politika.Urun) Sureler {
	return Sureler{Aralik: 10 * time.Second, Dagitim: 4 * time.Minute, Yerlesme: 4 * time.Minute, Dogrulama: 2 * time.Minute,
		Sira: 5 * time.Minute, Yon: 10 * time.Minute}
}

// kayipOkuma: kuyrukta da dağıtım kayıtlarında da olmayan bir istek art arda bu kadar okumadan sonra kaybolmuş sayılır.
const kayipOkuma = 6

// Uygulayici ürünleri uygular.
type Uygulayici struct {
	Dokploy Dokploy
	Denetci *sunucu.Denetci
	Sureler Sureler
	// Yaz rapor satırlarını, Ayrinti yalnız sunucuda kalan ham hata metinlerini alır.
	Yaz     func(...rapor.Satir)
	Ayrinti func(format string, a ...any)
	// Uyu ve Saat testte değişir.
	Uyu  func(ctx context.Context, d time.Duration) error
	Saat func() time.Time
}

// gecici: o an yazılamıyor ya da okunamıyor. durdu: bir kapı ya da denetim tutmadı. baslamadi: Dokploy istenen dağıtımı
// başlatmadı ve artık başlatmayacak.
type (
	gecici    struct{ neden string }
	durdu     struct{ neden string }
	baslamadi struct{ neden string }
)

func (g *gecici) Error() string    { return g.neden }
func (d *durdu) Error() string     { return d.neden }
func (b *baslamadi) Error() string { return b.neden }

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
	bitis  time.Time // içinde olunan yönün süresinin sonu
	// okunmayan: ilk yazımdan sonra okunamadığı bir kez yazılmış dış kaynaklar.
	okunmayan map[string]bool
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
		return i.son(Yarim, "yarım yayın işareti okunamadı ya da başka bir ürünün")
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
	switch {
	case okuma != nil:
		return i.son(Yarim, "yarım yayın işareti okunamadı")
	case !basladi && errors.As(err, &g):
		return i.son(Bekle, g.neden)
	case !basladi:
		return i.son(Yazilmadi, err.Error())
	case errors.As(err, &b):
		return i.iptal(ctx, yarim, b.neden)
	}
	i.yaz(rapor.Kaldi, "yeni özet yayına alınamadı: "+err.Error())
	otomatik, satir := sunucu.GeriAlma(i.u, i.p)
	i.satir(satir)
	if !otomatik {
		return i.son(Yarim, "geri dönüş elle: "+err.Error())
	}
	neden := err.Error()
	if err := i.don(yarim, gunluk.YonGeri); err != nil {
		return i.son(Yarim, "geri dönüş başlamadı: "+err.Error())
	}
	if s, err := i.geri(ctx); err != nil || s.Tur != GeriAlindi {
		return s, err
	}
	return Sonuc{GeriAlindi, "geri alındı; neden: " + neden}, nil
}

// don yönü diske yazar: ajan burada ölürse yeniden başlayınca yayını yeniden denemez, dönüşü sürdürür.
func (i *is) don(y gunluk.Yarim, yon string) error {
	if err := i.isaret.YarimYaz(gunluk.Yarim{Urun: i.u.Ad, Yon: yon, Ozet: i.p.OncekiOzet, Baslama: y.Baslama}); err != nil {
		i.ayrinti("yarım yayın işareti: %v", err)
		return dur("yarım yayın işareti diske yazılamadı")
	}
	return nil
}

func (i *is) geri(ctx context.Context) (Sonuc, error) {
	err := i.getir(ctx, gunluk.YonGeri)
	switch {
	case err == nil:
		return i.bitti(GeriAlindi, "geri alındı")
	case ctx.Err() != nil:
		return Sonuc{}, ctx.Err()
	}
	return i.son(Yarim, "geri dönüş tamamlanamadı: "+err.Error())
}

// iptal başlamamış bir dağıtımdan sonra imaj alanını eski özete döndürür. Görevlere dokunulmamış olmalı; dokunulmuşsa
// (ör. iptal sırasında başlamış) ürün geri dönüşle toplanır.
func (i *is) iptal(ctx context.Context, y gunluk.Yarim, neden string) (Sonuc, error) {
	if err := i.don(y, gunluk.YonIptal); err != nil {
		return i.son(Yarim, "başlamayan dağıtım iptal edilemedi: "+err.Error())
	}
	i.bitis = i.simdi().Add(i.Sureler.Dogrulama)
	err := i.okuyana(ctx, func() error {
		a, err := i.uygulama(ctx)
		if err != nil {
			return err
		}
		i.bekleyeniSil(ctx, a.ID)
		if err := i.imajAlani(ctx, a, i.p.OncekiOzet); err != nil {
			return err
		}
		if yerinde, err := i.yerinde(ctx, gunluk.YonGeri, i.p.OncekiOzet); err != nil || !yerinde {
			return errors.Join(err, dur("koşan görevler yayın öncesi özette değil"))
		}
		return nil
	})
	if ctx.Err() != nil {
		return Sonuc{}, ctx.Err()
	}
	if err != nil {
		i.yaz(rapor.Kaldi, "başlamayan dağıtım iptal edilemedi: "+err.Error())
		if err := i.don(y, gunluk.YonGeri); err != nil {
			return i.son(Yarim, "geri dönüş başlamadı: "+err.Error())
		}
		return i.geri(ctx)
	}
	return i.bitti(Baslamadi, neden+"; istek geri alındı, koşan görevler değişmedi")
}

func (i *is) bitti(t Tur, neden string) (Sonuc, error) {
	if err := i.isaret.YarimSil(); err != nil {
		// Ürün doğrulandı ama işaret silinemedi (disk): sonuç değişmez, yalnız sonraki yayın bekletilir.
		i.ayrinti("yarım yayın işareti silinemedi: %v", err)
	}
	return i.son(t, neden)
}

func (i *is) son(t Tur, neden string) (Sonuc, error) {
	r := map[Tur]rapor.Sonuc{Yazilmadi: rapor.Kaldi, Bekle: rapor.Bekle, Baslamadi: rapor.Bekle, Yayinda: rapor.Gecti, GeriAlindi: rapor.Bilgi, Yarim: rapor.Kaldi}[t]
	i.yaz(r, neden)
	return Sonuc{t, neden}, nil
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
	} else {
		if err := i.okuyana(ctx, func() error { a, err = i.uygulama(ctx); return err }); err != nil {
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
		if err := i.okuyana(ctx, func() error { a, err = i.kapilar(ctx, yon, true); return err }); err != nil {
			return err
		}
	}
	if err := i.imajAlani(ctx, a, ozet); err != nil {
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
	a, err := i.kapilar(ctx, gunluk.YonIleri, false)
	if err != nil {
		return a, err
	}
	// Kuyruk ortak ve tek işçili: doluyken istenen dağıtım öbürlerini beklerdi.
	son, var_, err := i.Dokploy.SonDagitim(ctx, a.ID)
	if err != nil {
		i.ayrinti("Dokploy dağıtımları: %v", err)
		return a, &gecici{"Dokploy dağıtımları okunamadı"}
	}
	sira, err := i.Dokploy.SiraOku(ctx, a.ID)
	if err != nil {
		// Kuyruk yalnız bekleme kararını iyileştirir; okunamıyorsa yayın durmaz.
		i.ayrinti("Dokploy kuyruğu: %v", err)
	}
	if var_ && son.Durum == "running" || sira.Toplam > 0 {
		return a, &gecici{"Dokploy'da başka bir dağıtım sürüyor"}
	}
	s := i.Denetci.YazimOncesi(ctx, i.u)
	if s.Gecici {
		return a, &gecici{"site dışarıdan okunamadı"}
	}
	i.satir(s.Satirlar...)
	if !s.Gecti {
		return a, dur("site yayından önce sağlıklı değil")
	}
	return a, nil
}

func (i *is) uygulama(ctx context.Context) (dokploy.Uygulama, error) {
	a, err := i.Dokploy.UygulamaBul(ctx, i.u.Uygulama)
	if err != nil {
		i.ayrinti("Dokploy uygulaması: %v", err)
		return a, &gecici{"Dokploy uygulaması okunamadı"}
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
		return dokploy.Uygulama{}, &gecici{"GHCR :production okunamadı"}
	case err != nil:
		i.ayrinti("GHCR: %v", err)
		i.okunamadi("GHCR :production")
	case ileri && prod != i.p.HedefOzet:
		return dokploy.Uygulama{}, dur("GHCR :production planın test edilmiş özeti değil (%s)", rapor.KisaOzet(prod))
	case prod != i.p.HedefOzet && prod != i.p.OncekiOzet:
		return dokploy.Uygulama{}, dur("GHCR :production planın iki özetinden biri değil (%s); araya yayın girmiş", rapor.KisaOzet(prod))
	}
	konu, err := i.Denetci.Iz.ProductionKonusu(ctx, i.u.Ad)
	switch {
	case err != nil && !suren:
		i.ayrinti("production dalı: %v", err)
		return dokploy.Uygulama{}, &gecici{"production dalının başı okunamadı"}
	case err != nil:
		i.ayrinti("production dalı: %v", err)
		i.okunamadi("production dalının başı")
	case !strings.Contains(konu, fmt.Sprintf("(toplu %d)", i.kosu)):
		return dokploy.Uygulama{}, dur("production dalının başı bu toplu yayının izini taşımıyor; araya yayın girmiş olabilir")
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
	case !slices.Contains([]string{i.u.Imaj + ":production", i.u.Imaj + "@" + i.p.OncekiOzet, i.u.Imaj + "@" + i.p.HedefOzet}, a.Imaj):
		return a, dur("Dokploy imaj alanı beklenen değil; başkası değiştirmiş")
	}
	s, err := i.Denetci.Docker.Servis(ctx, i.u.Uygulama)
	if err != nil {
		i.ayrinti("Swarm servisi: %v", err)
		return a, &gecici{"Swarm servisi okunamadı"}
	}
	if !strings.HasPrefix(s.Imaj, i.u.Imaj+":production") && !strings.HasPrefix(s.Imaj, i.u.Imaj+"@sha256:") {
		return a, dur("Swarm servisinin imajı bu ürünün değil")
	}
	g, err := i.Denetci.Docker.KosanGorevler(ctx, i.u.Uygulama, i.u.Imaj)
	if err != nil {
		i.ayrinti("koşan görevler: %v", err)
		return a, &gecici{"koşan görevler okunamadı"}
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
	if taninan == 0 && !suren {
		return a, dur("koşan görev yok; servis durdurulmuş olabilir")
	}
	return a, nil
}

func (i *is) okunamadi(kaynak string) {
	if !i.okunmayan[kaynak] {
		i.okunmayan[kaynak] = true
		i.yaz(rapor.Bilgi, kaynak+" okunamadı; ilk yazımdan önce doğrulanmıştı")
	}
}

// imajAlani alanı yazar ve geri okur. Yanıtı gelmeyen istek de geri okumayla sonuçlanır.
func (i *is) imajAlani(ctx context.Context, a dokploy.Uygulama, ozet string) error {
	alan := i.u.Imaj + "@" + ozet
	if a.Imaj == alan {
		i.yaz(rapor.Gecti, "Dokploy imaj alanı zaten "+rapor.KisaOzet(ozet))
		return nil
	}
	if yazma := i.Dokploy.ImajYaz(ctx, a.ID, alan); yazma != nil {
		i.ayrinti("imaj alanı yazımı: %v", yazma)
	}
	var son dokploy.Uygulama
	err := i.okuyana(ctx, func() (err error) { son, err = i.uygulama(ctx); return err })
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

// yerinde bütün görevlerin zaten özette olduğunu ve yeni bir dağıtımın gerekmediğini söyler. Geri dönüşte görevler
// sağlıklı da olmalı ve servis düşen imaja bakmamalı; Swarm'ın kendi geri dönüşü de yeterlidir.
func (i *is) yerinde(ctx context.Context, yon, ozet string) (bool, error) {
	g, err := i.Denetci.Docker.KosanGorevler(ctx, i.u.Uygulama, i.u.Imaj)
	if err != nil {
		i.ayrinti("koşan görevler: %v", err)
		return false, &gecici{"koşan görevler okunamadı"}
	}
	s, err := i.Denetci.Docker.Servis(ctx, i.u.Uygulama)
	if err != nil {
		i.ayrinti("Swarm servisi: %v", err)
		return false, &gecici{"Swarm servisi okunamadı"}
	}
	if !docker.HepsiOzette(g, ozet) {
		return false, nil
	}
	if yon == gunluk.YonIleri {
		return slices.Contains([]string{"", "completed", "updating"}, s.Guncelleme), nil
	}
	return saglikli(g) && slices.Contains([]string{"", "completed", "rollback_completed"}, s.Guncelleme) &&
		(ozet == i.p.HedefOzet || !strings.HasSuffix(s.Imaj, "@"+i.p.HedefOzet)), nil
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
					return false, dur("Dokploy kuyruğu %d dakikada boşalmadı", int(i.Sureler.Sira.Minutes()))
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
			// Hiç başlamadıysa (kuyruk da okunamıyor) istek önce silinir; bekleyen bir istek yayından sonra çalışmasın.
			if basladi || silindi || yon == gunluk.YonGeri || !i.sil(ctx, id) {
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
	return i.bekle(ctx, i.Sureler.Yerlesme, "görevler süresinde "+rapor.KisaOzet(ozet)+" özetine geçip sağlıklı olmadı", func() (bool, error) {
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

// dogrula son denetimleri koşar; geçici sonuç bitene dek yinelenir.
func (i *is) dogrula(ctx context.Context, yon string) error {
	var s sunucu.Sonuc
	err := i.bekle(ctx, i.Sureler.Dogrulama, "", func() (bool, error) {
		if yon == gunluk.YonGeri {
			s = i.Denetci.GeriDonusDogrulama(ctx, i.u, i.p)
		} else {
			s = i.Denetci.Dogrulama(ctx, i.u, i.p, i.kosu, false)
		}
		return !s.Gecici, nil
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	i.satir(s.Satirlar...)
	if err != nil && errors.Is(err, errSure) {
		return err
	}
	if !s.Gecti {
		return dur("doğrulama tutmadı")
	}
	return nil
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
