package ajan

import (
	"context"
	"errors"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/gocisi"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

// GocKosucu göç kabını açan, bekleyen ve silen parçadır (gocisi.Kosucu; testte sahte).
type GocKosucu interface {
	Hazirla(ctx context.Context, u politika.Urun, ozet string) error
	Kos(ctx context.Context, u politika.Urun, ozet string, g veritabani.SahipGirisi) error
	Topla(ctx context.Context, u politika.Urun) error
}

// gocIsi göç kabıyla sahip girişini birleştirir (uygula.GocIsi). Ortak yayın kilidi altında çağrılır.
type gocIsi struct {
	a *Ajan
	k GocKosucu
}

func (g gocIsi) Hazirla(ctx context.Context, u politika.Urun, ozet string) error {
	return g.k.Hazirla(ctx, u, ozet)
}

// Kos işin kendi hatasını olduğu gibi verir. İş bittikten sonra roller sapmışsa iş tutmamıştır; giriş kapatılamadıysa ya da
// roller okunamadıysa sonuç belirsizdir.
func (g gocIsi) Kos(ctx context.Context, u politika.Urun, ozet string) error {
	kostu, is := false, error(nil)
	err := g.a.sahipGirisiyle(ctx, u.Ad, func(ctx context.Context, giris veritabani.SahipGirisi) error {
		kostu, is = true, g.k.Kos(ctx, u, ozet, giris)
		return is
	})
	if err == nil {
		return nil
	}
	g.a.tam("göç işi %s: %v", u.Ad, err)
	var acik *veritabani.AcikKaldi
	var sapma *veritabani.RolSapmasi
	switch {
	case is != nil:
		return is
	case errors.As(err, &acik):
		return &gocisi.Hata{Neden: "sahip girişi kapatılamadı", Belirsiz: true}
	case !kostu:
		return &gocisi.Hata{Neden: "sahip girişi açılamadı", Belirsiz: true}
	case errors.As(err, &sapma):
		return &gocisi.Hata{Neden: "göç işinden sonra veritabanının rolleri bozuk: " + sapma.Kisa()}
	}
	return &gocisi.Hata{Neden: "göç işinden sonra veritabanının rolleri denetlenemedi", Belirsiz: true}
}

// Topla ajan iş sürerken durduysa koşan aynı kabın bitmesini bekler, sonra girişi kapatır. Ajan bu sırada yeniden duruyorsa
// koşan kabın girişine dokunmaz, onu sonraki açılış kapatır; kap bitmişse giriş yine de kapanır.
func (g gocIsi) Topla(ctx context.Context, u politika.Urun) error {
	is := g.k.Topla(ctx, u)
	if ctx.Err() != nil {
		bak, iptal := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer iptal()
		if g.a.gocKosuyor(bak, u.Ad) != "" {
			return ctx.Err()
		}
	}
	if err := g.a.Sahip.SahipGirisiniKapat(ctx, u.Ad); err != nil {
		g.a.kapatilamadi(ctx, u.Ad, err)
		if is == nil {
			is = &gocisi.Hata{Neden: "sahip girişi kapatılamadı", Belirsiz: true}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return is
}
