package surum

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

const (
	sayfaBoyu  = 100
	enCokSayfa = 10
	enUzunNot  = 60000
)

// Oku ürün deposunun API'sinde yol'u GET ile okur.
type Oku func(ctx context.Context, yol string, v any) error

type kayit struct {
	Surum
	sha string // Etiketin gösterdiği commit.
}

// Aday yayınlanacak main commit'inin sürümüdür. Onay metni ve Release aynı adaydan yazılır.
type Aday struct {
	Surum
	Var   bool    // Kaynağın sürümü zaten açık.
	Hepsi []Surum // Var olan kararlı sürümler.

	depo   string
	u      plan.Urun
	onceki Surum
	aralik []Commit
}

// Bul kaynağın sürümünü önceki sürümlerden ve main geçmişinden çıkarır.
func Bul(ctx context.Context, o Oku, depo string, u plan.Urun) (Aday, error) {
	a := Aday{depo: depo, u: u}
	kararli, adlar, err := o.surumler(ctx)
	if err != nil {
		return a, err
	}
	if len(kararli) == 0 {
		return a, errors.New("önceki sürüm yok, ilk sürüm elle açılır")
	}
	for _, k := range kararli {
		a.Hepsi = append(a.Hepsi, k.Surum)
		if k.sha == u.KaynakSHA && !a.Var { // Geri alınmış bir yayın yeniden çıkıyor.
			a.Surum, a.Var = k.Surum, true
		}
	}
	if a.Var {
		return a, nil
	}
	a.onceki = kararli[0].Surum
	if a.aralik, err = o.aralik(ctx, u.KaynakSHA, kararli[0], kararli); err != nil {
		return a, err
	}
	a.Surum = a.onceki.Sonraki(a.aralik)
	if adlar[a.String()] {
		return a, fmt.Errorf("%s etiketi ya da Release'i zaten var", a)
	}
	if len(a.Not(u.KaynakSHA)) > enUzunNot {
		return a, errors.New("sürüm notu çok uzun")
	}
	return a, nil
}

// BirlesinceBelli onay metnindeki notta, yayın PR'ı birleşmeden bilinmeyen production commit'inin yerini tutar.
const BirlesinceBelli = "<birleşince belli olur>"

// Not Release'in tam notudur. production yayın PR'ı birleşince oluşan commit'tir.
func (a Aday) Not(production string) string {
	return fmt.Sprintf("production %s (ağaç %s) = main %s\nproduction özeti: ghcr.io/%s@%s\n\n%sÖnceki sürüm: %s · https://github.com/%[4]s/compare/%[7]s...%[8]s\n",
		production, a.u.Agac, a.u.KaynakSHA, a.depo, a.u.HedefOzet, Notlar(a.aralik), a.onceki, a)
}

// surumler kararlı Release'leri en yeniden eskiye verir. adlar taslak, ön sürüm ve Release'siz etiketler dahil
// kullanılmış bütün adlardır.
func (o Oku) surumler(ctx context.Context) (kararli []kayit, adlar map[string]bool, err error) {
	okunamadi := errors.New("önceki sürümler okunamadı")
	var refler []struct {
		Ref   string `json:"ref"`
		Nesne struct {
			Tur string `json:"type"`
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if o(ctx, "/git/matching-refs/tags/v", &refler) != nil {
		return nil, nil, okunamadi
	}
	adlar = map[string]bool{}
	commitler := map[string]string{}
	for _, r := range refler {
		ad := strings.TrimPrefix(r.Ref, "refs/tags/")
		adlar[ad] = true
		if r.Nesne.Tur == "commit" {
			commitler[ad] = r.Nesne.SHA
		}
	}
	for s := 1; ; s++ {
		var sayfa []struct {
			Ad      string `json:"tag_name"`
			Taslak  bool   `json:"draft"`
			OnSurum bool   `json:"prerelease"`
		}
		if s > enCokSayfa || o(ctx, fmt.Sprintf("/releases?per_page=%d&page=%d", sayfaBoyu, s), &sayfa) != nil {
			return nil, nil, okunamadi
		}
		for _, r := range sayfa {
			adlar[r.Ad] = true
			v, ok := Coz(r.Ad)
			if !ok || r.Taslak || r.OnSurum {
				continue
			}
			k := kayit{v, commitler[r.Ad]}
			if k.sha == "" { // Açıklamalı etiket commit'i dolaylı gösterir.
				if k.sha, err = o.EtiketCommiti(ctx, r.Ad); err != nil {
					return nil, nil, okunamadi
				}
			}
			kararli = append(kararli, k)
		}
		if len(sayfa) < sayfaBoyu {
			break
		}
	}
	slices.SortFunc(kararli, func(a, b kayit) int { return b.Karsilastir(a.Surum) })
	return kararli, adlar, nil
}

func (o Oku) EtiketCommiti(ctx context.Context, ad string) (string, error) {
	var c struct {
		SHA string `json:"sha"`
	}
	err := o(ctx, "/commits/"+ad, &c)
	return c.SHA, err
}

// aralik kaynaktan geriye, ilk karşılaşılan sürüme kadar olan commit'lerdir (eskiden yeniye). O sürüm en yenisi
// değilse, en yenisi ancak main'e girmemiş bir acil düzeltme olabilir. Yoksa kaynak daha yeni bir sürümün gerisindedir.
func (o Oku) aralik(ctx context.Context, kaynak string, onceki kayit, kararli []kayit) ([]Commit, error) {
	surumlu := map[string]bool{}
	for _, k := range kararli {
		surumlu[k.sha] = true
	}
	type commit struct {
		SHA    string `json:"sha"`
		Commit struct {
			Mesaj string `json:"message"`
		} `json:"commit"`
		Ebeveynler []struct {
			SHA string `json:"sha"`
		} `json:"parents"`
	}
	okunan := map[string]commit{}
	var zincir []Commit
	siradaki := kaynak
	for s := 1; s <= enCokSayfa; s++ {
		var sayfa []commit
		yol := fmt.Sprintf("/commits?sha=%s&per_page=%d&page=%d", kaynak, sayfaBoyu, s)
		if err := o(ctx, yol, &sayfa); err != nil {
			return nil, fmt.Errorf("main geçmişi okunamadı: %w", err)
		}
		for _, c := range sayfa {
			okunan[c.SHA] = c
		}
		for {
			if surumlu[siradaki] {
				slices.Reverse(zincir)
				if siradaki == onceki.sha {
					return zincir, nil
				}
				return zincir, o.mainDisinda(ctx, onceki)
			}
			c, ok := okunan[siradaki]
			if !ok {
				break
			}
			if len(c.Ebeveynler) != 1 {
				return nil, fmt.Errorf("aralıkta tek ebeveynli olmayan commit var (%.7s), sürüm elle açılır", c.SHA)
			}
			zincir = append(zincir, Commit{SHA: c.SHA, Mesaj: c.Commit.Mesaj})
			siradaki = c.Ebeveynler[0].SHA
		}
		if len(sayfa) < sayfaBoyu {
			break
		}
	}
	return nil, errors.New("önceki sürüm kaynağın geçmişinde bulunamadı")
}

func (o Oku) mainDisinda(ctx context.Context, k kayit) error {
	var c struct {
		Durum string `json:"status"`
	}
	if err := o(ctx, "/compare/"+politika.AnaDal+"..."+k.sha+"?per_page=1", &c); err != nil {
		return fmt.Errorf("önceki sürümün yeri okunamadı: %w", err)
	}
	if c.Durum != "ahead" && c.Durum != "diverged" {
		return fmt.Errorf("%s kaynaktan daha yeni, sürüm elle açılır", k)
	}
	return nil
}
