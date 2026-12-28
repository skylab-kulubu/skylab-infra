package imaj

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/toplu/urun"
)

// Aşağıdaki iş ve adım adları iki ürünün gerçek production koşularındakilerdir.
var (
	coreTerfi = []Is{
		{Ad: "tested", Sonuc: "success"},
		{Ad: "image (core-backend-media-frame) / hazirlik", Sonuc: "success"},
		{Ad: "image (core-backend) / hazirlik", Sonuc: "success"},
		{Ad: "image (core-pdf-tools) / terfi", Sonuc: "success", Adimlar: ortakAdimlar},
		{Ad: "image (core-backend-media-frame) / terfi", Sonuc: "success", Adimlar: ortakAdimlar},
		{Ad: "image (core-backend-media-frame) / derle (${{ matrix.platform }})", Sonuc: "skipped"},
		{Ad: "image (core-pdf-tools) / derle (${{ matrix.platform }})", Sonuc: "skipped"},
		{Ad: "image (core-backend) / derle (${{ matrix.platform }})", Sonuc: "skipped"},
		{Ad: "image (core-backend) / kanit", Sonuc: "skipped"},
		{Ad: "image (core-backend) / terfi", Sonuc: "success", Adimlar: ortakAdimlar},
	}
	ortakAdimlar = []Adim{
		{Ad: "Test edilmiş imajın kanıtını doğrula (attestation)", Sonuc: "success"},
		{Ad: "Test edilmiş imajı terfi ettir (yeniden derleme yok)", Sonuc: "success"},
	}
	hesapMerkeziTerfi = []Is{
		{Ad: "scope", Sonuc: "success"},
		{Ad: "promote", Sonuc: "success", Adimlar: []Adim{
			{Ad: "Verify the tested image's attestation", Sonuc: "success"},
			{Ad: "Promote the tested main image to production", Sonuc: "success"},
		}},
		{Ad: "image", Sonuc: "skipped"},
		{Ad: "publish", Sonuc: "skipped"},
		{Ad: "verify", Sonuc: "skipped"},
		{Ad: "gate", Sonuc: "success"},
	}
)

func hat(t *testing.T, ad string) urun.Urun {
	t.Helper()
	u, ok := urun.Bul(ad)
	if !ok {
		t.Fatal(ad)
	}
	return u
}

func TestTerfiUrununIsinden(t *testing.T) {
	is := func(l []Is, ad string) *Is {
		i := slices.IndexFunc(l, func(x Is) bool { return x.Ad == ad })
		if i < 0 {
			t.Fatalf("iş yok: %s", ad)
		}
		l[i].Adimlar = slices.Clone(l[i].Adimlar)
		return &l[i]
	}
	cikar := func(l []Is, ad string) []Is { return slices.DeleteFunc(l, func(x Is) bool { return x.Ad == ad }) }
	for ad, d := range map[string]struct {
		urun  string
		isler []Is
		boz   func([]Is) []Is
		tamam bool
	}{
		"core":           {"core-backend", coreTerfi, nil, true},
		"account-center": {"account-center", hesapMerkeziTerfi, nil, true},
		"core terfi etmedi": {"core-backend", coreTerfi, func(l []Is) []Is {
			is(l, "image (core-backend) / terfi").Sonuc = "skipped"
			return l
		}, false},
		"yalnız öteki imajlar terfi etti": {"core-backend", coreTerfi, func(l []Is) []Is { return cikar(l, "image (core-backend) / terfi") }, false},
		"core yeniden derlendi": {"core-backend", coreTerfi, func(l []Is) []Is {
			is(l, "image (core-backend) / derle (${{ matrix.platform }})").Sonuc = "success"
			return l
		}, false},
		"öteki imaj yeniden derlendi": {"core-backend", coreTerfi, func(l []Is) []Is {
			is(l, "image (core-pdf-tools) / derle (${{ matrix.platform }})").Sonuc = "success"
			return l
		}, false},
		"core'un derleme işi yok": {"core-backend", coreTerfi, func(l []Is) []Is { return cikar(l, "image (core-backend) / derle (${{ matrix.platform }})") }, false},
		"matrisin dışında derleme": {"core-backend", coreTerfi, func(l []Is) []Is {
			return append(l, Is{Ad: "ön derleme", Sonuc: "skipped"})
		}, false},
		"core'un başka işinde derleme adımı": {"core-backend", coreTerfi, func(l []Is) []Is {
			is(l, "image (core-backend) / hazirlik").Adimlar = []Adim{{Ad: "Derle", Sonuc: "success"}}
			return l
		}, false},
		"account-center imajı yeniden derledi": {"account-center", hesapMerkeziTerfi, func(l []Is) []Is {
			is(l, "image").Sonuc = "success"
			return l
		}, false},
		"account-center yeniden yayımladı": {"account-center", hesapMerkeziTerfi, func(l []Is) []Is {
			is(l, "publish").Sonuc = "success"
			return l
		}, false},
		"account-center kanıta bakmadı": {"account-center", hesapMerkeziTerfi, func(l []Is) []Is {
			is(l, "promote").Adimlar[0].Sonuc = "skipped"
			return l
		}, false},
		"başka ürünün işleri": {"account-center", coreTerfi, nil, false},
	} {
		t.Run(ad, func(t *testing.T) {
			l := slices.Clone(d.isler)
			if d.boz != nil {
				l = d.boz(l)
			}
			if got := terfiEdildi(Kosu{Isler: l}, hat(t, d.urun).Hat); got != d.tamam {
				t.Fatalf("terfi %v", got)
			}
		})
	}
}

// Sandbox'ı olmayan ürünün hiçbir sandbox adresi okunmaz.
func TestSandboxsizUrun(t *testing.T) {
	u := hat(t, "account-center")
	if s := sandboxSorunu(t.Context(), nil, u, kaynak, nil); s != "" {
		t.Fatal(s)
	}
	i := Istemci{Urun: u, tasiyici: tasima(func(*http.Request) (*http.Response, error) {
		t.Error("istek gitti")
		return nil, http.ErrAbortHandler
	})}
	if _, err := i.Saglik(t.Context(), ""); err == nil {
		t.Fatal("boş adres okundu")
	}
}

// Etiket tablodaki türden bir kayıt göstermeli: tek platformlu üründe imaj, öbürlerinde dizin.
func TestImajTuru(t *testing.T) {
	const dizin, tek = "application/vnd.oci.image.index.v1+json", "application/vnd.oci.image.manifest.v1+json"
	for ad, tur := range map[string]string{"account-center": tek, "core-backend": dizin, "skymail-frontend": dizin} {
		for _, gelen := range []string{dizin, tek} {
			u := hat(t, ad)
			i := Istemci{Urun: u, tasiyici: tasima(func(r *http.Request) (*http.Response, error) {
				w := &http.Response{StatusCode: 200, Header: http.Header{}, Body: http.NoBody}
				if r.URL.Path == "/token" {
					w.Body = io.NopCloser(strings.NewReader(`{"token":"okuma"}`))
					return w, nil
				}
				w.Header.Set("Docker-Content-Digest", hedef)
				w.Header.Set("Content-Type", gelen)
				return w, nil
			})}
			if _, err := i.Ozet(t.Context(), u.Imaj(), "production"); (err == nil) != (gelen == tur) {
				t.Errorf("%s %s: %v", ad, gelen, err)
			}
		}
	}
}

// İmajını kendi akışında derleyen ürünün kanıtını o akış main'de, kaynak commit'ten imzalamış olmalı.
func TestKendiImzasi(t *testing.T) {
	u := hat(t, "account-center")
	const akis = "https://github.com/skylab-kulubu/account-center/.github/workflows/ci.yml@refs/heads/main"
	kayit := strings.NewReplacer(sahteAkis, akis, sahteImzalayan, kaynak,
		"https://github.com/skylab-kulubu/skymail-frontend/.github/workflows/ghcr.yml@refs/heads/main", akis, "skymail-frontend", "account-center").Replace(dogrulanmisKayit)
	denetle := func(s string) bool { return kanitGecerli([]byte("["+s+"]"), u, kaynak, hedef) }
	if !denetle(kayit) {
		t.Fatal("kanıt kabul edilmedi")
	}
	for ad, s := range map[string]string{
		"başka commit'ten imzalı": strings.Replace(kayit, `"buildSignerDigest":"`+kaynak, `"buildSignerDigest":"`+production, 1),
		"başka dalda imzalı":      strings.ReplaceAll(kayit, "ci.yml@refs/heads/main", "ci.yml@refs/heads/deneme"),
		"başka akış":              strings.ReplaceAll(kayit, "ci.yml@", "baska.yml@"),
		"ortak akış":              strings.Replace(kayit, `"buildSignerURI":"`+akis, `"buildSignerURI":"`+sahteAkis, 1),
		"başka ürün":              dogrulanmisKayit,
	} {
		if denetle(s) {
			t.Errorf("%s kabul edildi", ad)
		}
	}
	if core := hat(t, "core-backend"); kanitGecerli([]byte("["+strings.ReplaceAll(kayit, "account-center", "core-backend")+"]"), core, kaynak, hedef) {
		t.Error("ortak akışla derlenen ürün kendi imzasıyla geçti")
	}
}
