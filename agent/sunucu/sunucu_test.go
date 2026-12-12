package sunucu

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/docker"
	"github.com/skylab-kulubu/skylab-infra/agent/dokploy"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

type sahte struct {
	ozet, alan, guncelleme, dagitim, saglik string
	kodlar                                  []int
	n                                       int
	uygulamaHatasi                          error
	dagitimOkuma                            int
}

func (s *sahte) UygulamaBul(_ context.Context, ad string) (dokploy.Uygulama, error) {
	if s.uygulamaHatasi != nil {
		return dokploy.Uygulama{}, s.uygulamaHatasi
	}
	return dokploy.Uygulama{ID: "a1", Ad: ad, Imaj: s.alan, Kaynak: "docker"}, nil
}
func (s *sahte) SonDagitim(context.Context, string) (dokploy.Dagitim, bool, error) {
	s.dagitimOkuma++
	return dokploy.Dagitim{Durum: s.dagitim}, true, nil
}
func (s *sahte) Servis(context.Context, string) (docker.Servis, error) {
	return docker.Servis{Imaj: "ghcr.io/skylab-kulubu/skymail-frontend@" + s.ozet, Guncelleme: s.guncelleme}, nil
}
func (s *sahte) KosanGorevler(context.Context, string, string) ([]docker.Gorev, error) {
	return []docker.Gorev{{Ozet: s.ozet, Saglik: s.saglik}, {Ozet: s.ozet, Saglik: "healthy"}}, nil
}
func (s *sahte) Ozet(context.Context, string, string) (string, error) { return s.ozet, nil }
func (s *sahte) Kod(context.Context, string) (int, error) {
	if s.n >= len(s.kodlar) {
		return 0, errors.New("dial tcp 192.0.2.1:443")
	}
	s.n++
	return s.kodlar[s.n-1], nil
}
func (s *sahte) ProductionKonusu(context.Context, string) (string, error) { return "x (toplu 7)", nil }

func TestDogrulamaDusenDenetimler(t *testing.T) {
	u, _ := politika.UrunBul("skymail-frontend")
	h := "sha256:" + strings.Repeat("d", 64)
	p := plan.Urun{HedefOzet: h, OncekiOzet: "sha256:" + strings.Repeat("e", 64)}
	iyi := func() *sahte {
		return &sahte{ozet: h, alan: u.Imaj + "@" + h, guncelleme: "completed", dagitim: "done", saglik: "healthy", kodlar: []int{200, 200, 200}}
	}
	d := func(s *sahte) *Denetci { return &Denetci{Dokploy: s, Docker: s, GHCR: s, Saglik: s, Iz: s} }
	if r := d(iyi()).Dogrulama(context.Background(), u, p, 7, false); !r.Gecti {
		t.Fatalf("geçerli: %+v", r.Satirlar)
	}
	t.Run("uygulama doğrulanamadığında dağıtımı okumaz", func(t *testing.T) {
		s := iyi()
		s.uygulamaHatasi = errors.New("Dokploy uygulama kimliği belirsiz")
		if r := d(s).Dogrulama(t.Context(), u, p, 7, true); r.Gecti || s.dagitimOkuma != 0 {
			t.Fatalf("geçti=%v dağıtım okuma=%d", r.Gecti, s.dagitimOkuma)
		}
	})
	durumlar := map[string]func(s *sahte){
		"geri alınmış Swarm güncellemesi": func(s *sahte) { s.guncelleme = "rollback_completed" },
		"imaj alanı :production":          func(s *sahte) { s.alan = u.Imaj + ":production" },
		"sağlıksız görev":                 func(s *sahte) { s.saglik = "unhealthy" },
		"dış sağlık 503":                  func(s *sahte) { s.kodlar = []int{200, 503, 200, 200} },
	}
	for ad, boz := range durumlar {
		s := iyi()
		boz(s)
		r := d(s).Dogrulama(context.Background(), u, p, 7, false)
		if ad == "dış sağlık 503" {
			// Bir düşüş sayacı sıfırlar; ardından üç başarı gelmezse düşer (burada yalnız iki başarı var).
			if r.Gecti {
				t.Errorf("%s: geçti", ad)
			}
			continue
		}
		if r.Gecti {
			t.Errorf("%s: geçti", ad)
		}
		for _, x := range r.Satirlar {
			if rapor.Temiz(x.Ileti) != nil {
				t.Errorf("%s: izinsiz ileti %q", ad, x.Ileti)
			}
		}
	}
	// Canlı kipte bu yayının izi yoksa düşer; gölgede yalnız bilgi.
	if r := d(iyi()).Dogrulama(context.Background(), u, p, 8, false); r.Gecti {
		t.Error("canlıda izsiz geçti")
	}
	if r := d(iyi()).Dogrulama(context.Background(), u, p, 8, true); !r.Gecti {
		t.Error("gölgede iz eksikliği düşürdü")
	}
	// Dağıtım henüz bitmemiş: geçici (bekle), kalıcı düşüş değil; dış sağlığa bakılmaz.
	for ad, boz := range map[string]func(s *sahte){
		"Swarm güncellemesi sürüyor":    func(s *sahte) { s.guncelleme = "updating" },
		"yeni görevin sağlığı başlıyor": func(s *sahte) { s.saglik = "starting" },
		"Dokploy dağıtımı sürüyor":      func(s *sahte) { s.dagitim = "running" },
	} {
		s := iyi()
		boz(s)
		if r := d(s).Dogrulama(context.Background(), u, p, 7, true); r.Gecti || !r.Gecici || s.n != 0 {
			t.Errorf("%s: geçti=%v geçici=%v dış sağlık=%d", ad, r.Gecti, r.Gecici, s.n)
		}
	}
	// Gölgede düşmüş son Dokploy kaydı yalnız bilgi (sihirbaz koşan özet hedefteyse dağıtım istemez); canlıda düşüş.
	s := iyi()
	s.dagitim = "error"
	if r := d(s).Dogrulama(context.Background(), u, p, 7, true); !r.Gecti {
		t.Error("gölgede eski düşmüş Dokploy kaydı düşürdü")
	}
	s = iyi()
	s.dagitim = "error"
	if r := d(s).Dogrulama(context.Background(), u, p, 7, false); r.Gecti || r.Gecici {
		t.Error("canlıda düşmüş Dokploy dağıtımı geçti")
	}
}

func TestHazirlikAradaYayin(t *testing.T) {
	u, _ := politika.UrunBul("skymail-frontend")
	e := "sha256:" + strings.Repeat("e", 64)
	s := &sahte{ozet: e, alan: u.Imaj + ":production", saglik: "yok"}
	d := &Denetci{Dokploy: s, Docker: s, GHCR: s}
	h := "sha256:" + strings.Repeat("d", 64)
	if r := d.Hazirlik(context.Background(), u, plan.Urun{OncekiOzet: e, HedefOzet: h}, true); !r.Gecti {
		t.Fatalf("%+v", r.Satirlar)
	}
	s.ozet = "sha256:" + strings.Repeat("9", 64)
	if r := d.Hazirlik(context.Background(), u, plan.Urun{OncekiOzet: e, HedefOzet: h}, true); r.Gecti {
		t.Fatal("araya giren yayın görülmedi")
	}
	// Gölgede sihirbaz ajandan önce terfi ettirmişse hazırlık bilgiyle geçer; canlıda bu durum düşüştür.
	s.ozet = h
	if r := d.Hazirlik(context.Background(), u, plan.Urun{OncekiOzet: e, HedefOzet: h}, true); !r.Gecti || r.Satirlar[0].Sonuc != rapor.Bilgi {
		t.Fatalf("gölgede sihirbaz önde: %+v", r)
	}
	if r := d.Hazirlik(context.Background(), u, plan.Urun{OncekiOzet: e, HedefOzet: h}, false); r.Gecti {
		t.Fatal("canlıda terfi önceden olmuş ama hazırlık geçti")
	}
}
