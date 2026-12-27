package kaynak

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/skylab-kulubu/skylab-infra/toplu/hazirlik"
)

type nesne struct {
	SHA string `json:"sha"`
}

type gitCommit struct {
	SHA    string `json:"sha"`
	Commit struct {
		Agac  nesne  `json:"tree"`
		Mesaj string `json:"message"`
	} `json:"commit"`
	Ebeveynler []nesne `json:"parents"`
}

// ebeveyn ilk ebeveyndir. İlk commit'te boştur.
func (c gitCommit) ebeveyn() string {
	if len(c.Ebeveynler) == 0 {
		return ""
	}
	return c.Ebeveynler[0].SHA
}

func (o *okuma) dal(ctx context.Context, ad string) (hazirlik.Commit, error) {
	var d struct {
		Ad string    `json:"name"`
		Uc gitCommit `json:"commit"`
	}
	if err := o.al(ctx, "/branches/"+ad, &d); err != nil {
		return hazirlik.Commit{}, fmt.Errorf("%s dalı okunamadı: %w", ad, err)
	}
	if d.Ad != ad || !gecerliSHA(d.Uc.SHA) || !gecerliSHA(d.Uc.Commit.Agac.SHA) {
		return hazirlik.Commit{}, fmt.Errorf("%s dalının ucu ve ağacı doğrulanamadı", ad)
	}
	return hazirlik.Commit{SHA: d.Uc.SHA, Agac: d.Uc.Commit.Agac.SHA}, nil
}

// GitHub tarih sırasıyla ve yan dallarla birlikte döner. Sonraki sayfalar
// dal adına değil ilk okumadaki SHA'ya bağlıdır. Yalnız ilk ebeveyn izlenir.
func (o *okuma) gecmis(ctx context.Context, main hazirlik.Commit, uretimAgac, istenen string) ([]hazirlik.Commit, error) {
	indeks := map[string]hazirlik.Commit{}
	var zincir []hazirlik.Commit
	siradaki := main.SHA
	uretim, kaynak := false, istenen == ""
	for s := 1; s <= enCokSayfa; s++ {
		var sayfa []gitCommit
		yol := fmt.Sprintf("/commits?sha=%s&per_page=%d&page=%d", main.SHA, sayfaBoyu, s)
		if err := o.al(ctx, yol, &sayfa); err != nil {
			return nil, fmt.Errorf("main geçmişi okunamadı: %w", err)
		}
		if len(sayfa) == 0 || len(sayfa) > sayfaBoyu || s == 1 && (sayfa[0].SHA != main.SHA || sayfa[0].Commit.Agac.SHA != main.Agac) {
			return nil, errors.New("geçmiş sabitlenen main ucuyla uyuşmuyor")
		}
		for _, c := range sayfa {
			ilk, _, _ := strings.Cut(c.Commit.Mesaj, "\n")
			x := hazirlik.Commit{SHA: c.SHA, Agac: c.Commit.Agac.SHA, No: hazirlik.PRNo(strings.TrimSuffix(ilk, "\r"))}
			if _, varMi := indeks[x.SHA]; varMi || !gecerliSHA(x.SHA) || !gecerliSHA(x.Agac) || c.Ebeveynler == nil {
				return nil, errors.New("main geçmişinde eksik veya yinelenen commit")
			}
			if len(c.Ebeveynler) > 0 {
				x.IlkEbeveyn = c.Ebeveynler[0].SHA
				if !gecerliSHA(x.IlkEbeveyn) {
					return nil, errors.New("ilk ebeveyn SHA'sı geçersiz")
				}
			}
			indeks[x.SHA] = x
		}
		for len(zincir) < 600 {
			c, varMi := indeks[siradaki]
			if !varMi {
				break
			}
			zincir = append(zincir, c)
			uretim = uretim || c.Agac == uretimAgac
			kaynak = kaynak || c.SHA == istenen
			if uretim && kaynak {
				return zincir, nil
			}
			siradaki = c.IlkEbeveyn
		}
		if len(zincir) >= 600 || siradaki == "" || len(sayfa) < sayfaBoyu {
			break
		}
	}
	return nil, errors.New("production ağacı ve kaynak main'in son 600 ilk ebeveyninde doğrulanamadı")
}

type agacKaydi struct {
	Yol string `json:"path"`
	Tur string `json:"type"`
	SHA string `json:"sha"`
}

func (o *okuma) agac(ctx context.Context, sha string) ([]agacKaydi, error) {
	var a struct {
		SHA     string      `json:"sha"`
		Kesildi *bool       `json:"truncated"`
		Icerik  []agacKaydi `json:"tree"`
	}
	if err := o.al(ctx, "/git/trees/"+sha+"?recursive=1", &a); err != nil {
		return nil, fmt.Errorf("göç yolları okunamadı: %w", err)
	}
	if a.SHA != sha || a.Kesildi == nil || *a.Kesildi || len(a.Icerik) == 0 {
		return nil, errors.New("göç yolları için tam ağaç doğrulanamadı")
	}
	for _, x := range a.Icerik {
		if x.Yol == "" || !gecerliSHA(x.SHA) || (x.Tur != "tree" && x.Tur != "blob" && x.Tur != "commit") {
			return nil, errors.New("ağaç kaydı eksik")
		}
	}
	return a.Icerik, nil
}

func (o *okuma) gocsuzAgac(ctx context.Context, sha string) error {
	l, err := o.agac(ctx, sha)
	if err != nil {
		return err
	}
	for _, x := range l {
		if hazirlik.GocMu(x.Yol) {
			return hazirlik.GocsuzUrun("ağacında göç dosyası var")
		}
	}
	return nil
}
