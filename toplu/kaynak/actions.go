package kaynak

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/imaj"
	"github.com/skylab-kulubu/skylab-infra/toplu/kapi"
)

type kosu struct {
	imaj.Kosu
	Depo    github.Depo `json:"repository"`
	BasDepo github.Depo `json:"head_repository"`
}

type is struct {
	imaj.Is
	ID     int64  `json:"id"`
	Kosu   int64  `json:"run_id"`
	Deneme int64  `json:"run_attempt"`
	SHA    string `json:"head_sha"`
	Durum  string `json:"status"`
}

// Kosular yalnız sabitlenen main commit'inin push kayıtlarını okur.
func (o *okuma) Kosular(ctx context.Context, sha string) ([]imaj.Kosu, error) {
	return o.kosular(ctx, sha, politika.AnaDal)
}

// UretimKosulari production commit'inin push koşularını, başarılı GHCR koşusunun bütün işleriyle okur. İstek sınırı her
// çağrıda baştan başlar, çünkü çağıran imaj terfisi bitene dek yeniden sorar.
func (i *Istemci) UretimKosulari(ctx context.Context, sha string) ([]imaj.Kosu, error) {
	if i == nil || i.jeton == "" {
		return nil, errors.New("GitHub okuyucusu yapılandırılmadı")
	}
	return i.okuma().kosular(ctx, sha, politika.OrtamProduction)
}

// Başarı süzgeci bazı başarılı koşuları da gizlediğinden kullanılmaz.
func (o *okuma) kosular(ctx context.Context, sha, dal string) ([]imaj.Kosu, error) {
	if !gecerliSHA(sha) {
		return nil, errors.New("koşular için tam SHA gerekli")
	}
	q := url.Values{"head_sha": {sha}, "event": {"push"}, "branch": {dal}}
	kayitlar, err := sayfalar[kosu](ctx, o, "/actions/runs", "workflow_runs", q)
	if err != nil {
		return nil, err
	}
	imajAkisi := o.urun.Hat.Imaj.Ad
	beklenen := []string{imajAkisi}
	if dal == politika.AnaDal {
		if test := o.urun.Hat.Test.Ad; test != imajAkisi {
			beklenen = append(beklenen, test)
		}
		if o.urun.Goc != nil && !o.geriAl { // Göç denetiminden önceki bir kaynağa da dönülebilir.
			beklenen = append(beklenen, "Migrations")
		}
	}
	eksik := func() int {
		return len(slices.DeleteFunc(slices.Clone(beklenen), func(ad string) bool {
			return slices.ContainsFunc(kayitlar, func(k kosu) bool { return k.Ad == ad })
		}))
	}
	if eksik() > 0 {
		if kayitlar, err = o.gizliKosular(ctx, sha, dal, kayitlar); err != nil {
			return nil, err
		}
	}
	// Main'e push bu akışları birlikte başlatır. Biri hâlâ görünmüyorsa liste eksiktir, commit kırmızı sayılıp atlanmaz.
	if n := eksik(); n > 0 && n < len(beklenen) {
		return nil, errors.New("commit'in koşularından biri listede yok")
	}
	var sonuc []imaj.Kosu
	goruldu := map[int64]bool{}
	for _, k := range kayitlar {
		if k.ID <= 0 || goruldu[k.ID] || k.Deneme < 1 || k.Numara < 1 || k.Depo.TamAd != o.urun.Depo() || k.BasDepo.TamAd != o.urun.Depo() ||
			k.SHA != sha || k.Dal != dal || k.Olay != "push" || k.Ad == "" || k.Yol == "" || !k.GecerliDurum() {
			return nil, errors.New("koşu ve kaynak eşleşmedi")
		}
		goruldu[k.ID] = true
		if k.Sonuc == "success" && (len(k.GerekliIsler(o.urun)) > 0 || dal == politika.OrtamProduction && k.Ad == imajAkisi) {
			k.Isler, err = o.isler(ctx, k.Kosu)
			if err != nil {
				if k.Ad == imajAkisi {
					err = kapi.Imaj.Hata(err)
				}
				return nil, err
			}
		}
		sonuc = append(sonuc, k.Kosu)
	}
	return sonuc, nil
}

// gizliKosular head_sha süzgecinin göstermediği koşuları deponun son koşularında tam SHA ile arar.
func (o *okuma) gizliKosular(ctx context.Context, sha, dal string, kayitlar []kosu) ([]kosu, error) {
	var son struct {
		Kosular []kosu `json:"workflow_runs"`
	}
	if err := o.al(ctx, fmt.Sprintf("/actions/runs?per_page=%d", sayfaBoyu), &son); err != nil {
		return nil, err
	}
	for _, k := range son.Kosular {
		ayni := func(b kosu) bool { return b.ID == k.ID }
		if k.SHA == sha && k.Dal == dal && k.Olay == "push" && !slices.ContainsFunc(kayitlar, ayni) {
			kayitlar = append(kayitlar, k)
		}
	}
	return kayitlar, nil
}

// Yalnız kanıt işi yeniden koştuysa sandbox önceki denemede kalır.
// Her zorunlu işin aynı koşudaki son sonucunu alırız. Kırmızı ya da
// atlanmış bir işin yerine eski bir denemedeki yeşil sonuç geçemez.
// Zorunlu iş listesi olmayan production koşusunda bütün işler alınır.
func (o *okuma) isler(ctx context.Context, k imaj.Kosu) ([]imaj.Is, error) {
	aranan := k.GerekliIsler(o.urun)
	if ad := o.urun.Hat.KendiDagitimi; ad != "" && k.Dal == politika.AnaDal {
		aranan = append(aranan, ad) // olmamalı; imaj.Denetle görürse durur
	}
	sonDeneme := map[string]int64{}
	goruldu := map[int64]bool{}
	var sonuc []imaj.Is
	for d := k.Deneme; d >= 1 && (len(aranan) == 0 || len(sonDeneme) < len(aranan)); d-- {
		yol := fmt.Sprintf("/actions/runs/%d/attempts/%d/jobs", k.ID, d)
		isler, err := sayfalar[is](ctx, o, yol, "jobs", url.Values{})
		if err != nil {
			return nil, err
		}
		if len(isler) == 0 {
			return nil, errors.New("başarılı koşunun iş listesi boş")
		}
		for _, j := range isler {
			if j.ID <= 0 || goruldu[j.ID] || j.Kosu != k.ID || j.Deneme != d || j.SHA != k.SHA || j.Durum != "completed" || j.Sonuc == "" || j.Ad == "" {
				return nil, errors.New("işin kaynağı veya denemesi eşleşmedi")
			}
			goruldu[j.ID] = true
			if len(aranan) > 0 && !slices.Contains(aranan, j.Ad) || sonDeneme[j.Ad] > d {
				continue
			}
			if sonDeneme[j.Ad] == d {
				return nil, errors.New("iş aynı denemede yineleniyor")
			}
			sonDeneme[j.Ad] = d
			sonuc = append(sonuc, j.Is)
		}
	}
	return sonuc, nil
}

// total_count sayfalar arasında değişirse veya son sayfa erken biterse
// daha yeni bir deneme gözden kaçabilir. Eksik liste kullanılamaz.
func sayfalar[T any](ctx context.Context, o *okuma, yol, alan string, q url.Values) ([]T, error) {
	q.Set("per_page", strconv.Itoa(sayfaBoyu))
	toplam := -1
	var hepsi []T
	for s := 1; s <= enCokSayfa; s++ {
		q.Set("page", strconv.Itoa(s))
		var p map[string]json.RawMessage
		if err := o.al(ctx, yol+"?"+q.Encode(), &p); err != nil {
			return nil, err
		}
		var liste []T
		var n *int
		if json.Unmarshal(p["total_count"], &n) != nil || n == nil || *n < 0 || *n > enCokSayfa*sayfaBoyu ||
			toplam >= 0 && toplam != *n || json.Unmarshal(p[alan], &liste) != nil || liste == nil || len(liste) != min(*n-len(hepsi), sayfaBoyu) {
			return nil, errors.New("GitHub Actions listesi eksik veya değişti")
		}
		toplam = *n
		hepsi = append(hepsi, liste...)
		if len(hepsi) == toplam {
			return hepsi, nil
		}
	}
	return nil, errors.New("GitHub Actions listesinin sayfa sınırı aşıldı")
}
