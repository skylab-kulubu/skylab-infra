package docker

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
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

// sunucu yalnız GET kabul eden sahte Docker'dır.
func sunucu(t *testing.T, yanitlar map[string]string) *Istemci {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		y, var_ := yanitlar[r.URL.Path]
		if r.Method != http.MethodGet || !var_ {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, y)
	}))
	t.Cleanup(s.Close)
	return &Istemci{Taban: s.URL}
}

func TestKosanKap(t *testing.T) {
	const pg = `{"Id":"k1","Names":["/pg-uretim-abc.1.xyz"]}`
	for ad, d := range map[string]struct{ liste, kimlik string }{
		"tek":                {`[` + pg + `,{"Id":"k2","Names":["/baska-pg-uretim-abc"]}]`, "k1"},
		"yok":                {`[]`, ""},
		"iki":                {`[` + pg + `,{"Id":"k3","Names":["/pg-uretim-abc.1.eski"]}]`, ""},
		"süzgeçten geçen ad": {`[{"Id":"k2","Names":["/baska-pg-uretim-abc"]}]`, ""},
	} {
		id, err := sunucu(t, map[string]string{"/containers/json": d.liste}).KosanKap(t.Context(), "pg-uretim-")
		if id != d.kimlik || (err == nil) != (d.kimlik != "") {
			t.Errorf("%s: %q %v", ad, id, err)
		}
	}
}

func TestYasayanKap(t *testing.T) {
	for liste, bek := range map[string]bool{
		`[]`: false,
		`[{"Id":"k1","Names":["/skylab-goc-urun"]}]`:                                            true,
		`[{"Id":"k1","Names":["/baska-skylab-goc-urun"]}]`:                                      false,
		`[{"Id":"k1","Names":["/skylab-goc-urun"]},{"Id":"k2","Names":["/skylab-goc-urun-2"]}]`: true,
	} {
		if v, err := sunucu(t, map[string]string{"/containers/json": liste}).YasayanKap(t.Context(), "skylab-goc-urun"); err != nil || v != bek {
			t.Errorf("%s: %v %v", liste, v, err)
		}
	}
	if _, err := sunucu(t, nil).YasayanKap(t.Context(), "skylab-goc-urun"); err == nil {
		t.Error("okunamayan kap listesi yok sayıldı")
	}
}

func TestOrtamdaMi(t *testing.T) {
	for ortam, bek := range map[string]bool{
		`["A=1","GOC=apply"]`:          true,
		`["GOC=off"]`:                  false,
		`["GOC="]`:                     false,
		`["A=1"]`:                      false,
		`null`:                         false,
		`["GOC=apply","GOC=off"]`:      false,
		`["XGOC=apply","GOC_2=apply"]`: false,
	} {
		i := sunucu(t, map[string]string{"/services/s": `{"Spec":{"TaskTemplate":{"ContainerSpec":{"Env":` + ortam + `}}}}`})
		if v, err := i.OrtamdaMi(t.Context(), "s", "GOC", "apply", false); err != nil || v != bek {
			t.Errorf("%s: %v %v", ortam, v, err)
		}
		// Yazılı değilken geçerli değeri istenen olan üründe yalnız başka bir değer yazılıysa tutmaz.
		if v, err := i.OrtamdaMi(t.Context(), "s", "GOC", "apply", true); err != nil || v == strings.Contains(ortam, `"GOC=off"`) {
			t.Errorf("%s, yokken: %v %v", ortam, v, err)
		}
	}
	if _, err := sunucu(t, map[string]string{"/services/s": `{}`}).OrtamdaMi(t.Context(), "s", "GOC", "apply", true); err == nil {
		t.Error("okunamayan servis tanımı")
	}
}

func TestSaglikPayi(t *testing.T) {
	gorev := `[{"Status":{}},{"Status":{"ContainerStatus":{"ContainerID":"k1"}}}]`
	for saglik, bek := range map[string]time.Duration{
		`{"Test":["CMD","x"],"Interval":10000000000,"StartPeriod":60000000000,"Retries":3}`: 90 * time.Second,
		`{"Test":["CMD","x"]}`:          90 * time.Second,
		`{"Test":["NONE"],"Retries":3}`: 0,
		`null`:                          0,
	} {
		i := sunucu(t, map[string]string{"/tasks": gorev, "/containers/k1/json": `{"Config":{"Healthcheck":` + saglik + `}}`})
		if p, err := i.SaglikPayi(t.Context(), "s"); err != nil || p != bek {
			t.Errorf("%s: %s %v", saglik, p, err)
		}
	}
	if _, err := sunucu(t, map[string]string{"/tasks": gorev}).SaglikPayi(t.Context(), "s"); err == nil {
		t.Error("koşan kap yokken pay okundu")
	}
}

func TestGorevKabi(t *testing.T) {
	const gorev = `[{"Status":{}},{"Status":{"ContainerStatus":{"ContainerID":"eski"}}},{"Status":{"ContainerStatus":{"ContainerID":"k1"}}}]`
	const eski = `{"State":{"Running":false},"Config":{"Env":["ADRES=eski"]}}`
	k, err := sunucu(t, map[string]string{"/tasks": gorev, "/containers/eski/json": eski,
		"/containers/k1/json": `{"State":{"Running":true},"Config":{"Env":["XADRES=a","ADRES=b=c"]},"Mounts":[{"Type":"bind","Source":"/k","Destination":"/h","RW":false}]}`}).
		GorevKabi(t.Context(), "s", "ADRES")
	if err != nil || k.ID != "k1" || k.Deger != "b=c" || !slices.Equal(k.Baglar, []Bag{{"bind", "/k", "/h"}}) {
		t.Fatalf("%+v %v", k, err)
	}
	for ad, y := range map[string]map[string]string{
		"görev listesi yok": {},
		"koşan kap yok":     {"/tasks": gorev, "/containers/eski/json": eski},
		"değişken yok":      {"/tasks": gorev, "/containers/k1/json": `{"State":{"Running":true},"Config":{"Env":["XADRES=gizli"]}}`},
	} {
		if k, err := sunucu(t, y).GorevKabi(t.Context(), "s", "ADRES"); err == nil || strings.Contains(err.Error(), "gizli") {
			t.Errorf("%s: %+v %v", ad, k, err)
		}
	}
}

func TestKapDurumu(t *testing.T) {
	bas := time.Date(2026, 12, 28, 10, 0, 0, 5, time.UTC)
	for ad, d := range map[string]struct {
		yanit                  string
		bek                    KapDurumu
		var_, basladi, kosuyor bool
	}{
		"yok":     {},
		"koşuyor": {`{"Name":"/goc","State":{"Status":"running","StartedAt":"2026-12-28T10:00:00.000000005Z"},"Config":{"Env":["X=gizli"]}}`, KapDurumu{"running", bas, 0}, true, true, true},
		"bitti":   {`{"Name":"/goc","State":{"Status":"exited","ExitCode":3,"StartedAt":"2026-12-28T10:00:00.000000005Z"}}`, KapDurumu{"exited", bas, 3}, true, true, false},
		"hiç başlamadı": {`{"Name":"/goc","State":{"Status":"created","ExitCode":127,"StartedAt":"0001-01-01T00:00:00Z"}}`,
			KapDurumu{"created", time.Time{}, 127}, true, false, false},
		"siliniyor": {`{"Name":"/goc","State":{"Status":"removing","StartedAt":"2026-12-28T10:00:00.000000005Z"}}`, KapDurumu{"removing", bas, 0}, true, true, true},
	} {
		y := map[string]string{}
		if d.yanit != "" {
			y["/containers/goc/json"] = d.yanit
		}
		k, err := sunucu(t, y).KapDurumu(t.Context(), "goc")
		if err != nil || k != d.bek || k.Var() != d.var_ || k.Basladi() != d.basladi || k.Kosuyor() != d.kosuyor {
			t.Errorf("%s: %+v %v", ad, k, err)
		}
	}
	for _, y := range []string{`{}`, `{"Name":"/baska","State":{"Status":"running"}}`, `x`} {
		if k, err := sunucu(t, map[string]string{"/containers/goc/json": y}).KapDurumu(t.Context(), "goc"); err == nil {
			t.Errorf("%s: %+v", y, k)
		}
	}
}

func TestKokDizin(t *testing.T) {
	if k, err := sunucu(t, map[string]string{"/info": `{"DockerRootDir":"/var/lib/docker"}`}).KokDizin(t.Context()); err != nil || k != "/var/lib/docker" {
		t.Fatal(k, err)
	}
	if _, err := sunucu(t, map[string]string{"/info": `{}`}).KokDizin(t.Context()); err == nil {
		t.Fatal("kök dizinsiz yanıt kabul edildi")
	}
}
