//go:build tumlesik

package tofu

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/motor"
)

// Depodaki ilk Dokploy kaynağı (tofu/dokploy/skymail-frontend.tf) gerçek OpenTofu ve sağlayıcıyla, sahte bir Dokploy'a
// karşı içe aktarılır: plan yalnız içe aktarmadır, uygulama yalnız state'e yazar, sonraki plan boştur ve Dokploy'a hiçbir
// yazma isteği gitmez. Kimlik dosyası yokken plan düşer. Dokploy'da dolu, yapılandırmada boş bir alan varsa plan bunu
// gösterir ama uygulanmaz.
func TestTumlesikIlkKokYalnizIceAktarir(t *testing.T) {
	const uygulamaKimligi, ortamKimligi = "ornek-uygulama", "ornek-ortam"
	kaynak, err := os.ReadFile("../../../tofu/dokploy/skymail-frontend.tf")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var yazimlar []string
	aciklama := any(nil)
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
		if r.URL.Query().Get("applicationId") != uygulamaKimligi {
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/api/application.one":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"applicationId": uygulamaKimligi, "environmentId": ortamKimligi, "name": "skymail-frontend",
				"appName": "sky-lab-sandbox-skymail-frontend-abc123", "description": aciklama, "sourceType": "docker",
				// Yayının koyduğu imaj: yapılandırmadakinden farklı olsa da plana girmez.
				"dockerImage": "ghcr.io/skylab-kulubu/skymail-frontend@sha256:" + strings.Repeat("0a", 32),
				"registryUrl": "", "username": nil, "password": nil, "env": "ORNEK=1", "buildArgs": nil, "buildSecrets": nil,
				"applicationStatus": "done", "replicas": 1, "autoDeploy": true, "createEnvFile": true, "buildType": "nixpacks",
				"triggerType": "push", "dockerfile": "Dockerfile", "buildPath": "/", "previewPort": 3000, "previewLimit": 3,
				"updateConfigSwarm": map[string]any{"Parallelism": 1, "Order": "start-first"},
				"networkIds":        []any{"ag-1"}, "detachDokployNetwork": true, "createdAt": "2026-03-01T10:00:00.000Z",
				"domains": []any{}, "mounts": []any{},
			})
		case "/api/application.readTraefikConfig":
			_ = json.NewEncoder(w).Encode("http:\n  routers: {}\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer dk.Close()

	m, _, _ := tumlesikMotor(t)
	m.DokployAdresi = dk.URL
	m.YerelDegiskenler = filepath.Join(t.TempDir(), "yerel.tfvars")
	g := motor.Girdi{Commit: strings.Repeat("e", 40), Dizin: depoKopyala(t, map[string]string{"skymail-frontend.tf": string(kaynak)})}

	if _, err := m.Planla(context.Background(), g); err == nil {
		t.Fatal("kimlik dosyası yokken plan geçti")
	}
	if err := os.WriteFile(m.YerelDegiskenler, []byte("sandbox_ortam_kimligi = \""+ortamKimligi+"\"\nsandbox_skymail_frontend_kimligi = \""+uygulamaKimligi+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Dokploy'da dolu, yapılandırmada boş alan: plan gösterir, uygulama reddeder, state yazılmaz.
	mu.Lock()
	aciklama = "ornek aciklama"
	mu.Unlock()
	p, err := m.Planla(context.Background(), g)
	if err != nil {
		t.Fatal(err)
	}
	if s := p.Satirlar[0].Metin(); !strings.Contains(s, "içe aktar ve güncelle (") || !strings.Contains(s, "description") {
		t.Fatalf("plan satırı: %s", s)
	}
	if err := m.Uygula(context.Background(), g, p); err == nil || !strings.Contains(err.Error(), "yazma uçları kapalı") {
		t.Fatalf("güncelleme taşıyan plan reddedilmeliydi: %v", err)
	}
	if _, err := os.Stat(m.statePath()); err == nil {
		t.Fatal("reddedilen plandan sonra state yazıldı")
	}

	mu.Lock()
	aciklama = nil
	mu.Unlock()
	p = dongu(t, m, g, false)
	if len(p.Satirlar) != 2 || !strings.HasSuffix(p.Satirlar[0].Metin(), "dokploy_application sandbox_skymail_frontend: içe aktar") {
		t.Fatalf("plan yalnız içe aktarma olmalı: %v", p.Satirlar)
	}
	for _, s := range p.Satirlar {
		if strings.Contains(s.Metin(), uygulamaKimligi) || strings.Contains(s.Metin(), ortamKimligi) {
			t.Fatalf("plan özetinde kimlik var: %s", s.Metin())
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(yazimlar) != 0 {
		t.Fatalf("Dokploy'a yazma isteği gitti: %v", yazimlar)
	}
}
