package main

import (
	"context"
	"errors"
	"os"
	"strconv"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
)

type yapit struct {
	ham []byte
	son time.Time
}

type onayDenetimi struct {
	gh       *github.Istemci
	yetkili  func(login string, id int64) bool
	yazarKur func() (akis.Yazar, error)
}

// Onay geçmişi koşuya aittir. Aynı denemedeki korunan işin gerçekten
// başlamış olmasını ve yapıtın o işten önce gelmesini ayrıca denetle.
func (d onayDenetimi) onayliPlan(ctx context.Context, g akis.Girdi) (*yapit, error) {
	gh := d.gh
	if gh == nil || d.yetkili == nil {
		return nil, errors.New("onay denetimi eksik")
	}
	id, err := strconv.ParseInt(os.Getenv("YAPIT_ID"), 10, 64)
	if err != nil || id <= 0 {
		return nil, errors.New("plan yapıtının kimliği yok")
	}
	k, err := gh.Kosu(ctx, g.Kosu)
	if err != nil || k.ID != g.Kosu || k.Deneme != g.Deneme || k.SHA != g.KaynakCommit || k.Yol != isAkisi ||
		k.Olay != "workflow_dispatch" || k.Dal != politika.AnaDal || k.Baslama.IsZero() ||
		k.Depo == nil || k.Depo.TamAd != politika.TamDepo || k.BasDepo == nil || k.BasDepo.TamAd != politika.TamDepo {
		return nil, errors.New("koşu ve deneme doğrulanamadı")
	}
	isler, err := gh.DenemeIsleri(ctx, g.Kosu, g.Deneme)
	if err != nil {
		return nil, errors.New("denemenin işleri okunamadı")
	}
	var bekleme time.Time
	for _, is := range isler {
		if is.Ad != "yayin" {
			continue
		}
		if !bekleme.IsZero() || is.KosuID != g.Kosu || is.Deneme != g.Deneme || is.Durum != "in_progress" ||
			is.ID <= 0 || is.RunnerID == nil || *is.RunnerID <= 0 || len(is.Adimlar) == 0 ||
			is.Baslama == nil || is.Olusturma.IsZero() || is.Olusturma.After(*is.Baslama) {
			return nil, errors.New("onay bekleyen iş doğrulanamadı")
		}
		bekleme = is.Olusturma
	}
	onaylar, err := gh.Onaylar(ctx, g.Kosu)
	if bekleme.IsZero() || err != nil || !d.onayli(onaylar) {
		return nil, errors.New("production ortamı için geçerli onay bulunamadı")
	}
	ad := "plan-" + strconv.Itoa(g.Deneme)
	liste, err := gh.Yapitlar(ctx, g.Kosu, ad)
	if err != nil || len(liste) != 1 {
		return nil, errors.New("bu denemenin tek plan yapıtı bulunamadı")
	}
	a := liste[0]
	if a.Ad != ad || a.ID != id || a.Kosu.ID != g.Kosu || a.Kosu.BasSHA != g.KaynakCommit || a.SuresiDoldu ||
		a.Boyut <= 0 || a.Boyut > politika.EnBuyukPlan || a.Olusturma.Before(k.Baslama.Truncate(time.Second)) || a.Olusturma.After(bekleme) {
		return nil, errors.New("yapıt bu denemeye veya onay öncesine ait değil ya da geçersiz")
	}
	ham, err := gh.YapitDosyasi(ctx, id, "plan.json", politika.EnBuyukPlan)
	if err != nil {
		return nil, errors.New("tek plan.json içeren arşiv okunamadı")
	}
	p, err := plan.Ayristir(ham)
	if err != nil || p.Olusturma.After(a.Olusturma.Add(time.Second)) {
		return nil, errors.New("plan içeriği veya oluşturma zamanı geçersiz")
	}
	return &yapit{ham: ham, son: p.SonGecerlilik}, nil
}

func (d onayDenetimi) onayli(onaylar []github.Onay) bool {
	bulundu := false
	for _, o := range onaylar {
		if o.Durum != "approved" {
			continue
		}
		for _, e := range o.Ortamlar {
			if e.Ad == politika.OrtamProduction {
				if d.yetkili == nil || !d.yetkili(o.Kisi.Login, o.Kisi.ID) {
					return false
				}
				bulundu = true
			}
		}
	}
	return bulundu
}
