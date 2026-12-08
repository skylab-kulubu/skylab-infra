// Package ghpr yayın treninin PR'ı GitHub REST API'sinden okuduğu ince katmandır: tren/etiket ve tren/prsatir
// için girdi toplar, karar vermez. Yalnız okur (GET); jeton çağırandan gelir (bilet 08 bağlar).
package ghpr

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/tren/etiket"
)

// Istemci GitHub REST API istemcisi. Taban boşsa https://api.github.com.
type Istemci struct {
	Taban string
	Jeton string
	HTTP  *http.Client
}

// Bilgi: bir PR'dan okunanlar.
type Bilgi struct {
	PR     etiket.PR
	Govde  string
	BasSHA string
}

// VarsayilanGocMu golang-migrate (db/migrations/) ve account-center (migrations/) göç dosyalarını tanır.
func VarsayilanGocMu(yol string) bool {
	return strings.HasPrefix(yol, "db/migrations/") || strings.HasPrefix(yol, "migrations/")
}

const (
	sayfaBoyu  = 100
	enCokSayfa = 30
	enCokGovde = 8 << 20
)

func (i *Istemci) al(ctx context.Context, yol string, v any) error {
	taban := i.Taban
	if taban == "" {
		taban = "https://api.github.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(taban, "/")+yol, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if i.Jeton != "" {
		req.Header.Set("Authorization", "Bearer "+i.Jeton)
	}
	h := i.HTTP
	if h == nil {
		h = &http.Client{Timeout: 30 * time.Second}
	}
	res, err := h.Do(req)
	if err != nil {
		return fmt.Errorf("GET %s: %w", yol, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: HTTP %d", yol, res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, enCokGovde)).Decode(v); err != nil {
		return fmt.Errorf("GET %s: %w", yol, err)
	}
	return nil
}

// sayfali yol'u per_page=100 ile sayfa sayfa okur; her sayfa ekle'ye gider. Son sayfa 100'den kısadır.
func sayfali[T any](ctx context.Context, i *Istemci, yol string, ekle func([]T)) error {
	for s := 1; s <= enCokSayfa; s++ {
		var p []T
		if err := i.al(ctx, fmt.Sprintf("%s?per_page=%d&page=%d", yol, sayfaBoyu, s), &p); err != nil {
			return err
		}
		ekle(p)
		if len(p) < sayfaBoyu {
			return nil
		}
	}
	return fmt.Errorf("GET %s: %d sayfadan uzun", yol, enCokSayfa)
}

type kisi struct {
	Login string `json:"login"`
}

type dosya struct {
	Filename         string `json:"filename"`
	PreviousFilename string `json:"previous_filename"`
}

// Oku PR'ın yazarını, birleştireni, gövdesini, etiketlerini ve etiket olaylarını okur. gocMu verilmişse ve PR göç
// dosyası taşıyorsa, göç dosyasına dokunan son commit'in zamanını da bulur (commit'in committer zamanı; commit'i
// yazan belirler, push zamanı değildir: kapının güvencesi etiketi ekipten birinin koymasıdır).
func (i *Istemci) Oku(ctx context.Context, sahip, depo string, no int, gocMu func(string) bool) (Bilgi, error) {
	k := "/repos/" + url.PathEscape(sahip) + "/" + url.PathEscape(depo)
	var p struct {
		User     kisi    `json:"user"`
		Merged   bool    `json:"merged"`
		MergedBy *kisi   `json:"merged_by"`
		Body     *string `json:"body"`
		Labels   []struct {
			Name string `json:"name"`
		} `json:"labels"`
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := i.al(ctx, fmt.Sprintf("%s/pulls/%d", k, no), &p); err != nil {
		return Bilgi{}, err
	}
	b := Bilgi{BasSHA: p.Head.SHA, PR: etiket.PR{Depo: depo, No: no, Yazar: p.User.Login, Birlesti: p.Merged}}
	if p.MergedBy != nil {
		b.PR.Birlestiren = p.MergedBy.Login
	}
	if p.Body != nil {
		b.Govde = *p.Body
	}
	for _, l := range p.Labels {
		b.PR.Etiketler = append(b.PR.Etiketler, l.Name)
	}

	type olay struct {
		Event string `json:"event"`
		Actor *kisi  `json:"actor"`
		Label *struct {
			Name string `json:"name"`
		} `json:"label"`
		CreatedAt time.Time `json:"created_at"`
	}
	err := sayfali(ctx, i, fmt.Sprintf("%s/issues/%d/events", k, no), func(s []olay) {
		for _, o := range s {
			if (o.Event != etiket.Eklendi && o.Event != etiket.Kaldirildi) || o.Label == nil {
				continue
			}
			yapan := ""
			if o.Actor != nil {
				yapan = o.Actor.Login
			}
			b.PR.Olaylar = append(b.PR.Olaylar, etiket.Olay{Tur: o.Event, Etiket: o.Label.Name, Yapan: yapan, Zaman: o.CreatedAt})
		}
	})
	if err != nil {
		return Bilgi{}, err
	}
	if gocMu == nil {
		return b, nil
	}

	dokunur := func(d []dosya) bool {
		for _, f := range d {
			if gocMu(f.Filename) || (f.PreviousFilename != "" && gocMu(f.PreviousFilename)) {
				return true
			}
		}
		return false
	}
	err = sayfali(ctx, i, fmt.Sprintf("%s/pulls/%d/files", k, no), func(d []dosya) {
		b.PR.Goc = b.PR.Goc || dokunur(d)
	})
	if err != nil || !b.PR.Goc {
		return b, err
	}
	type commit struct {
		SHA    string `json:"sha"`
		Commit struct {
			Committer struct {
				Date time.Time `json:"date"`
			} `json:"committer"`
		} `json:"commit"`
	}
	var commitler []commit
	if err := sayfali(ctx, i, fmt.Sprintf("%s/pulls/%d/commits", k, no), func(c []commit) { commitler = append(commitler, c...) }); err != nil {
		return Bilgi{}, err
	}
	for j := len(commitler) - 1; j >= 0; j-- {
		var c struct {
			Files []dosya `json:"files"`
		}
		if err := i.al(ctx, k+"/commits/"+url.PathEscape(commitler[j].SHA), &c); err != nil {
			return Bilgi{}, err
		}
		if dokunur(c.Files) {
			b.PR.GocSonCommit = commitler[j].Commit.Committer.Date
			break
		}
	}
	return b, nil
}
