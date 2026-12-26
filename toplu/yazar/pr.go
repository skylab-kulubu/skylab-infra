package yazar

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
)

const (
	// Production dal koruması yalnız GitHub Actions'ın yazdığı bu işi kabul eder.
	gateIsi      = "checks"
	gateYazan    = 15368
	enCokIs      = 100
	toparlanma   = time.Minute
	sonDenetim   = 2 * time.Minute
	okumaAraligi = 3 * time.Second
	okumaSayisi  = 5
)

// Yazar yalnız kendi açtığı dalları siler ve yalnız onların PR'larını kapatır.
var yayinDali = regexp.MustCompile(`^release/toplu-[1-9][0-9]*-[1-9][0-9]*-[12]$`)

type gitCommit struct {
	SHA  string `json:"sha"`
	Agac struct {
		SHA string `json:"sha"`
	} `json:"tree"`
	Ebeveynler []struct {
		SHA string `json:"sha"`
	} `json:"parents"`
	Mesaj string `json:"message"`
}

// commit birden fazla ebeveyni olan ya da hiç olmayan commit'i ebeveynsiz döndürür. Akış ebeveyni production ucuyla
// karşılaştırdığı için böyle bir commit kabul edilmez.
func (c gitCommit) commit() akis.Commit {
	k := akis.Commit{SHA: c.SHA, Agac: c.Agac.SHA}
	if len(c.Ebeveynler) == 1 {
		k.Ebeveyn = c.Ebeveynler[0].SHA
	}
	k.Konu, _, _ = strings.Cut(c.Mesaj, "\n")
	return k
}

type dalUcu struct {
	Dal  string      `json:"ref"`
	SHA  string      `json:"sha"`
	Depo github.Depo `json:"repo"`
}

type prYaniti struct {
	No          int    `json:"number"`
	Durum       string `json:"state"`
	Taslak      bool   `json:"draft"`
	Birlesti    bool   `json:"merged"`
	Birlesen    string `json:"merge_commit_sha"`
	Baslik      string `json:"title"`
	Birlestirme string `json:"mergeable_state"`
	Bas         dalUcu `json:"head"`
	Taban       dalUcu `json:"base"`
}

func (y *Yazar) prOku(ctx context.Context, no int) (prYaniti, error) {
	var p prYaniti
	if err := y.urun.cagir(ctx, http.MethodGet, fmt.Sprintf("/pulls/%d", no), nil, http.StatusOK, &p); err != nil {
		return p, err
	}
	if p.No != no || p.Bas.Depo.TamAd != y.urun.depo || p.Taban.Depo.TamAd != y.urun.depo ||
		p.Taban.Dal != politika.OrtamProduction || !yayinDali.MatchString(p.Bas.Dal) {
		return p, errors.New("PR bu yayının PR'ı değil")
	}
	return p, nil
}

func (y *Yazar) commitOku(ctx context.Context, sha string) (akis.Commit, error) {
	var c gitCommit
	if err := y.urun.cagir(ctx, http.MethodGet, "/git/commits/"+sha, nil, http.StatusOK, &c); err != nil {
		return akis.Commit{}, err
	}
	if c.SHA != sha {
		return akis.Commit{}, errors.New("başka bir commit okundu")
	}
	return c.commit(), nil
}

// PRAc main'de test edilen ağacı production ucunun üstüne tek commit olarak koyar ve PR açar. Açamazsa dalı siler:
// dal gidince, yanıtı kaybolmuş bir istekle açılan PR da kapanır.
func (y *Yazar) PRAc(ctx context.Context, i akis.PRIstegi) (int, error) {
	if !yayinDali.MatchString(i.Dal) {
		return 0, errors.New("yayın dalının adı geçersiz")
	}
	var c gitCommit
	err := y.urun.cagir(ctx, http.MethodPost, "/git/commits",
		map[string]any{"message": i.Baslik, "tree": i.Agac, "parents": []string{i.Ebeveyn}}, http.StatusCreated, &c)
	if err != nil {
		return 0, fmt.Errorf("yayın commit'i oluşturulamadı: %w", err)
	}
	err = y.urun.cagir(ctx, http.MethodPost, "/git/refs", map[string]any{"ref": "refs/heads/" + i.Dal, "sha": c.SHA}, http.StatusCreated, nil)
	if err != nil {
		y.dalSil(ctx, i.Dal)
		return 0, fmt.Errorf("yayın dalı açılamadı: %w", err)
	}
	var p prYaniti
	err = y.urun.cagir(ctx, http.MethodPost, "/pulls", map[string]any{"title": i.Baslik, "body": i.Govde, "head": i.Dal,
		"base": politika.OrtamProduction, "maintainer_can_modify": false}, http.StatusCreated, &p)
	if err != nil { // PR açılmış, yalnız yanıtı kaybolmuş olabilir.
		p = prYaniti{}
		var liste []prYaniti
		q := url.Values{"state": {"open"}, "base": {politika.OrtamProduction}, "head": {politika.Sahip + ":" + i.Dal}}
		if y.Uyu(ctx, okumaAraligi) == nil && y.urun.cagir(ctx, http.MethodGet, "/pulls?"+q.Encode(), nil, http.StatusOK, &liste) == nil && len(liste) == 1 {
			p = liste[0]
		}
	}
	if p.No <= 0 || p.Bas.Dal != i.Dal || p.Bas.SHA != c.SHA {
		y.dalSil(ctx, i.Dal)
		return 0, errors.New("yayın PR'ı açılamadı")
	}
	return p.No, nil
}

// PRDurumu PR'ı, denetimlerini ve dayandığı production durumunu okur. Commit durumları (status) ayrıca okunmaz: biri
// bile geçmemişse GitHub birleştirilebilirliği "clean" yapmaz.
func (y *Yazar) PRDurumu(ctx context.Context, no int) (akis.YayinPR, error) {
	p, err := y.prOku(ctx, no)
	if err != nil {
		return akis.YayinPR{}, err
	}
	pr := akis.YayinPR{No: p.No, Baslik: p.Baslik, BasSHA: p.Bas.SHA, Taban: p.Taban.Dal,
		Acik: p.Durum == "open" && !p.Birlesti, Birlestirme: p.Birlestirme}
	if p.Taslak {
		pr.Birlestirme = "draft"
	}
	if pr.Aday, err = y.commitOku(ctx, p.Bas.SHA); err != nil {
		return akis.YayinPR{}, err
	}
	if pr.Kontroller, pr.Gate, err = y.denetimler(ctx, p.Bas.SHA); err != nil {
		return akis.YayinPR{}, err
	}
	var d struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := y.urun.cagir(ctx, http.MethodGet, "/branches/"+politika.OrtamProduction, nil, http.StatusOK, &d); err != nil {
		return akis.YayinPR{}, err
	}
	pr.Production = d.Commit.SHA
	if pr.Ozet, err = y.Ozet(ctx, "ghcr.io/"+y.urun.depo, politika.OrtamProduction); err != nil {
		return akis.YayinPR{}, errors.New("production etiketi okunamadı")
	}
	return pr, nil
}

func (y *Yazar) denetimler(ctx context.Context, sha string) (hepsi, gate string, err error) {
	var l struct {
		Toplam int `json:"total_count"`
		Isler  []struct {
			Ad       string `json:"name"`
			SHA      string `json:"head_sha"`
			Durum    string `json:"status"`
			Sonuc    string `json:"conclusion"`
			Uygulama struct {
				ID int64 `json:"id"`
			} `json:"app"`
		} `json:"check_runs"`
	}
	yol := fmt.Sprintf("/commits/%s/check-runs?filter=latest&per_page=%d", sha, enCokIs)
	if err := y.urun.cagir(ctx, http.MethodGet, yol, nil, http.StatusOK, &l); err != nil {
		return "", "", err
	}
	if l.Toplam != len(l.Isler) {
		return "", "", errors.New("denetim listesi eksik")
	}
	hepsi = "pending"
	for i, is := range l.Isler {
		if is.SHA != sha || is.Ad == "" {
			return "", "", errors.New("denetim başka bir commit'e ait")
		}
		s := "failure"
		switch {
		case is.Durum != "completed":
			s = "pending"
		case is.Sonuc == "success" || is.Sonuc == "skipped" || is.Sonuc == "neutral":
			s = "success"
		}
		if i == 0 {
			hepsi = s
		}
		hepsi = kotusu(hepsi, s)
		if is.Ad == gateIsi && is.Uygulama.ID == gateYazan {
			if s == "success" { // Dal koruması atlanan işi de geçmiş sayar, burada gerçekten koşmuş olmalı.
				s = is.Sonuc
			}
			if gate == "" {
				gate = s
			}
			gate = kotusu(gate, s)
		}
	}
	return hepsi, gate, nil
}

func kotusu(a, b string) string {
	for _, s := range []string{"failure", "skipped", "neutral", "pending"} {
		if a == s || b == s {
			return s
		}
	}
	return "success"
}

// Birlestir isteği gönderdikten sonra koşu iptal edilse bile sonucu öğrenmeye çalışır.
func (y *Yazar) Birlestir(ctx context.Context, no int, basSHA, baslik, govde string) (akis.Commit, error) {
	if ctx.Err() != nil {
		return akis.Commit{}, akis.ErrBirlesmedi
	}
	ctx, iptal := context.WithTimeout(context.WithoutCancel(ctx), sonDenetim)
	defer iptal()
	var b struct {
		SHA      string `json:"sha"`
		Birlesti bool   `json:"merged"`
	}
	err := y.urun.cagir(ctx, http.MethodPut, fmt.Sprintf("/pulls/%d/merge", no),
		map[string]any{"merge_method": "squash", "sha": basSHA, "commit_title": baslik, "commit_message": govde}, http.StatusOK, &b)
	var kod httpKodu
	if errors.Is(err, errGonderilmedi) || errors.As(err, &kod) && kod >= 400 && kod < 500 {
		return akis.Commit{}, akis.ErrBirlesmedi
	}
	if err != nil || !b.Birlesti {
		if b.SHA, err = y.birlesen(ctx, no, basSHA); err != nil {
			return akis.Commit{}, err
		}
	}
	for i := 0; ; i++ {
		c, err := y.commitOku(ctx, b.SHA)
		if err == nil || i == okumaSayisi || y.Uyu(ctx, okumaAraligi) != nil {
			return c, err
		}
	}
}

// birlesen yanıtı belirsiz birleştirmenin sonucunu PR'dan okur. PR birkaç okumada birleşmiş görünmezse kapatır:
// kapalı PR artık birleşemez, sonuç kesinleşir.
func (y *Yazar) birlesen(ctx context.Context, no int, basSHA string) (string, error) {
	for i := 0; i <= okumaSayisi; i++ {
		p, err := y.prOku(ctx, no)
		if err == nil && p.Bas.SHA != basSHA {
			return "", errors.New("yayın PR'ının ucu değişti")
		}
		if err == nil && p.Birlesti {
			return p.Birlesen, nil
		}
		if err == nil && p.Durum == "closed" {
			return "", akis.ErrBirlesmedi
		}
		if i == okumaSayisi-1 {
			_ = y.kapat(ctx, no)
		}
		if y.Uyu(ctx, okumaAraligi) != nil {
			break
		}
	}
	return "", errors.New("birleştirmenin sonucu okunamadı")
}

func (y *Yazar) kapat(ctx context.Context, no int) error {
	return y.urun.cagir(ctx, http.MethodPatch, fmt.Sprintf("/pulls/%d", no), map[string]any{"state": "closed"}, http.StatusOK, nil)
}

func (y *Yazar) Temizle(ctx context.Context, no int) error {
	p, err := y.prOku(ctx, no)
	if err != nil {
		return err
	}
	if p.Durum == "open" {
		if err := y.kapat(ctx, no); err != nil {
			return err
		}
	}
	return y.dalSil(ctx, p.Bas.Dal)
}

func (y *Yazar) dalSil(ctx context.Context, dal string) error {
	ctx, iptal := context.WithTimeout(context.WithoutCancel(ctx), toparlanma)
	defer iptal()
	return y.urun.cagir(ctx, http.MethodDelete, "/git/refs/heads/"+dal, nil, http.StatusNoContent, nil)
}
