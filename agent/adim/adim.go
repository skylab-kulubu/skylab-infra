// Package adim, yayın ajanının bir işi adım adım koşturmasıdır ve kaldığı yerden sürmesidir. Her adımın sonucu
// günlüğe yazılır. Ajan yeniden başlarsa geçmiş adımları yeniden koşmaz: sunucuya yazan bir adımın sonucunu bir iki
// ucuz okumayla (kanıt) doğrular, salt okur adımı atlar. Pahalı denetimleri yeniden koşmak yalnız açık istekle olur
// (bugünkü sihirbazlardaki --yeniden-denetle). Her adımdan önce kurtarma işaretine bakılır: kurtarma sihirbazı işi
// elle bitirdiyse (bilet 28) ajan o işte hiçbir şey yapmaz.
package adim

import (
	"context"
	"errors"
	"fmt"

	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
)

// Adim işin bir adımıdır.
type Adim struct {
	Ad string
	// Yazar: adım sunucuya, Dokploy'a ya da GitHub'a yazar. Gölge kipte yazan adım hiç koşmaz.
	Yazar bool
	// Kos adımı koşar; dönen metin günlüğe kanıt olarak yazılır (rapor paketinin izinli satırı olmalı).
	Kos func(ctx context.Context) (string, error)
	// Kanit yazan adımın sonucunun hâlâ yerinde olduğunu bir iki okumayla söyler. Yazan adımda zorunludur.
	Kanit func(ctx context.Context) (bool, error)
}

// Bekle, adımın şimdi koşamayacağını söyler (ör. gece rotasyonu koşuyor); iş sonra aynı adımdan sürer. Yeni,
// Yurutucu'nun bu beklemeyi günlüğe yeni yazdığını söyler (aynı adım aynı nedenle art arda beklerse bir kez yazılır).
type Bekle struct {
	Neden string
	Yeni  bool
}

func (b *Bekle) Error() string { return "bekle: " + b.Neden }

// ElleKurtarildi: kurtarma sihirbazı işi elle bitirdi; ajan bu işte hiçbir şey yazmaz, yalnız kaydı kapatır.
type ElleKurtarildi struct{ Sonuc string }

func (e *ElleKurtarildi) Error() string { return "elle kurtarıldı: " + e.Sonuc }

// ErrKanitTutmuyor: daha önce geçmiş bir yazma adımının sonucu artık yerinde değil (arada biri değiştirdi). Ajan
// durur; insan bakmalı.
var ErrKanitTutmuyor = errors.New("geçmiş adımın kanıtı artık tutmuyor")

// Yurutucu adımları bir günlük kaydı üzerinde koşturur.
type Yurutucu struct {
	Kayit *gunluk.Kayit
	// Golge: yazan adımlar koşmaz, günlüğe "atlandi" yazılır. Kayıt gölge kipte alınmışsa (Bilgi.Kip) ajan sonra canlı
	// kipe geçse bile o kaydın yazan adımları koşmaz: o yayını sihirbaz yaptı, ikinci kez yazılmaz.
	Golge bool
	// YenidenDenetle: geçmiş salt okur adımlar da yeniden koşar (açık istek).
	YenidenDenetle bool
}

// Yurut adımları sırayla koşturur. Dönen hata *Bekle, *ElleKurtarildi, ErrKanitTutmuyor ya da adımın hatasıdır.
func (y *Yurutucu) Yurut(ctx context.Context, adimlar []Adim) error {
	for _, a := range adimlar {
		if a.Yazar && a.Kanit == nil {
			return fmt.Errorf("yazan adım %s kanıtsız", a.Ad)
		}
	}
	b, err := y.Kayit.Bilgi()
	if err != nil {
		return err
	}
	golge := y.Golge || b.Kip != gunluk.KipCanli
	for _, a := range adimlar {
		if sonuc, ok, err := y.Kayit.KurtarmaIsareti(); err != nil {
			return err
		} else if ok {
			return &ElleKurtarildi{Sonuc: sonuc}
		}
		if err := y.adim(ctx, a, golge); err != nil {
			return err
		}
	}
	return nil
}

func (y *Yurutucu) adim(ctx context.Context, a Adim, golge bool) error {
	son, var_, err := y.Kayit.SonAdim(a.Ad)
	if err != nil {
		return err
	}
	if a.Yazar && var_ && son.Sonuc == gunluk.SonucKanitTutmuyor {
		// Kalıcı: insan günlüğü temizleyene dek bu adım ne kanıtla ne yeniden koşar; gölge kip de bu sonucu ezmez.
		return ErrKanitTutmuyor
	}
	if a.Yazar && golge {
		if !var_ || son.Sonuc != gunluk.SonucAtlandi {
			return y.Kayit.AdimYaz(a.Ad, gunluk.SonucAtlandi, "gölge kip: yazılmadı")
		}
		return nil
	}
	switch {
	case a.Yazar && var_:
		// Yazan adım daha önce başlamışsa (geçmiş, yarıda kalmış, düşmüş ya da beklemiş) önce sonucun yerinde olup
		// olmadığına bakılır: yerindeyse yeniden yazılmaz.
		ok, err := a.Kanit(ctx)
		if err != nil {
			return err
		}
		switch {
		case ok && son.Sonuc == gunluk.SonucGecti:
			return nil
		case ok:
			return y.Kayit.AdimYaz(a.Ad, gunluk.SonucGecti, "sürüldü: sonuç yerinde")
		case son.Sonuc == gunluk.SonucGecti:
			_ = y.Kayit.AdimYaz(a.Ad, gunluk.SonucKanitTutmuyor, "kanıt tutmuyor")
			return ErrKanitTutmuyor
		}
		// Sonuç yerinde değil: adım yeniden koşar (adımlar yeniden koşmaya dayanıklı yazılır).
	case !a.Yazar && var_ && son.Sonuc == gunluk.SonucGecti && !y.YenidenDenetle:
		return nil
	}
	// Zaten başlamış ya da bekleyen adım her yoklamada yeniden yazılmaz.
	if a.Yazar && !(var_ && (son.Sonuc == gunluk.SonucBasladi || son.Sonuc == gunluk.SonucBekle)) {
		if err := y.Kayit.AdimYaz(a.Ad, gunluk.SonucBasladi, ""); err != nil {
			return err
		}
	}
	kanit, err := a.Kos(ctx)
	if err != nil {
		if ctx.Err() != nil {
			// Ajan duruyor: adım düşmedi, yarıda kaldı.
			return err
		}
		var b *Bekle
		if errors.As(err, &b) {
			if !var_ || son.Sonuc != gunluk.SonucBekle || son.Kanit != b.Neden {
				b.Yeni = true
				_ = y.Kayit.AdimYaz(a.Ad, gunluk.SonucBekle, b.Neden)
			}
			return err
		}
		_ = y.Kayit.AdimYaz(a.Ad, gunluk.SonucKaldi, kanit)
		return err
	}
	return y.Kayit.AdimYaz(a.Ad, gunluk.SonucGecti, kanit)
}
