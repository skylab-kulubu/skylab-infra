package ghcr

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOzet(t *testing.T) {
	ozet := "sha256:" + strings.Repeat("a", 64)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			if r.URL.Query().Get("scope") != "repository:skylab-kulubu/x:pull" {
				w.WriteHeader(http.StatusBadRequest)
			}
			_, _ = w.Write([]byte(`{"token":"t"}`))
			return
		}
		if r.Method != http.MethodHead || r.Header.Get("Authorization") != "Bearer t" || !strings.Contains(r.Header.Get("Accept"), "image.index") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/bozuk") {
			w.Header().Set("Docker-Content-Digest", "sha256:kisa")
			return
		}
		w.Header().Set("Docker-Content-Digest", ozet)
	}))
	defer s.Close()
	i := &Istemci{Taban: s.URL}
	if o, err := i.Ozet(context.Background(), "ghcr.io/skylab-kulubu/x", "production"); err != nil || o != ozet {
		t.Fatalf("%q %v", o, err)
	}
	if _, err := i.Ozet(context.Background(), "ghcr.io/skylab-kulubu/x", "bozuk"); err == nil {
		t.Fatal("biçimsiz özet kabul edildi")
	}
	if _, err := i.Ozet(context.Background(), "docker.io/x", "production"); err == nil {
		t.Fatal("GHCR dışı imaj")
	}
}
