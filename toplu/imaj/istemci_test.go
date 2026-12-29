package imaj

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type tasima func(*http.Request) (*http.Response, error)

func (t tasima) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func TestSaltOkuma(t *testing.T) {
	const adres = "https://sandbox-mail.yildizskylab.com/api/health"
	i := Istemci{Urun: urunu, Jeton: "deneme"}
	var cagrilar int
	i.tasiyici = tasima(func(r *http.Request) (*http.Response, error) {
		cagrilar++
		h := make(http.Header)
		kod, govde := 200, ""
		yetki := r.Header.Get("Authorization")
		switch {
		case r.URL.String() == adres && r.Method == "GET" && yetki == "":
			kod = 302
			h.Set("Location", "https://ornek.invalid/")
		case r.URL.String() == urunu.SandboxSayfa && r.Method == "GET" && yetki == "":
			govde = `<script src="/_next/a.js?dpl=` + kaynak + `"></script>`
		case r.URL.Host == "ghcr.io" && r.URL.Path == "/token" && r.URL.Query().Get("scope") == "repository:skylab-kulubu/skymail-frontend:pull" && r.Method == "GET" && yetki == "":
			govde = "{\"token\":\"okuma\"}"
		case r.URL.String() == "https://ghcr.io/v2/skylab-kulubu/skymail-frontend/manifests/sha-aaaaaaa" &&
			r.Method == "HEAD" && yetki == "Bearer okuma" && strings.Contains(r.Header.Get("Accept"), "image.index"):
			h.Set("Docker-Content-Digest", hedef)
			h.Set("Content-Type", "application/vnd.oci.image.index.v1+json")
		default:
			t.Fatal("beklenmeyen istek")
		}
		return &http.Response{StatusCode: kod, Header: h, Body: io.NopCloser(strings.NewReader(govde))}, nil
	})
	if d, err := i.Ozet(t.Context(), urunu.Imaj(), "sha-aaaaaaa"); err != nil || d != hedef {
		t.Fatalf("%s, %v", d, err)
	}
	if kod, err := i.Saglik(t.Context(), adres); err != nil || kod != 302 {
		t.Fatalf("yönlendirme izlenmemeli: %d, %v", kod, err)
	}
	if _, err := i.Saglik(t.Context(), adres+"/"); err == nil {
		t.Fatal("farklı adres")
	}
	if d, err := i.Derleme(t.Context(), urunu.SandboxSayfa); err != nil || d != kaynak {
		t.Fatalf("sayfadaki derleme %q, %v", d, err)
	}
	if _, err := i.Derleme(t.Context(), adres); err == nil {
		t.Fatal("farklı sayfa")
	}
	if _, err := i.Ozet(t.Context(), urunu.Imaj()+"-diger", "production"); err == nil {
		t.Fatal("başka ürün")
	}
	if _, err := i.Ozet(t.Context(), urunu.Imaj(), "main"); err == nil {
		t.Fatal("sabit olmayan etiket")
	}
	if cagrilar != 4 {
		t.Fatalf("istek sayısı %d", cagrilar)
	}
}

func TestDizinBasliklari(t *testing.T) {
	for _, tt := range []struct {
		ad, tur                  string
		ciftTur, ciftOzet, uygun bool
	}{
		{"dizin", "application/vnd.docker.distribution.manifest.list.v2+json", false, false, true},
		{"tek platform", "application/vnd.oci.image.manifest.v1+json", false, false, false},
		{"tür yok", "", false, false, false},
		{"çift tür", "application/vnd.oci.image.index.v1+json", true, false, false},
		{"çift özet", "application/vnd.oci.image.index.v1+json", false, true, false},
	} {
		t.Run(tt.ad, func(t *testing.T) {
			i := Istemci{Urun: urunu, tasiyici: tasima(func(r *http.Request) (*http.Response, error) {
				h := make(http.Header)
				if r.Method == "HEAD" {
					h.Set("Docker-Content-Digest", hedef)
					if tt.tur != "" {
						h.Set("Content-Type", tt.tur)
					}
					if tt.ciftTur {
						h.Add("Content-Type", tt.tur)
					}
					if tt.ciftOzet {
						h.Add("Docker-Content-Digest", onceki)
					}
				}
				return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader("{\"token\":\"okuma\"}"))}, nil
			})}
			d, err := i.Ozet(t.Context(), urunu.Imaj(), "production")
			if (err == nil) != tt.uygun || (tt.uygun && d != hedef) {
				t.Fatalf("özet %q hata %v", d, err)
			}
		})
	}
}

// Testte yalnız geçici dizindeki taklit çalışabilir. Argüman listesi
// imzayı hem ürün deposuna hem ortak iş akışına ve tam SHA'ya bağlamalı.
func TestImzaKomutu(t *testing.T) {
	dizin := t.TempDir()
	t.Setenv("PATH", dizin)
	t.Setenv("KALITIM_DENEME", "gereksiz")
	komut := `#!/bin/sh
set -eu
[ "$GH_TOKEN" = deneme ]
[ -z "${KALITIM_DENEME:-}" ]
[ "$#" = 13 ]
[ "$1" = attestation ] && [ "$2" = verify ] || exit 1
[ "$3" = oci://ghcr.io/skylab-kulubu/skymail-frontend@` + hedef + ` ]
[ "$4" = --repo ] && [ "$5" = skylab-kulubu/skymail-frontend ] || exit 1
[ "$6" = --source-ref ] && [ "$7" = refs/heads/main ] || exit 1
[ "$8" = --source-digest ] && [ "$9" = ` + kaynak + ` ] || exit 1
shift 9
[ "$1" = --signer-workflow ] && [ "$2" = skylab-kulubu/e-skylab/.github/workflows/ghcr-yayin.yml ] || exit 1
[ "$3" = --deny-self-hosted-runners ]
[ "$4" = --format=json ]
printf '%s' '[` + dogrulanmisKayit + `]'
`
	if err := os.WriteFile(filepath.Join(dizin, "gh"), []byte(komut), 0700); err != nil {
		t.Fatal(err)
	}
	i := Istemci{Urun: urunu, Jeton: "deneme"}
	if err := i.Dogrula(t.Context(), kaynak, hedef); err != nil {
		t.Fatal(err)
	}
	for _, test := range [][2]string{
		{kaynak[:7], hedef}, {kaynak[:7] + production[7:], hedef}, {kaynak, onceki}, {kaynak, "sha256:kisa"},
	} {
		if err := i.Dogrula(t.Context(), test[0], test[1]); err == nil {
			t.Fatal("yanlış imza parametreleri kabul edildi")
		}
	}
	if err := (Istemci{Urun: urunu}).Dogrula(t.Context(), kaynak, hedef); err == nil {
		t.Fatal("jetonsuz doğrulama")
	}
	for _, sonuc := range []string{"exit 0", "printf '%s' '[]'", "printf '%s' '[" + dogrulanmisKayit + "]'; exit 1"} {
		if err := os.WriteFile(filepath.Join(dizin, "gh"), []byte("#!/bin/sh\n"+sonuc+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := i.Dogrula(t.Context(), kaynak, hedef); err == nil {
			t.Fatal("başarılı çıkış ve doğrulanmış kayıt birlikte aranmalı")
		}
	}
}
