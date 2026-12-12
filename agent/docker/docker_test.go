package docker

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestDokployPortu(t *testing.T) {
	const tcp = `{"Protocol":"tcp","TargetPort":3000,"PublishedPort":3001,"PublishMode":"ingress"}`
	for ad, tc := range map[string]struct {
		kod             int
		servis, portlar string
		beklenen        int
	}{
		"varsayılan port açıkça yayınlanmış": {200, "dokploy", `{"Protocol":"tcp","TargetPort":3000,"PublishedPort":3000,"PublishMode":"host"}`, 3000},
		"farklı port":      {200, "dokploy", tcp, 3001},
		"servis yok":       {404, "dokploy", tcp, 0},
		"okuma reddedildi": {403, "dokploy", tcp, 0},
		"bozuk yanıt":      {200, "dokploy", "{", 0},
		"yanlış servis":    {200, "dokploy-test", tcp, 0},
		"yayın yok":        {200, "dokploy", "", 0},
		"başka hedef":      {200, "dokploy", `{"Protocol":"tcp","TargetPort":8080,"PublishedPort":3000}`, 0},
		"protokol eksik":   {200, "dokploy", `{"TargetPort":3000,"PublishedPort":3001}`, 0},
		"udp":              {200, "dokploy", `{"Protocol":"udp","TargetPort":3000,"PublishedPort":3001}`, 0},
		"sıfır":            {200, "dokploy", `{"Protocol":"tcp","TargetPort":3000,"PublishedPort":0}`, 0},
		"sınır dışında":    {200, "dokploy", `{"Protocol":"tcp","TargetPort":3000,"PublishedPort":65536}`, 0},
		"tekrarlı":         {200, "dokploy", tcp + "," + tcp, 0},
		"çift":             {200, "dokploy", tcp + `,{"Protocol":"tcp","TargetPort":3000,"PublishedPort":3002}`, 0},
	} {
		t.Run(ad, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/services/dokploy" {
					t.Error("beklenmeyen Docker isteği")
				}
				w.WriteHeader(tc.kod)
				fmt.Fprintf(w, `{"Spec":{"Name":%q},"Endpoint":{"Ports":[%s]}}`, tc.servis, tc.portlar)
			}))
			defer s.Close()
			i := &Istemci{Taban: s.URL}
			if p := i.DokployPortu(t.Context()); p != tc.beklenen {
				t.Errorf("port %d, beklenen %d", p, tc.beklenen)
			}
		})
	}
}

func TestDokployPortuVeOzetler(t *testing.T) {
	yazim := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			yazim++
		}
		switch r.URL.Path {
		case "/services/dokploy":
			_, _ = w.Write([]byte(`{"Spec":{"Name":"dokploy"},"Endpoint":{"Ports":[{"Protocol":"tcp","TargetPort":22,"PublishedPort":2222},{"Protocol":"tcp","TargetPort":3000,"PublishedPort":3001}]}}`))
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
