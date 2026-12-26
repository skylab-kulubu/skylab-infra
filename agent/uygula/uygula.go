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
// Yanıtı gelmeyen bir istek körlemesine yinelenmez: imaj alanı geri okunur, dağıtım kaydı aranır.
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
	ImajYaz(ctx context.Context, id, imaj string) error
	DagitimIste(ctx context.Context, id, baslik string) error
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
	// Bekle: bir kaynak o an okunamadı; sonra aynı yerden yeniden denenir.
	Bekle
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

// Sureler en uzun beklemelerdir (sihirbazlardaki değerler).
type Sureler struct {
	// Aralik iki okuma arasındaki bekleme.
	Aralik time.Duration
	// Dagitim bir Dokploy dağıtımının bitmesi için.
	Dagitim time.Duration
	// Gorunme istenen dağıtımın Dokploy'da kayıt olarak görünmesi için.
	Gorunme time.Duration
	// Yerlesme bütün görevlerin yeni özete geçip sağlıklı olması için.
	Yerlesme time.Duration
	// Dogrulama yerleşmeden sonra geçici bir denetim sonucunun geçmesi için.
	Dogrulama time.Duration
	// Toplam ortak kilidin bir üründe en uzun tutulması; aşılırsa ajan durur ve işaret kalır.
	Toplam time.Duration
}

// VarsayilanSureler: süren bir dağıtımı beklemek (10 dk), kendi dağıtımı (10 dk), yerleşme (8 dk) ve doğrulama (2 dk)
// yarım saat eder; ileri ve ardından geri dönüş birlikte toplam sürenin içindedir.
func VarsayilanSureler() Sureler {
	return Sureler{Aralik: 10 * time.Second, Dagitim: 10 * time.Minute, Gorunme: 2 * time.Minute, Yerlesme: 8 * time.Minute,
		Dogrulama: 2 * time.Minute, Toplam: 60 * time.Minute}
}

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

// gecici: bir kaynak o an okunamadı. durdu: bir kapı ya da denetim tutmadı.
type (
	gecici struct{ neden string }
	durdu  struct{ neden string }
)

func (g *gecici) Error() string { return g.neden }
func (d *durdu) Error() string  { return d.neden }

// errSure ortak kilidin en uzun tutma süresi doldu.
var errSure = errors.New("ortak kilidin en uzun tutma süresi doldu")

func dur(format string, a ...any) error { return &durdu{fmt.Sprintf(format, a...)} }

// is bir ürünün bir uygulamasıdır.
type is struct {
	*Uygulayici
	isaret Isaret
	u      politika.Urun
	p      plan.Urun
	kosu   int64
	bitis  time.Time
}

// Kos ürünü plandaki özete getirir. Ortak kilit tutulurken çağrılır. Bağlam iptal edilirse (ajan duruyor) hata döner;
// işaret olduğu gibi kalır ve ajan yeniden başlayınca aynı kayıtla yeniden çağırır.
func (y *Uygulayici) Kos(ctx context.Context, isaret Isaret, u politika.Urun, p plan.Urun, kosu int64) (Sonuc, error) {
	i := &is{Uygulayici: y, isaret: isaret, u: u, p: p, kosu: kosu, bitis: y.simdi().Add(y.Sureler.Toplam)}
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
	if !var_ || yarim.Yon == gunluk.YonIleri {
		err := i.getir(ctx, gunluk.YonIleri)
		if err == nil {
			return i.bitti(Yayinda, "yeni özet yayında ve doğrulandı")
		}
		if ctx.Err() != nil {
			return Sonuc{}, ctx.Err()
		}
		yarim, basladi, okuma := i.isaret.YarimOku()
		var g *gecici
		switch {
		case okuma != nil:
			return i.son(Yarim, "yarım yayın işareti okunamadı")
		case errors.As(err, &g):
			return i.son(Bekle, g.neden)
		case !basladi:
			return i.son(Yazilmadi, err.Error())
		case errors.Is(err, errSure):
			return i.son(Yarim, err.Error())
		}
		i.yaz(rapor.Kaldi, "yeni özet yayına alınamadı: "+err.Error())
		otomatik, satir := sunucu.GeriAlma(i.u, i.p)
		i.satir(satir)
		if !otomatik {
			return i.son(Yarim, "geri dönüş elle: "+err.Error())
		}
		neden := err.Error()
		// Dönüş kararı da diske yazılır: ajan burada ölürse yeniden başlayınca yayını yeniden denemez, dönüşü sürdürür.
		if err := i.isaret.YarimYaz(gunluk.Yarim{Urun: i.u.Ad, Yon: gunluk.YonGeri, Ozet: i.p.OncekiOzet, Baslama: yarim.Baslama}); err != nil {
			i.ayrinti("yarım yayın işareti: %v", err)
			return i.son(Yarim, "geri dönüş başlamadı: yarım yayın işareti diske yazılamadı")
		}
		if s, err := i.geri(ctx); err != nil || s.Tur != GeriAlindi {
			return s, err
		}
		return Sonuc{GeriAlindi, "geri alındı; neden: " + neden}, nil
	}
	return i.geri(ctx)
}

func (i *is) geri(ctx context.Context) (Sonuc, error) {
	err := i.getir(ctx, gunluk.YonGeri)
	var g *gecici
	switch {
	case err == nil:
		return i.bitti(GeriAlindi, "geri alındı")
	case ctx.Err() != nil:
		return Sonuc{}, ctx.Err()
	case errors.As(err, &g):
		return i.son(Bekle, g.neden)
	}
	return i.son(Yarim, "geri dönüş tamamlanamadı: "+err.Error())
}

func (i *is) bitti(t Tur, neden string) (Sonuc, error) {
	if err := i.isaret.YarimSil(); err != nil {
		// Ürün doğrulandı ama işaret silinemedi (disk): sonuç değişmez, yalnız sonraki yayın bekletilir.
		i.ayrinti("yarım yayın işareti silinemedi: %v", err)
	}
	return i.son(t, neden)
}

func (i *is) son(t Tur, neden string) (Sonuc, error) {
	r := map[Tur]rapor.Sonuc{Yazilmadi: rapor.Kaldi, Bekle: rapor.Bekle, Yayinda: rapor.Gecti, GeriAlindi: rapor.Bilgi, Yarim: rapor.Kaldi}[t]
	i.yaz(r, neden)
	return Sonuc{t, neden}, nil
}

// getir ürünü yönün özetine getirir ve doğrular: süren dağıtımı bekle, kapılar, işaret, imaj alanı, dağıtım, yerleşme,
// doğrulama. İşaret bu yönde zaten duruyorsa (ajan yeniden başladı) aynı sıra yalnız eksik kalanı yazar.
func (i *is) getir(ctx context.Context, yon string) error {
	ozet := i.p.HedefOzet
	if yon == gunluk.YonGeri {
		ozet = i.p.OncekiOzet
	}
	yarim, suren, err := i.isaret.YarimOku()
	if err != nil {
		return err
	}
	suren = suren && yarim.Yon == yon

	a, err := i.uygulama(ctx)
	if err != nil {
		return i.okumaHatasi(yarim, suren, err)
	}
	// Süren bir Dokploy dağıtımı varsa (başkasının ya da ajan ölmeden önce istediği) bitmesi beklenir.
	if _, _, err := i.dagitimBitsin(ctx, a.ID); err != nil {
		return err
	}
	dagitimBitti := false
	if suren && yarim.DagitimIstendi {
		gorundu, err := i.yeniDagitim(ctx, a.ID, yarim.OncekiDagitim)
		if err != nil {
			return err
		}
		// Görünmediyse istek Dokploy'a hiç ulaşmamıştır; aşağıda koşan özete bakılıp gerekirse yeniden istenir.
		if dagitimBitti = gorundu; gorundu {
			i.yaz(rapor.Bilgi, "önceden istenmiş Dokploy dağıtımı bitmiş; ikinci kez istenmedi")
		}
	}
	if a, err = i.kapilar(ctx, yon, suren); err != nil {
		return i.okumaHatasi(yarim, suren, err)
	}
	if !suren {
		// Yazım evresi buradan başlar. İşaret diske yazılamazsa hiçbir şey yazılmaz.
		yarim = gunluk.Yarim{Urun: i.u.Ad, Yon: yon, Ozet: ozet, Baslama: i.simdi().UTC()}
		if err := i.isaret.YarimYaz(yarim); err != nil {
			i.ayrinti("yarım yayın işareti: %v", err)
			return dur("yarım yayın işareti diske yazılamadı")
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
	if err := i.yerlesme(ctx, ozet); err != nil {
		return err
	}
	return i.dogrula(ctx, yon)
}

// okumaHatasi: kaynak okunamadı. Yazım başlamadıysa sonra yeniden denenir; başladıysa en çok Toplam süre kadar
// denenir, sonra düşüş sayılır (ürün yarım bekletilmez).
func (i *is) okumaHatasi(y gunluk.Yarim, suren bool, err error) error {
	var g *gecici
	if errors.As(err, &g) && suren && i.simdi().Sub(y.Baslama) > i.Sureler.Toplam {
		return dur("%s", g.neden)
	}
	return err
}

func (i *is) uygulama(ctx context.Context) (dokploy.Uygulama, error) {
	a, err := i.Dokploy.UygulamaBul(ctx, i.u.Uygulama)
	if err != nil {
		i.ayrinti("Dokploy uygulaması: %v", err)
		return a, &gecici{"Dokploy uygulaması okunamadı"}
	}
	return a, nil
}

// kapilar yazmadan hemen önce, kilit altında, dünyanın plandaki dünya olduğunu doğrular. Dönen uygulama tazedir.
func (i *is) kapilar(ctx context.Context, yon string, suren bool) (dokploy.Uygulama, error) {
	ileri := yon == gunluk.YonIleri
	prod, err := i.Denetci.GHCR.Ozet(ctx, i.u.Imaj, "production")
	switch {
	case err != nil && ileri:
		i.ayrinti("GHCR: %v", err)
		return dokploy.Uygulama{}, &gecici{"GHCR :production okunamadı"}
	case err != nil:
		// Geri dönüş dışarıdaki bir kesinti yüzünden bekletilmez; imaj alanı ve koşan özet aşağıda denetlenir.
		i.ayrinti("GHCR: %v", err)
	case ileri && prod != i.p.HedefOzet:
		return dokploy.Uygulama{}, dur("GHCR :production planın test edilmiş özeti değil (%s)", rapor.KisaOzet(prod))
	case prod != i.p.HedefOzet && prod != i.p.OncekiOzet:
		return dokploy.Uygulama{}, dur("GHCR :production planın iki özetinden biri değil (%s); araya yayın girmiş", rapor.KisaOzet(prod))
	}
	konu, err := i.Denetci.Iz.ProductionKonusu(ctx, i.u.Ad)
	switch {
	case err != nil && ileri:
		i.ayrinti("production dalı: %v", err)
		return dokploy.Uygulama{}, &gecici{"production dalının başı okunamadı"}
	case err != nil:
		i.ayrinti("production dalı: %v", err)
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
	if taninan == 0 && ileri && !suren {
		return a, dur("koşan görev yok; servis durdurulmuş olabilir")
	}
	return a, nil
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
	for deneme := 0; ; deneme++ {
		var err error
		if son, err = i.uygulama(ctx); err == nil {
			break
		}
		if deneme == 5 {
			return dur("Dokploy imaj alanı geri okunamadı")
		}
		if err := i.uyu(ctx); err != nil {
			return err
		}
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

// dagit koşan görevler özette değilse (ya da son dağıtım yarım, düşmüş, geri alınmışsa) Dokploy'dan dağıtım ister ve
// bitmesini bekler.
func (i *is) dagit(ctx context.Context, id string, y gunluk.Yarim, ozet string) error {
	son, var_, err := i.dagitimBitsin(ctx, id)
	if err != nil {
		return err
	}
	if var_ && son.Durum == "done" {
		g, gerr := i.Denetci.Docker.KosanGorevler(ctx, i.u.Uygulama, i.u.Imaj)
		s, serr := i.Denetci.Docker.Servis(ctx, i.u.Uygulama)
		if gerr == nil && serr == nil && docker.HepsiOzette(g, ozet) && slices.Contains([]string{"", "completed", "updating"}, s.Guncelleme) {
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
		if errors.As(err, &h) {
			return dur("Dokploy dağıtım isteğini reddetti (HTTP %d)", h.Kod)
		}
		// Yanıt gelmedi: istek işlenmiş olabilir. Yinelenmez, dağıtım kaydı aranır.
	}
	gorundu, err := i.yeniDagitim(ctx, id, y.OncekiDagitim)
	if err != nil {
		return err
	}
	if !gorundu {
		return dur("istenen dağıtım Dokploy'da görünmedi")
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
		return !var_ || son.Durum != "running", nil
	})
	return son, var_, err
}

// yeniDagitim sinir'dan yeni dağıtımın bitmesini bekler. Gorunme süresinde hiç görünmezse false döner; düşerse durur.
func (i *is) yeniDagitim(ctx context.Context, id, sinir string) (bool, error) {
	gorundu, gorunme := false, i.simdi().Add(i.Sureler.Gorunme)
	err := i.bekle(ctx, i.Sureler.Dagitim, "Dokploy dağıtımı süresinde bitmedi", func() (bool, error) {
		son, var_, err := i.Dokploy.SonDagitim(ctx, id)
		if err != nil {
			i.ayrinti("Dokploy dağıtımları: %v", err)
			return false, nil
		}
		// Olusturma ISO 8601 metnidir; metin sırası zaman sırasıdır.
		if !var_ || son.Olusturma <= sinir {
			return !i.simdi().Before(gorunme), nil
		}
		gorundu = true
		switch son.Durum {
		case "done":
			return true, nil
		case "error", "cancelled":
			return false, dur("Dokploy dağıtımı düştü")
		}
		return false, nil
	})
	return gorundu, err
}

// yerlesme Swarm güncellemesinin bitmesini, bütün görevlerin özete geçmesini ve sağlıklı olmasını bekler.
func (i *is) yerlesme(ctx context.Context, ozet string) error {
	return i.bekle(ctx, i.Sureler.Yerlesme, "görevler süresinde "+rapor.KisaOzet(ozet)+" özetine geçip sağlıklı olmadı", func() (bool, error) {
		s, err := i.Denetci.Docker.Servis(ctx, i.u.Uygulama)
		if err != nil {
			i.ayrinti("Swarm servisi: %v", err)
			return false, nil
		}
		switch {
		case s.Guncelleme == "updating":
			return false, nil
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
		saglikli := !slices.ContainsFunc(g, func(x docker.Gorev) bool { return x.Saglik != "healthy" && x.Saglik != "yok" })
		return saglikli && docker.HepsiOzette(g, ozet), nil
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

// bekle kosul doğru olana dek Aralik ile yoklar. enCok dolarsa asim nedeniyle, kilidin toplam süresi dolarsa errSure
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
