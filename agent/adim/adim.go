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

// Bekle, adımın şimdi koşamayacağını söyler (ör. gece rotasyonu koşuyor); iş sonra aynı adımdan sürer.
type Bekle struct{ Neden string }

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
	// Golge: yazan adımlar koşmaz, günlüğe "atlandi" yazılır.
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
	for _, a := range adimlar {
		if sonuc, ok, err := y.Kayit.KurtarmaIsareti(); err != nil {
			return err
		} else if ok {
			return &ElleKurtarildi{Sonuc: sonuc}
		}
		if err := y.adim(ctx, a); err != nil {
			return err
		}
	}
	return nil
}

func (y *Yurutucu) adim(ctx context.Context, a Adim) error {
	son, var_, err := y.Kayit.SonAdim(a.Ad)
	if err != nil {
		return err
	}
	if a.Yazar && y.Golge {
		if !var_ || son.Sonuc != gunluk.SonucAtlandi {
			return y.Kayit.AdimYaz(a.Ad, gunluk.SonucAtlandi, "gölge kip: yazılmadı")
		}
		return nil
	}
	if var_ && (son.Sonuc == gunluk.SonucGecti || (a.Yazar && son.Sonuc == gunluk.SonucBasladi)) {
		if a.Yazar {
			ok, err := a.Kanit(ctx)
			if err != nil {
				return err
			}
			if ok {
				if son.Sonuc == gunluk.SonucBasladi {
					return y.Kayit.AdimYaz(a.Ad, gunluk.SonucGecti, "sürüldü: sonuç yerinde")
				}
				return nil
			}
			if son.Sonuc == gunluk.SonucGecti {
				_ = y.Kayit.AdimYaz(a.Ad, gunluk.SonucKaldi, "kanıt tutmuyor")
				return ErrKanitTutmuyor
			}
			// Yarıda kalmış yazım: sonuç yerinde değil, adım yeniden koşar (adımlar yeniden koşmaya dayanıklı yazılır).
		} else if !y.YenidenDenetle {
			return nil
		}
	}
	if a.Yazar {
		if err := y.Kayit.AdimYaz(a.Ad, gunluk.SonucBasladi, ""); err != nil {
			return err
		}
	}
	kanit, err := a.Kos(ctx)
	if err != nil {
		var b *Bekle
		if errors.As(err, &b) {
			_ = y.Kayit.AdimYaz(a.Ad, gunluk.SonucBekle, b.Neden)
			return err
		}
		_ = y.Kayit.AdimYaz(a.Ad, gunluk.SonucKaldi, kanit)
		return err
	}
	return y.Kayit.AdimYaz(a.Ad, gunluk.SonucGecti, kanit)
}
