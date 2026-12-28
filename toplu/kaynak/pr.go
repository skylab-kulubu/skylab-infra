package kaynak

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/etiket"
	"github.com/skylab-kulubu/skylab-infra/toplu/ghpr"
	"github.com/skylab-kulubu/skylab-infra/toplu/hazirlik"
	"github.com/skylab-kulubu/skylab-infra/toplu/kapi"
)

// ghpr.Oku etiketler ve göç yolları için sayfalama yapar fakat birleşme
// SHA'sını ve toplam dosya sayısını döndürmez. Aynı yanıtı burada da
// denetleyerek iki ayrı okumadan farklı PR durumları birleştirmeyiz.
type prOkumasi struct {
	o        *okuma
	c        *hazirlik.Commit
	beklenen int
	dosyalar map[string]bool
	kapi     kapi.Kapi // Son isteğin ait olduğu denetim.
}

func (o *okuma) pr(ctx context.Context, c *hazirlik.Commit) error {
	if c.No < 1 {
		return kapi.Kapsam.Hata(errors.New("main commit'inde PR numarası yok"))
	}
	p := &prOkumasi{o: o, c: c, dosyalar: map[string]bool{}, kapi: kapi.Kapsam}
	i := ghpr.Istemci{HTTP: &http.Client{Transport: p}}
	b, err := i.Oku(ctx, politika.Sahip, o.urun.Ad, c.No, hazirlik.GocMu)
	if err != nil || p.beklenen != len(p.dosyalar) || c.BirlesmeSHA != c.SHA {
		if p.kapi == kapi.Goc && o.urun.Goc == nil {
			return p.kapi.Hata(hazirlik.GocsuzUrun(fmt.Sprintf("#%d göç dosyası değiştiriyor", c.No)))
		}
		if p.kapi == kapi.Goc {
			return p.kapi.Hata(kapi.Acik(fmt.Sprintf("#%d göç dosyası değiştiriyor ama göçün son commit'i okunamadı. İş akışı yeniden başlatılır.", c.No), err))
		}
		return p.kapi.Hata(fmt.Errorf("#%d için birleşme, etiketler veya dosya listesi doğrulanamadı", c.No))
	}
	c.Bilgi = b
	return nil
}

func (p *prOkumasi) RoundTrip(req *http.Request) (*http.Response, error) {
	pr := fmt.Sprintf("%s/pulls/%d", p.o.depoYolu(), p.c.No)
	olaylar := fmt.Sprintf("%s/issues/%d/events", p.o.depoYolu(), p.c.No)
	yol := req.URL.Path
	p.kapi = kapi.Kapsam
	if yol == olaylar {
		p.kapi = kapi.Etiket
	}
	if yol != pr && yol != pr+"/files" && yol != olaylar {
		// ghpr ancak göç bulursa PR'ın commit'lerini ve onların dosyalarını ister. Göçsüz ürün göç kabul etmez.
		p.kapi = kapi.Goc
		commit, var_ := strings.CutPrefix(yol, p.o.depoYolu()+"/commits/")
		if p.o.urun.Goc == nil || yol != pr+"/commits" && !(var_ && gecerliSHA(commit)) {
			return nil, errors.New("göçsüz üründe ek PR okuması yapılamaz")
		}
	}
	b, err := p.o.getir(req)
	if err != nil {
		return nil, err
	}
	switch yol {
	case pr:
		var meta struct {
			No       int    `json:"number"`
			Birlesme string `json:"merge_commit_sha"`
			Taban    struct {
				Depo github.Depo `json:"repo"`
			} `json:"base"`
			DosyaSayisi int `json:"changed_files"`
			Etiketler   []struct {
				Ad string `json:"name"`
			} `json:"labels"`
			Govde json.RawMessage `json:"body"`
		}
		if json.Unmarshal(b, &meta) != nil || meta.No != p.c.No || meta.Taban.Depo.TamAd != p.o.urun.Depo() || meta.Birlesme != p.c.SHA ||
			meta.DosyaSayisi <= 0 || meta.DosyaSayisi >= 3000 || meta.Etiketler == nil || len(meta.Govde) == 0 {
			return nil, errors.New("PR bilgisi eksik veya farklı")
		}
		for _, e := range meta.Etiketler {
			if e.Ad == "" {
				return nil, errors.New("PR etiketi eksik")
			}
		}
		p.c.BirlesmeSHA = meta.Birlesme
		p.beklenen = meta.DosyaSayisi
	case pr + "/files":
		var ds []struct {
			Ad     string `json:"filename"`
			EskiAd string `json:"previous_filename"`
			Durum  string `json:"status"`
		}
		if json.Unmarshal(b, &ds) != nil || ds == nil || len(ds) > sayfaBoyu {
			return nil, errors.New("PR dosya listesi geçersiz")
		}
		for _, d := range ds {
			if d.Ad == "" || p.dosyalar[d.Ad] || d.Durum == "" || d.Durum == "renamed" && d.EskiAd == "" {
				return nil, errors.New("PR dosya adı eksik veya yineleniyor")
			}
			p.dosyalar[d.Ad] = true
		}
	case olaylar:
		var es []struct {
			Tur    string `json:"event"`
			Etiket struct {
				Ad string `json:"name"`
			} `json:"label"`
			Yapan github.Kisi `json:"actor"`
			Zaman time.Time   `json:"created_at"`
		}
		if json.Unmarshal(b, &es) != nil || es == nil || len(es) > sayfaBoyu {
			return nil, errors.New("PR olay listesi geçersiz")
		}
		for _, e := range es {
			if e.Tur == "" || (e.Tur == etiket.Eklendi || e.Tur == etiket.Kaldirildi) &&
				(e.Etiket.Ad == "" || e.Yapan.Login == "" || e.Zaman.IsZero()) {
				return nil, errors.New("PR olayı eksik")
			}
		}
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(b))}, nil
}
