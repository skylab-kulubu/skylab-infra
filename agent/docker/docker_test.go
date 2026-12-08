package docker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestDokployPortuVeOzetler(t *testing.T) {
	yazim := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			yazim++
		}
		switch r.URL.Path {
		case "/services/dokploy":
			_, _ = w.Write([]byte(`{"Endpoint":{"Ports":[{"TargetPort":22,"PublishedPort":2222},{"TargetPort":3000,"PublishedPort":3001}]}}`))
		case "/tasks":
			_, _ = w.Write([]byte(`[{"Status":{"ContainerStatus":{"ContainerID":"k1"}}},{"Status":{}}]`))
		case "/containers/k1/json":
			_, _ = w.Write([]byte(`{"Image":"sha256:y","State":{}}`))
		case "/images/sha256:y/json":
			_, _ = w.Write([]byte(`{"RepoDigests":["ghcr.io/o/baska@sha256:1","ghcr.io/o/x@sha256:2"]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	i := &Istemci{Taban: s.URL}
	if p := i.DokployPortu(context.Background()); p != 3001 {
		t.Fatalf("port %d", p)
	}
	g, err := i.KosanGorevler(context.Background(), "x", "ghcr.io/o/x")
	if err != nil || len(g) != 2 || g[0].Ozet != "sha256:2" || g[0].Saglik != "yok" || g[1].Saglik != "kap-yok" {
		t.Fatalf("%+v %v", g, err)
	}
	if o := Ozetler(g); !slices.Equal(o, []string{"sha256:2", "özetsiz"}) {
		t.Fatalf("%v", o)
	}
	if _, err := i.Servis(context.Background(), "yok"); err != ErrYok {
		t.Fatalf("olmayan servis: %v", err)
	}
	if yazim != 0 {
		t.Fatal("Docker'a yazım")
	}
}
