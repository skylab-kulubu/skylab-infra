// Package yazar, onaydan sonraki GitHub yazımlarını yapar: dağıtım kaydı, yayın PR'ı, birleştirme, sürüm. Sırayı ve neyin
// yeniden deneneceğini toplu/akis belirler. Hata metinleri herkese açık günlüğe girer, bu yüzden yalnız işin adını ve
// HTTP kodunu taşır.
package yazar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/imaj"
	"github.com/skylab-kulubu/skylab-infra/toplu/kaynak"
	"github.com/skylab-kulubu/skylab-infra/toplu/urun"
)

const (
	enCokGovde = 8 << 20
)

// Yazar akis.Yazar'ın GitHub'a yazan halidir. Yazımlar yayın uygulamasının belirteciyle yapılır. İki depo için iki
// ayrı belirteç vardır, ikisi de yalnız o deponun gerektirdiği izinleri taşır.
type Yazar struct {
	imaj.DisKaynak
	kosular  func(ctx context.Context, sha string) ([]imaj.Kosu, error)
	platform api // Dağıtım kaydının deposu.
	urun     api // Yayımlanan ürünün deposu.
	hedef    urun.Urun
	simdi    func() time.Time
	uyu      func(context.Context, time.Duration) error
}

// Yeni u ürününü k ile yayımlayan bir Yazar kurar. İmajı ve iş akışı koşularını okumak için işin kendi belirteci (jeton) yeter.
func Yeni(k github.Kimlik, jeton string, u urun.Urun) *Yazar {
	h := &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	belirtec := func(depo string, izinler github.Izinler) api {
		return api{http: h, depo: politika.Sahip + "/" + depo,
			jeton: &github.Uygulama{HTTP: h, Kimlik: k, Depolar: []string{depo}, Izinler: izinler}}
	}
	return &Yazar{
		DisKaynak: imaj.Istemci{Urun: u, Jeton: jeton},
		kosular:   kaynak.Yeni(jeton, u).UretimKosulari,
		platform:  belirtec(politika.Depo, github.Izinler{"deployments": "write", "metadata": "read"}),
		// Yayın commit'i iş akışı dosyalarını da taşıyabilir. GitHub bunun için ayrı bir izin ister.
		urun: belirtec(u.Ad, github.Izinler{"actions": "read", "checks": "read", "contents": "write", "metadata": "read",
			"pull_requests": "write", "workflows": "write"}),
		hedef: u,
		simdi: time.Now,
		uyu:   uyu,
	}
}

func (y *Yazar) Simdi() time.Time { return y.simdi().UTC() }

func (y *Yazar) Uyu(ctx context.Context, d time.Duration) error { return y.uyu(ctx, d) }

func uyu(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (y *Yazar) Kosular(ctx context.Context, sha string) ([]imaj.Kosu, error) {
	return y.kosular(ctx, sha)
}

func (y *Yazar) DagitimAc(ctx context.Context, govde json.RawMessage) (*http.Response, error) {
	return y.platform.gonder(ctx, http.MethodPost, "/deployments", govde)
}

func (y *Yazar) DurumlariOku(ctx context.Context, id int64) (*http.Response, error) {
	return y.platform.gonder(ctx, http.MethodGet, fmt.Sprintf("/deployments/%d/statuses?per_page=100", id), nil)
}

func (y *Yazar) DurumYaz(ctx context.Context, id int64, durum, aciklama string) (*http.Response, error) {
	return y.platform.gonder(ctx, http.MethodPost, fmt.Sprintf("/deployments/%d/statuses", id),
		map[string]any{"state": durum, "description": aciklama, "auto_inactive": false})
}

// api tek bir deponun GitHub REST API'sidir. İsteği bir kez gönderir, yönlendirmeyi izlemez.
type api struct {
	http  *http.Client
	jeton github.JetonKaynagi
	depo  string
}

// errGonderilmedi isteğin GitHub'a hiç gitmediği kesin demektir.
var errGonderilmedi = errors.New("GitHub isteği gönderilmedi")

// httpKodu GitHub'ın beklenmeyen yanıtıdır.
type httpKodu int

func (k httpKodu) Error() string { return fmt.Sprintf("GitHub HTTP %d", int(k)) }

func (a api) gonder(ctx context.Context, yontem, yol string, govde any) (*http.Response, error) {
	var icerik io.Reader
	if govde != nil {
		b, err := json.Marshal(govde)
		if err != nil {
			return nil, errGonderilmedi
		}
		icerik = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, yontem, github.VarsayilanTaban+"/repos/"+a.depo+yol, icerik)
	if err != nil {
		return nil, errGonderilmedi
	}
	jeton, err := a.jeton.Jeton(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: yayın uygulamasının belirteci alınamadı", errGonderilmedi)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("Authorization", "Bearer "+jeton)
	if govde != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	r, err := a.http.Do(req)
	if err != nil {
		return nil, errors.New("GitHub'a ulaşılamadı")
	}
	return r, nil
}

// cagir isteği gönderir, beklenen kodu denetler ve yanıtı v'ye çözer (v nil olabilir).
func (a api) cagir(ctx context.Context, yontem, yol string, govde any, kod int, v any) error {
	r, err := a.gonder(ctx, yontem, yol, govde)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != kod {
		return httpKodu(r.StatusCode)
	}
	if v == nil {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, enCokGovde+1))
	if err != nil || len(b) > enCokGovde || json.Unmarshal(b, v) != nil {
		return errors.New("GitHub yanıtı eksik veya çözülemedi")
	}
	return nil
}
