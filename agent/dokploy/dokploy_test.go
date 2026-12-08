package dokploy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUygulamaKimligiVeOkuma(t *testing.T) {
	var proje any
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("yalnız GET: %s", r.Method)
		}
		if r.Header.Get("x-api-key") != "anahtar-gizli" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/project.all":
			_ = json.NewEncoder(w).Encode(proje)
		case "/api/application.one":
			_, _ = w.Write([]byte(`{"applicationId":"a1","appName":"x","dockerImage":"ghcr.io/o/x@sha256:1","sourceType":"docker","username":"","registryUrl":null,"registryId":"r1","env":"SIR=deger"}`))
		case "/api/deployment.all":
			_, _ = w.Write([]byte(`[{"status":"done","createdAt":"2026-12-01T00:00:00.000Z"},{"status":"running","createdAt":"2026-12-08T00:00:00.000Z"}]`))
		}
	}))
	defer s.Close()
	i := &Istemci{Taban: s.URL, Anahtar: func(context.Context, bool) (string, error) { return "anahtar-gizli", nil }}
	ctx := context.Background()
	// Eski biçim (projeler → uygulamalar) ve yeni biçim (projeler → ortamlar → uygulamalar).
	for _, p := range []string{
		`[{"name":"p","applications":[{"applicationId":"a1","appName":"x"}]}]`,
		`[{"name":"p","environments":[{"applications":[{"applicationId":"a1","appName":"x"},{"applicationId":"a2","appName":"y"}]}]}]`,
	} {
		_ = json.Unmarshal([]byte(p), &proje)
		i.kimlikler = nil
		if id, err := i.UygulamaKimligi(ctx, "x"); err != nil || id != "a1" {
			t.Fatalf("%s: %q %v", p, id, err)
		}
	}
	i.kimlikler = nil
	_ = json.Unmarshal([]byte(`[{"applications":[{"applicationId":"a1","appName":"x"}]},{"applications":[{"applicationId":"a9","appName":"x"}]}]`), &proje)
	if _, err := i.UygulamaKimligi(ctx, "x"); err == nil {
		t.Fatal("iki uygulama aynı adla kabul edildi")
	}
	u, err := i.Uygulama(ctx, "a1")
	if err != nil || u.Kaynak != "docker" || !u.KimlikVar {
		t.Fatalf("%+v %v", u, err)
	}
	if d, ok, err := i.SonDagitim(ctx, "a1"); err != nil || !ok || d.Durum != "running" {
		t.Fatalf("son dağıtım %+v %v %v", d, ok, err)
	}
	// Anahtar döndü: ilk istek 401, ajan anahtarı tazeleyip bir kez yeniden dener.
	tazeleme := 0
	i.Anahtar = func(_ context.Context, taze bool) (string, error) {
		if taze {
			tazeleme++
			return "anahtar-gizli", nil
		}
		return "eski-gizli", nil
	}
	if err := i.Ulasilabilir(ctx); err != nil || tazeleme != 1 {
		t.Fatalf("tazeleme: %v %d", err, tazeleme)
	}
	i.Anahtar = func(context.Context, bool) (string, error) { return "yanlis-gizli", nil }
	if err := i.Ulasilabilir(ctx); err == nil || strings.Contains(err.Error(), "gizli") {
		t.Fatalf("yanlış anahtar: %v", err)
	}
}
