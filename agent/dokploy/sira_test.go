package dokploy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Yanıtlar Dokploy v0.31.12'nin kaynağındaki biçimdedir (deployment.queueList).
func TestSiraOku(t *testing.T) {
	is := func(uygulama, durum string) string {
		return `{"id":"job-1","name":"deployments","data":{"applicationId":"` + uygulama + `","titleLog":"yayın","type":"deploy","applicationType":"application","server":false},"timestamp":1,"state":"` + durum + `","servicePath":{"href":"/x","label":"y"}}`
	}
	compose := `{"id":"job-2","name":"deployments","data":{"composeId":"c1","applicationType":"compose"},"timestamp":2,"processedOn":3,"state":"active","servicePath":{"href":"/x","label":"y"}}`
	for ad, tc := range map[string]struct {
		kod   int
		govde string
		bek   Sira
		hata  bool
	}{
		"boş":                     {200, `[]`, Sira{}, false},
		"bizimki sırada":          {200, `[` + is("a1", "waiting") + `,` + compose + `]`, Sira{Bekleyen: true, Toplam: 2}, false},
		"bizimki koşuyor":         {200, `[` + is("a1", "active") + `,` + is("a2", "waiting") + `]`, Sira{Calisan: true, Toplam: 2}, false},
		"yalnız başkası":          {200, `[` + is("a2", "active") + `]`, Sira{Toplam: 1}, false},
		"bilinmeyen durum":        {200, `[` + is("a1", "delayed") + `]`, Sira{}, true},
		"liste değil":             {200, `null`, Sira{}, true},
		"uç bu sürümde yok":       {404, ``, Sira{}, true},
		"anahtarın yetkisi eksik": {403, ``, Sira{}, true},
	} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/api/deployment.queueList" {
				t.Errorf("%s %s", r.Method, r.URL.Path)
			}
			w.WriteHeader(tc.kod)
			_, _ = w.Write([]byte(tc.govde))
		}))
		i := &Istemci{Taban: s.URL, Anahtar: func(context.Context, bool) (string, error) { return "anahtar", nil }}
		g, err := i.SiraOku(t.Context(), "a1")
		if g != tc.bek || (err != nil) != tc.hata {
			t.Errorf("%s: %+v %v", ad, g, err)
		}
		s.Close()
	}
}

func TestSiradanCikar(t *testing.T) {
	var gelen []string
	s := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gelen = append(gelen, r.Method+" "+r.URL.Path+" "+string(b))
	}))
	defer s.Close()
	i := &Istemci{Taban: s.URL, Anahtar: func(context.Context, bool) (string, error) { return "anahtar", nil }}
	if i.SiradanCikar(t.Context(), "a/b") == nil {
		t.Error("geçersiz kimlik kabul edildi")
	}
	if err := i.SiradanCikar(t.Context(), "a1"); err != nil || len(gelen) != 1 ||
		gelen[0] != `POST /api/application.cleanQueues {"applicationId":"a1"}` {
		t.Fatalf("%v %v", err, gelen)
	}
}
