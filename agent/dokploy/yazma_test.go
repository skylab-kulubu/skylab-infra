package dokploy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestYazma(t *testing.T) {
	const imaj = "ghcr.io/skylab-kulubu/skymail-frontend@sha256:"
	ozet := strings.Repeat("d", 64)
	type istek struct {
		yol   string
		govde map[string]any
	}
	var gelen []istek
	kod := http.StatusOK
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s %s", r.Method, r.Header.Get("Content-Type"))
		}
		if r.Header.Get("x-api-key") != "taze-gizli" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var g map[string]any
		if err := json.NewDecoder(r.Body).Decode(&g); err != nil {
			t.Error(err)
		}
		gelen = append(gelen, istek{r.URL.Path, g})
		w.WriteHeader(kod)
		_, _ = w.Write([]byte("GIZLI_DEGER"))
	}))
	defer s.Close()
	i := &Istemci{Taban: s.URL, Anahtar: func(_ context.Context, taze bool) (string, error) {
		if taze {
			return "taze-gizli", nil
		}
		return "eski-gizli", nil
	}}

	// Anahtar gece döndü: reddedilen istek tazelenen anahtarla bir kez yinelenir.
	if err := i.ImajYaz(t.Context(), "app-1", imaj+ozet); err != nil {
		t.Fatal(err)
	}
	if err := i.DagitimIste(t.Context(), "app-1", "yayın 9001"); err != nil {
		t.Fatal(err)
	}
	if len(gelen) != 2 || gelen[0].yol != "/api/application.saveDockerProvider" || gelen[1].yol != "/api/application.deploy" {
		t.Fatalf("istekler %+v", gelen)
	}
	g := gelen[0].govde
	if len(g) != 5 || g["applicationId"] != "app-1" || g["dockerImage"] != imaj+ozet {
		t.Fatalf("imaj gövdesi %+v", g)
	}
	for _, alan := range []string{"username", "password", "registryUrl"} {
		if v, var_ := g[alan]; !var_ || v != nil {
			t.Errorf("%s açıkça boş yazılmadı: %v", alan, v)
		}
	}
	if g := gelen[1].govde; len(g) != 2 || g["applicationId"] != "app-1" || g["title"] != "yayın 9001" {
		t.Fatalf("dağıtım gövdesi %+v", g)
	}

	// Sunucu hatası: istek yinelenmez, yanıt metni hataya girmez.
	kod, gelen = http.StatusInternalServerError, nil
	var h *HTTPHatasi
	if err := i.DagitimIste(t.Context(), "app-1", "yayın 9001"); !errors.As(err, &h) || h.Kod != 500 || strings.Contains(err.Error(), "GIZLI") || len(gelen) != 1 {
		t.Fatalf("%v, %d istek", err, len(gelen))
	}

	// Yalnız kurumun imajı ve yalnız özetle: geçersiz değer Dokploy'a hiç gitmez.
	kod, gelen = http.StatusOK, nil
	for _, kotu := range []string{
		"ghcr.io/skylab-kulubu/skymail-frontend:production", "ghcr.io/baska/skymail-frontend@sha256:" + ozet,
		imaj + ozet[1:], imaj + ozet + "\n", "",
	} {
		if err := i.ImajYaz(t.Context(), "app-1", kotu); err == nil {
			t.Errorf("kabul edildi: %q", kotu)
		}
	}
	if i.ImajYaz(t.Context(), "a/b", imaj+ozet) == nil || i.DagitimIste(t.Context(), "", "x") == nil || i.DagitimIste(t.Context(), "app-1", "") == nil {
		t.Error("geçersiz kimlik ya da başlık kabul edildi")
	}
	if len(gelen) != 0 {
		t.Fatalf("geçersiz değer gönderildi: %+v", gelen)
	}
}

// Yanıt gelmezse istek yinelenmez: işlenip işlenmediği belli değildir, çağıran sonucu geri okur.
func TestYazmaZamanAsimi(t *testing.T) {
	bitti := make(chan struct{})
	var n atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		n.Add(1)
		<-bitti
	}))
	defer s.Close()
	defer close(bitti)
	i := &Istemci{Taban: s.URL, HTTP: &http.Client{Timeout: 50 * time.Millisecond},
		Anahtar: func(context.Context, bool) (string, error) { return "anahtar-gizli", nil }}
	err := i.DagitimIste(t.Context(), "app-1", "yayın 9001")
	var h *HTTPHatasi
	if err == nil || errors.As(err, &h) || strings.Contains(err.Error(), "gizli") || n.Load() != 1 {
		t.Fatalf("%v, %d istek", err, n.Load())
	}
}
