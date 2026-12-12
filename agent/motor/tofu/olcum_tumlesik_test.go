//go:build tumlesik

package tofu

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/dokploy"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/arac"
)

// Ölçüm gerçek OpenTofu ve gerçek Dokploy sağlayıcısıyla, sahte bir Dokploy'a karşı uçtan uca koşar: içe aktarma
// planı alınır, rapor yazılır, Dokploy'a hiçbir yazma isteği gitmez, yönetilmeyen uygulama içe aktarılmaz.
func TestTumlesikDokployOlcumu(t *testing.T) {
	var mu sync.Mutex
	var yazimlar, okumalar []string
	ayrinti := map[string]int{}
	uygulama := map[string]any{
		"applicationId": "app1", "name": "skymail-frontend", "appName": "sky-lab-production-skymail-frontend-abc123",
		"description": nil, "env": "DB_PASSWORD=duz\nAPI_TOKEN=${{vault.kv/x#y}}\nNORMAL=1", "buildArgs": nil,
		"previewCertificateType": "none", "buildSecrets": "TEST_TOKEN=ornek-yapi-degeri",
		"networkSwarm":      []any{map[string]any{"Target": "ornek-ag"}},
		"memoryReservation": nil, "memoryLimit": "268435456", "cpuReservation": nil, "cpuLimit": nil,
		"title": nil, "enabled": nil, "subtitle": nil, "command": nil, "refreshToken": "x", "sourceType": "docker",
		"dockerImage": "ghcr.io/skylab-kulubu/skymail-frontend:production", "registryUrl": "", "username": nil,
		"password": nil, "applicationStatus": "done", "replicas": 1, "autoDeploy": true, "createEnvFile": true,
		"stopGracePeriodSwarm": 30000000000, "ulimitsSwarm": nil, "environmentId": "env1",
		"domains": []any{map[string]any{"domainId": "dom1", "host": "posta.example.org", "https": true, "port": 3000,
			"path": "/", "certificateType": "letsencrypt", "applicationId": "app1", "domainType": "application"}},
		"mounts": []any{},
	}
	gecersiz := maps.Clone(uygulama)
	gecersiz["applicationId"], gecersiz["appName"], gecersiz["environmentId"] = "app3", "sky-lab-sandbox-ornek-abc123", "env2"
	gecersiz["domains"] = []any{}
	delete(gecersiz, "previewCertificateType")
	dk := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("x-api-key") != "gercek-anahtar" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodGet {
			yazimlar = append(yazimlar, r.Method+" "+r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		okumalar = append(okumalar, r.URL.Path)
		yaz := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch r.URL.Path {
		case "/api/project.all":
			// Dokploy v0.30.7 biçimi: yalnız kimlikler (appName yok).
			yaz([]any{map[string]any{"projectId": "p1", "name": "SKY LAB Production", "env": "ORTAK_TOKEN=duz", "environments": []any{map[string]any{
				"environmentId": "env1", "name": "production", "isDefault": true,
				"applications": []any{
					map[string]any{"applicationId": "app1", "name": "skymail-frontend", "applicationStatus": "done"},
					map[string]any{"applicationId": "app2", "name": "forms", "applicationStatus": "done"},
				},
				"postgres": []any{}, "redis": []any{}, "compose": []any{map[string]any{"composeId": "c1"}},
			}}}, map[string]any{"projectId": "p2", "name": "SKY LAB Sandbox", "env": "", "environments": []any{map[string]any{
				"environmentId": "env2", "name": "production", "isDefault": true,
				"applications": []any{map[string]any{"applicationId": "app3", "name": "ornek"}},
			}}}})
		case "/api/application.one":
			id := r.URL.Query().Get("applicationId")
			ayrinti[id]++
			switch id {
			case "app1":
				yaz(uygulama)
			case "app2":
				yaz(map[string]any{"applicationId": "app2", "environmentId": "env1", "appName": "sky-lab-production-formsfrontend-abc123"})
			case "app3":
				yaz(gecersiz)
			default:
				http.NotFound(w, r)
			}
		case "/api/application.readTraefikConfig":
			yaz("http:\n  routers: {}\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer dk.Close()
	anahtar := func(context.Context, bool) (string, error) { return "gercek-anahtar", nil }
	var cikti bytes.Buffer
	rapor := filepath.Join(t.TempDir(), "rapor.json")
	o := &Olcum{
		Kurucu:        &arac.Kurucu{Dizin: ortam(t, "TOFU_ARAC_DIZINI")},
		Calisma:       filepath.Join(t.TempDir(), "olcum"),
		DokployAdresi: dk.URL, Dokploy: anahtar,
		Okuyucu: &dokploy.Istemci{Taban: dk.URL, Anahtar: anahtar},
		Cikti:   &cikti, Rapor: rapor,
		Gunluk: func(f string, a ...any) { t.Logf(f, a...) },
	}
	if sarmal := os.Getenv("TOFU_YALITIM_SARMALAYICI"); sarmal != "" {
		o.Calistirici = Systemd{Kullanici: "skylab-tofu", Sarmalayici: sarmal, Gizle: os.Getenv("TOFU_YALITIM_GIZLE"),
			Araclar: o.Kurucu.Dizin}
	}
	ctx, iptal := context.WithTimeout(context.Background(), 10*time.Minute)
	defer iptal()
	r, err := o.Kos(ctx)
	t.Logf("ölçüm çıktısı:\n%s", cikti.String())
	if err != nil {
		t.Fatalf("ölçüm: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(yazimlar) != 0 || r.ReddedilenIstek != 0 || ayrinti["app2"] != 1 {
		t.Fatal("yazım, reddedilen istek veya yönetilmeyen uygulama için ek okuma")
	}
	if r.Uygulama != 2 || len(r.Haric) != 1 || r.Kaynaklar["dokploy_application"] != 2 || r.Kaynaklar["dokploy_domain"] != 1 {
		t.Fatalf("rapor: %+v", r)
	}
	for _, ad := range r.KaynakUygulamasi {
		if ad == r.Haric[0] {
			t.Fatal("yönetilmeyen uygulama hedefe girdi")
		}
	}
	if !r.Tamamlandi || r.Planlanan != 2 || r.Eylemler["dokploy_application no-op"]+r.Eylemler["dokploy_application update"] != 1 ||
		r.Okunmayan["dokploy_application"]["build_secrets"] != 1 || len(r.Okunamayan) != 0 ||
		len(r.EksikYapilandirma) != 1 || r.EksikYapilandirma[0] != "dokploy_application sky-lab-sandbox-ornek-abc123" {
		t.Fatalf("uygulama planı veya okuma kaybı doğrulanamadı: %+v", r)
	}
	if r.KapsamDisi["compose"] != 1 {
		t.Fatalf("kapsam dışı servis sayılmadı: %v", r.KapsamDisi)
	}
	if r.DuzSir["sky-lab-production-skymail-frontend-abc123 env"] != 1 || r.DuzSir["proje production env"] != 1 || r.OrtakOlculemedi["ortam"] != 2 {
		t.Fatalf("düz sır sayımı: %v", r.DuzSir)
	}
	veri, err := os.ReadFile(rapor)
	if err != nil {
		t.Fatal(err)
	}
	for _, yasak := range []string{"gercek-anahtar", "posta.example.org", "268435456", "ornek-yapi-degeri", "ornek-ag"} {
		if strings.Contains(cikti.String(), yasak) || bytes.Contains(veri, []byte(yasak)) {
			t.Fatalf("raporda değer var: %s", yasak)
		}
	}
	if strings.Contains(cikti.String(), "duz") || bytes.Contains(veri, []byte(`"duz"`)) {
		t.Fatal("örnek düz değer raporda")
	}
	es, _ := os.ReadDir(o.Calisma)
	if len(es) != 0 {
		t.Fatalf("çalışma dizini kaldı (%d)", len(es))
	}
}
