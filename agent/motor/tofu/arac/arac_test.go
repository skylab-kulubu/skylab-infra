package arac

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/sabitler"
)

func zipKur(t *testing.T, dosyalar map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for ad, icerik := range dosyalar {
		w, err := z.Create(ad)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(icerik))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// Sabit özetle tutmayan dosya diske yazılmaz.
func TestOzetTutmazsaYazilmaz(t *testing.T) {
	sunucu := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(zipKur(t, map[string]string{"tofu": "sahte ikili"}))
	}))
	defer sunucu.Close()
	dz := t.TempDir()
	k := &Kurucu{Dizin: dz, Platform: sabitler.LinuxAMD64, Adres: func(asil string) string {
		u, _ := url.Parse(asil)
		return sunucu.URL + u.Path
	}}
	if _, err := k.Kur(context.Background()); !errors.Is(err, ErrOzet) {
		t.Fatalf("özet hatası bekleniyordu: %v", err)
	}
	_ = filepath.WalkDir(dz, func(p string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			t.Fatalf("doğrulanmamış dosya yazıldı: %s", p)
		}
		return nil
	})
}

func TestIndirmeHatalari(t *testing.T) {
	sunucu := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer sunucu.Close()
	k := &Kurucu{Dizin: t.TempDir(), Adres: func(string) string { return sunucu.URL + "/x" }}
	if _, err := k.indir(context.Background(), "x", strings.Repeat("0", 64)); err == nil || errors.Is(err, ErrOzet) {
		t.Fatalf("HTTP 404 hata vermeli: %v", err)
	}
	// Varsayılan istemci https olmayan yönlendirmeyi izlemez.
	c := (&Kurucu{}).http()
	r, _ := http.NewRequest(http.MethodGet, "http://ornek.example/x", nil)
	if err := c.CheckRedirect(r, nil); err == nil {
		t.Fatal("http yönlendirmesi kabul edildi")
	}
	r2, _ := http.NewRequest(http.MethodGet, "https://ornek.example/x", nil)
	if err := c.CheckRedirect(r2, nil); err != nil {
		t.Fatalf("https yönlendirmesi reddedildi: %v", err)
	}
}

func TestZipDosyasi(t *testing.T) {
	if _, err := zipDosyasi(zipKur(t, map[string]string{"baska": "x"}), "tofu"); err == nil {
		t.Fatal("tofu olmayan zip kabul edildi")
	}
	if _, err := zipDosyasi([]byte("zip değil"), "tofu"); err == nil {
		t.Fatal("zip olmayan kabul edildi")
	}
	b, err := zipDosyasi(zipKur(t, map[string]string{"tofu": "ikili", "LICENSE": "x"}), "tofu")
	if err != nil || string(b) != "ikili" {
		t.Fatalf("%q %v", b, err)
	}
}

func TestCLIAyariYalnizAyna(t *testing.T) {
	a := CLIAyari("/ayna", []string{"registry.opentofu.org/ahmedali6/dokploy"})
	for _, p := range []string{"disable_checkpoint = true", `path    = "/ayna"`, `include = ["registry.opentofu.org/ahmedali6/dokploy"]`} {
		if !strings.Contains(a, p) {
			t.Fatalf("%q yok:\n%s", p, a)
		}
	}
	if strings.Contains(a, "direct") || strings.Contains(a, "network_mirror") {
		t.Fatal("ağdan kurulum yolu açık")
	}
}

func TestH1Kararli(t *testing.T) {
	z := zipKur(t, map[string]string{"terraform-provider-x": "ikili"})
	h1, err := H1(z)
	if err != nil || !strings.HasPrefix(h1, "h1:") {
		t.Fatalf("%q %v", h1, err)
	}
	h2, _ := H1(z)
	if h1 != h2 {
		t.Fatal("özet kararlı değil")
	}
}
