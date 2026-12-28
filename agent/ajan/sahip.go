package ajan

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/kilit"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

// SahipGirisi ürünün veritabanı sahibinin girişidir (veritabani.Istemci; testte sahte).
type SahipGirisi interface {
	SahipDurumu(ctx context.Context, urun string) (veritabani.SahipDurumu, error)
	SahipGirisiniKapat(ctx context.Context, urun string) error
	SahipGirisiyle(ctx context.Context, urun string, is func(ctx context.Context, g veritabani.SahipGirisi) error) error
}

const (
	// sahipAraligi giriş kapalıyken iki bakış arasıdır; açıksa ya da bakılamadıysa her turda bakılır.
	sahipAraligi = 10 * time.Minute
	// sahipIkinci: ajan açıldıktan sonraki ikinci bakış. Önceki süreç girişi açarken öldüyse gönderdiği deyim kabın içinde
	// biraz daha koşabilir ve giriş ilk bakıştan sonra açılır (veritabani.acmaSuresi bir dakikadır).
	sahipIkinci = 90 * time.Second
	// sahipSabri: açık giriş (ya da okunamayan durum) bu kadar sürerse bildirilir. Parolanın ömründen uzundur.
	sahipSabri = 25 * time.Minute
	// sahipKapaliSuresi: ajanın yazmadığı ürünün girişine bakmanın en uzun süresi; öteki ürünlerin işi onu beklemez.
	sahipKapaliSuresi = 15 * time.Second
	// sahipYineleme aynı ürün ve aynı neden için iki uyarı arasıdır.
	sahipYineleme = 6 * time.Hour
)

// sahipIzi bir ürünün sahip girişinden bellekte kalandır.
type sahipIzi struct {
	bakildi   bool                 // ilk bakış yapıldı
	rolVar    bool                 // sahip rolü bu süreçte en az bir kez görüldü
	ayrilmadi bool                 // rolleri ayrılmamış kapalı ürün için satır yazıldı
	bakilacak time.Time            // bundan önce bakılmaz
	bekleyen  time.Time            // açık girişin ya da okunamayan durumun ilk görüldüğü an
	uyarildi  map[string]time.Time // neden → son uyarı
	neden     string               // yazılmış son bekleme nedeni
	posta     []rapor.Satir        // gönderilmeyi bekleyen
	postaSonu time.Time            // bundan sonra vazgeçilir
}

func (a *Ajan) sahipIzi(urun string) *sahipIzi {
	if a.sahipIzleri == nil {
		a.sahipIzleri = map[string]*sahipIzi{}
	}
	if a.sahipIzleri[urun] == nil {
		a.sahipIzleri[urun] = &sahipIzi{}
	}
	return a.sahipIzleri[urun]
}

// yazabilir ajanın bu ürüne yazmasına izin verildiğini söyler.
func (c *Canli) yazabilir(urun string) bool { return c != nil && slices.Contains(c.Urunler, urun) }

// SahipDenetle göç işi koşmazken açık kalmış sahip girişlerini kapatır ve bildirir: ajan göç işinin ortasında ölmüşse giriş
// açık kalmıştır. Her turun başında çağrılır, yani ajan açılınca hemen koşar. Göçlerini açılırken uygulayan ürünlerde hiçbir
// şey yapmaz. Durum yalnız sistem kataloğundan okunur, göçü bekletmez; bu yüzden okumak için ortak kilit gerekmez.
func (a *Ajan) SahipDenetle(ctx context.Context) {
	urunler := politika.Urunler
	if a.urunler != nil {
		urunler = a.urunler
	}
	for _, u := range urunler() {
		if u.Veritabani.Duzen == politika.GocAyriIs && ctx.Err() == nil {
			a.sahipDenetle(ctx, u.Ad)
		}
	}
}

func (a *Ajan) sahipDenetle(ctx context.Context, urun string) {
	z := a.sahipIzi(urun)
	a.sahipPostala(ctx, urun, z)
	if a.simdi().Before(z.bakilacak) {
		return
	}
	kapali := !a.Canli.yazabilir(urun)
	bakis := ctx
	if kapali {
		var iptal context.CancelFunc
		bakis, iptal = context.WithTimeout(ctx, sahipKapaliSuresi)
		defer iptal()
	}
	d, err := a.Sahip.SahipDurumu(bakis, urun)
	z.rolVar = z.rolVar || err == nil && !d.RolYok
	switch {
	case ctx.Err() != nil:
		return
	case kapali && !z.rolVar:
		// Kataloğa kapalı giren ürün: rolleri ayrılana dek sahip rolü yoktur, veritabanı da olmayabilir. Açılacak bir giriş
		// olmadığından okunamaması uyarı değildir; bir kez yazılır.
		z.bakilacak = a.simdi().Add(sahipAraligi)
		if z.ayrilmadi {
			return
		}
		z.ayrilmadi = true
		neden := "sahip rolü yok"
		if err != nil {
			neden = "sahip rolü okunamıyor"
			a.tam("sahip girişi %s: %v", urun, err)
		}
		a.yaz(0, rapor.Yeni("sahip-girisi", urun, rapor.Bilgi, neden+"; ürün yayına kapalı, durum değişene dek yeniden yazılmaz"))
		return
	case err != nil:
		a.tam("sahip girişi %s: %v", urun, err)
		a.sahipBekle(ctx, urun, z, "sahip girişinin durumu okunamıyor")
		return
	case !d.Acik():
		if !z.bekleyen.IsZero() {
			a.yaz(0, rapor.Yeni("sahip-girisi", urun, rapor.Gecti, "sahip girişi kapalı"))
		}
		sonraki := sahipAraligi
		if !z.bakildi {
			sonraki = sahipIkinci
		}
		*z = sahipIzi{bakildi: true, rolVar: z.rolVar, bakilacak: a.simdi().Add(sonraki), posta: z.posta, postaSonu: z.postaSonu}
		return
	case kapali:
		// Yazamayan ajan kilidi bir anlığına da almaz, yalnız durumuna bakar. Giriş, başka bir ajan sürecinin o an koşan göç
		// işinindir belki: o zaman kimseye "elle kapat" denmez.
		neden := a.gocKosuyor(ctx, urun)
		if neden == "" && kilit.TutuluMu(a.OrtakKilit, a.ProcLocks) == kilit.Tutuluyor {
			neden = "sahip girişi açık; ortak kilit başka bir işte"
		}
		if neden != "" {
			a.sahipBekle(ctx, urun, z, neden)
			return
		}
		a.sahipUyar(ctx, urun, z, "sahip girişi açık; ajan bu ürüne yazmıyor, elle kapatılmalı")
		return
	}
	kl, err := kilit.Dene(a.OrtakKilit)
	if err != nil {
		if !errors.Is(err, kilit.ErrTutuluyor) {
			a.tam("sahip girişi %s: %v", urun, err)
		}
		a.sahipBekle(ctx, urun, z, "sahip girişi açık; ortak kilit bekleniyor")
		return
	}
	defer kl.Birak()
	if kr := a.Kapilar.Denetle(ctx); kr.Bekle {
		a.sahipBekle(ctx, urun, z, "sahip girişi açık; çakışan iş bekleniyor: "+strings.Join(kr.Nedenler, ", "))
		return
	}
	if neden := a.gocKosuyor(ctx, urun); neden != "" {
		a.sahipBekle(ctx, urun, z, neden)
		return
	}
	if err := kilit.SahipYaz(a.Canli.SahipDosyasi, "sahip-girisi "+urun, a.simdi()); err != nil {
		a.tam("sahip satırı: %v", err)
	}
	if err := a.Sahip.SahipGirisiniKapat(ctx, urun); err != nil {
		a.tam("sahip girişi %s: %v", urun, err)
		a.sahipUyar(ctx, urun, z, "açık kalmış sahip girişi kapatılamadı; yeniden denenecek")
		return
	}
	*z = sahipIzi{bakildi: true, rolVar: true, bakilacak: a.simdi().Add(sahipAraligi)}
	a.sahipBildir(ctx, urun, z, rapor.Yeni("sahip-girisi", urun, rapor.Bilgi, "göç işi koşmazken açık kalmış sahip girişi kapatıldı, oturumları sonlandırıldı"))
}

// gocKosuyor göç kabı yaşıyorsa ya da yaşayıp yaşamadığı okunamıyorsa girişe dokunmama nedenini verir.
func (a *Ajan) gocKosuyor(ctx context.Context, urun string) string {
	switch yasiyor, err := a.GocKabi(ctx, politika.GocKabi(urun)); {
	case err != nil:
		a.tam("sahip girişi %s: %v", urun, err)
		return "sahip girişi açık; göç işinin koşup koşmadığı okunamıyor"
	case yasiyor:
		return "sahip girişi açık; göç işi koşuyor"
	}
	return ""
}

// sahipGirisiyle göç işini ürünün sahip girişiyle koşar (veritabani.Istemci.SahipGirisiyle). Giriş kapatılamazsa hemen
// bildirir; sonraki turda SahipDenetle yeniden kapatır. Ortak yayın kilidi altında çağrılır.
func (a *Ajan) sahipGirisiyle(ctx context.Context, urun string, is func(ctx context.Context, g veritabani.SahipGirisi) error) error {
	if !a.Canli.yazabilir(urun) {
		return errors.New("sahip girişi: ajan bu ürüne yazmıyor")
	}
	a.sahipIzi(urun).bakilacak = time.Time{}
	err := a.Sahip.SahipGirisiyle(ctx, urun, is)
	var acik *veritabani.AcikKaldi
	if errors.As(err, &acik) {
		a.kapatilamadi(ctx, urun, acik)
	}
	return err
}

// kapatilamadi göç işinin sonunda kapatılamayan girişi bildirir; sonraki turda SahipDenetle yeniden dener.
func (a *Ajan) kapatilamadi(ctx context.Context, urun string, err error) {
	a.tam("sahip girişi %s: %v", urun, err)
	z := a.sahipIzi(urun)
	z.bakilacak = time.Time{}
	a.sahipUyar(ctx, urun, z, "göç işi bitti ama sahip girişi kapatılamadı; yeniden denenecek")
}

// sahipBekle bekleme nedenini bir kez yazar; bekleme uzarsa uyarır.
func (a *Ajan) sahipBekle(ctx context.Context, urun string, z *sahipIzi, neden string) {
	if z.bekleyen.IsZero() {
		z.bekleyen = a.simdi()
	}
	if a.simdi().Sub(z.bekleyen) >= sahipSabri {
		a.sahipUyar(ctx, urun, z, neden)
	} else if z.neden != neden {
		z.neden = neden
		a.yaz(0, rapor.Yeni("sahip-girisi", urun, rapor.Bekle, neden))
	}
}

// sahipUyar uyarıyı çıktıya yazar ve postalar; aynı nedeni altı saatte bir yineler, yeni bir neden beklemez.
func (a *Ajan) sahipUyar(ctx context.Context, urun string, z *sahipIzi, neden string) {
	if z.bekleyen.IsZero() {
		z.bekleyen = a.simdi()
	}
	if son, var_ := z.uyarildi[neden]; var_ && a.simdi().Sub(son) < sahipYineleme {
		return
	}
	if z.uyarildi == nil {
		z.uyarildi = map[string]time.Time{}
	}
	z.uyarildi[neden] = a.simdi()
	a.sahipBildir(ctx, urun, z, rapor.Yeni("sahip-girisi", urun, rapor.Kaldi, neden),
		rapor.Yeni("sahip-girisi", urun, rapor.Bilgi, "parola en çok yirmi dakika geçerlidir; açık bir oturum daha uzun sürebilir"))
}

func (a *Ajan) sahipBildir(ctx context.Context, urun string, z *sahipIzi, satirlar ...rapor.Satir) {
	a.yaz(0, satirlar...)
	z.posta, z.postaSonu = satirlar, a.simdi().Add(bildirimDenemes)
	a.sahipPostala(ctx, urun, z)
}

// sahipPostala bekleyen uyarıyı gönderir; gönderilemeyen bir saat boyunca her turda yeniden denenir. Ajan dururken de
// dener. Gölge kipte posta yoktur.
func (a *Ajan) sahipPostala(ctx context.Context, urun string, z *sahipIzi) {
	if z.posta == nil || a.Canli == nil || a.Canli.Uyari == nil {
		z.posta = nil
		return
	}
	c, iptal := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer iptal()
	if err := a.Canli.Uyari.Gonder(c, "Veritabanı sahip girişi, "+urun, z.posta); err != nil {
		a.tam("sahip girişi %s: posta: %v", urun, err)
		if a.simdi().Before(z.postaSonu) {
			return
		}
	}
	z.posta = nil
}
