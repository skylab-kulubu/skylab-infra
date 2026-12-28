package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

// IssueIzinleri yalnız gece farkının issue'larını yazan token'ın izinleridir. Token ayrıdır: App'e bu izin verilmemişse
// yalnız issue yazımı düşer, yayınların token'ı etkilenmez.
func IssueIzinleri() Izinler {
	return Izinler{"issues": "write", "metadata": "read"}
}

// AcikIssuelar ajanın hesabının açtığı açık issue'lardır (başlık → numara). Depo herkese açık: aynı başlıkla başkasının
// açtığı issue sayılmaz.
func (i *Istemci) AcikIssuelar(ctx context.Context) (map[string]int64, error) {
	var l []struct {
		Number int64  `json:"number"`
		Title  string `json:"title"`
		User   struct {
			Login string `json:"login"`
		} `json:"user"`
		PullRequest any `json:"pull_request"`
	}
	if err := i.al(ctx, i.depoYolu()+"/issues?state=open&per_page=100&creator="+url.QueryEscape(politika.AjanBot), &l); err != nil {
		return nil, err
	}
	acik := map[string]int64{}
	for _, x := range l {
		if x.User.Login == politika.AjanBot && x.PullRequest == nil {
			acik[x.Title] = x.Number
		}
	}
	return acik, nil
}

// IssueYaz issue'nun metnini yazar; no 0 ise yeni issue açar. Her satır izinli biçimde olmalı, olmayan gizlenir.
func (i *Istemci) IssueYaz(ctx context.Context, no int64, baslik string, satirlar []string) error {
	if baslik == "" || rapor.Temiz(baslik) != nil {
		return errors.New("issue başlığı izinli biçimde değil")
	}
	l := make([]string, len(satirlar))
	for n, s := range satirlar {
		if l[n] = s; rapor.Temiz(s) != nil {
			l[n] = rapor.GizliIleti
		}
	}
	govde := map[string]any{"title": baslik, "body": strings.Join(l, "\n")}
	if no == 0 {
		return i.yaz(ctx, i.depoYolu()+"/issues", govde)
	}
	return i.gonder(ctx, http.MethodPatch, fmt.Sprintf("%s/issues/%d", i.depoYolu(), no), govde, http.StatusOK)
}

// IssueKapat issue'yu tamamlandı diye kapatır.
func (i *Istemci) IssueKapat(ctx context.Context, no int64) error {
	return i.gonder(ctx, http.MethodPatch, fmt.Sprintf("%s/issues/%d", i.depoYolu(), no),
		map[string]any{"state": "closed", "state_reason": "completed"}, http.StatusOK)
}
