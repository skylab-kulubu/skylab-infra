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
	dagitimYok                              bool
	ghcrHatasi, dockerHatasi, izHatasi      error
	kodlar                                  []int
	n                                       int
	uygulamaHatasi                          error
	dagitimOkuma                            int
	prod                                    string         // GHCR :production; boşsa ozet
	gorevler                                []docker.Gorev // boşsa ozet'te iki görev
}

func (s *sahte) UygulamaBul(_ context.Context, ad string) (dokploy.Uygulama, error) {
	if s.uygulamaHatasi != nil {
		return dokploy.Uygulama{}, s.uygulamaHatasi
	}
	return dokploy.Uygulama{ID: "a1", Ad: ad, Imaj: s.alan, Kaynak: "docker"}, nil
}
func (s *sahte) SonDagitim(context.Context, string) (dokploy.Dagitim, bool, error) {
	s.dagitimOkuma++
	return dokploy.Dagitim{Durum: s.dagitim}, !s.dagitimYok, nil
}
func (s *sahte) Servis(context.Context, string) (docker.Servis, error) {
	return docker.Servis{Imaj: "ghcr.io/skylab-kulubu/skymail-frontend@" + s.ozet, Guncelleme: s.guncelleme}, s.dockerHatasi
}
func (s *sahte) KosanGorevler(context.Context, string, string) ([]docker.Gorev, error) {
	if s.gorevler != nil {
		return s.gorevler, nil
	}
	return []docker.Gorev{{Ozet: s.ozet, Saglik: s.saglik}, {Ozet: s.ozet, Saglik: "healthy"}}, nil
}
func (s *sahte) Ozet(context.Context, string, string) (string, error) {
	if s.prod != "" {
		return s.prod, s.ghcrHatasi
	}
	return s.ozet, s.ghcrHatasi
}
func (s *sahte) Kod(context.Context, string) (int, error) {
	if s.n >= len(s.kodlar) {
		return 0, errors.New("dial tcp 192.0.2.1:443")
	}
	s.n++
	return s.kodlar[s.n-1], nil
}
func (s *sahte) ProductionKonusu(context.Context, string) (string, error) {
	return "x (toplu 7)", s.izHatasi
}

func metin(r Sonuc) string { return rapor.Ozet(r.Satirlar) }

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

// "Kayıt yok" ile "düşmüş" ayrı yazılır; canlıda ikisi de düşüştür.
func TestDokployKaydiYokVeDusmus(t *testing.T) {
	u, _ := politika.UrunBul("skymail-frontend")
	h := "sha256:" + strings.Repeat("d", 64)
	p := plan.Urun{HedefOzet: h, OncekiOzet: "sha256:" + strings.Repeat("e", 64)}
	for _, tc := range []struct {
		yok, golge, gecti bool
		ileti             string
	}{
		{true, true, true, "Dokploy'da dağıtım kaydı yok; görevler hedefte"},
		{false, true, true, "son Dokploy dağıtımı düşmüş; görevler hedefte"},
		{true, false, false, "Dokploy'da dağıtım kaydı yok\n"},
		{false, false, false, "son Dokploy dağıtımı düşmüş\n"},
	} {
		s := &sahte{ozet: h, alan: u.Imaj + "@" + h, guncelleme: "completed", dagitim: "error", dagitimYok: tc.yok, saglik: "healthy", kodlar: []int{200, 200, 200}}
		r := (&Denetci{Dokploy: s, Docker: s, GHCR: s, Saglik: s, Iz: s}).Dogrulama(t.Context(), u, p, 7, tc.golge)
		if r.Gecti != tc.gecti || !strings.Contains(metin(r), tc.ileti) {
			t.Errorf("%+v: geçti=%v\n%s", tc, r.Gecti, metin(r))
		}
	}
}

// Canlıda bir kaynağın o an okunamaması iyi bir yayını düşürmez.
func TestCanlidaOkunamayanKaynak(t *testing.T) {
	u, _ := politika.UrunBul("skymail-frontend")
	h, e := "sha256:"+strings.Repeat("d", 64), "sha256:"+strings.Repeat("e", 64)
	p := plan.Urun{HedefOzet: h, OncekiOzet: e}
	iyi := func(ozet string) *sahte {
		return &sahte{ozet: ozet, alan: u.Imaj + "@" + ozet, guncelleme: "completed", dagitim: "done", saglik: "healthy", kodlar: []int{200, 200, 200}}
	}
	d := func(s *sahte) *Denetci { return &Denetci{Dokploy: s, Docker: s, GHCR: s, Saglik: s, Iz: s} }
	ag := errors.New("dial tcp 192.0.2.1:443")

	// Dışarıdaki kesinti (GHCR, GitHub): yazımdan önce doğrulanmıştı, yalnız bilgi. Gölgede GHCR okunamazsa düşer.
	s := iyi(h)
	s.ghcrHatasi, s.izHatasi = ag, ag
	if r := d(s).Dogrulama(t.Context(), u, p, 7, false); !r.Gecti || r.Gecici {
		t.Errorf("dış kesinti düşürdü:\n%s", metin(r))
	}
	if r := d(s).Dogrulama(t.Context(), u, p, 7, true); r.Gecti {
		t.Error("gölgede okunamayan GHCR geçti")
	}
	// Sunucudaki kaynak okunamıyor: geçici, dış sağlığa bakılmaz.
	s = iyi(h)
	s.dockerHatasi = ag
	if r := d(s).Dogrulama(t.Context(), u, p, 7, false); r.Gecti || !r.Gecici || s.n != 0 {
		t.Errorf("geçti=%v geçici=%v", r.Gecti, r.Gecici)
	}
	s = iyi(e)
	s.ghcrHatasi = ag
	if r := d(s).Hazirlik(t.Context(), u, p, false); r.Gecti || !r.Gecici {
		t.Errorf("hazırlık: geçti=%v geçici=%v", r.Gecti, r.Gecici)
	}

	// Geri dönüş yayın öncesi özete bakar; GHCR ve dal düşen yayını gösterse de geçer.
	if r := d(iyi(e)).GeriDonusDogrulama(t.Context(), u, p); !r.Gecti {
		t.Errorf("geri dönüş:\n%s", metin(r))
	}
	if r := d(iyi(h)).GeriDonusDogrulama(t.Context(), u, p); r.Gecti {
		t.Error("hedef özette kalan ürün geri dönmüş sayıldı")
	}
	s = iyi(e)
	s.kodlar = []int{503}
	if r := d(s).GeriDonusDogrulama(t.Context(), u, p); r.Gecti {
		t.Error("sağlıksız geri dönüş geçti")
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

// Önceki yayın terfi edip sunucuda kalmadıysa :production ile koşan özet ayrılır; sonraki yayın yine de çıkabilir ve
// koşan özete geri döner.
func TestHazirlikKosanOzet(t *testing.T) {
	u, _ := politika.UrunBul("skymail-frontend")
	eski, dusen, yeni := "sha256:"+strings.Repeat("e", 64), "sha256:"+strings.Repeat("f", 64), "sha256:"+strings.Repeat("d", 64)
	iki := func(a, b string) []docker.Gorev {
		return []docker.Gorev{{Ozet: a, Saglik: "healthy"}, {Ozet: b, Saglik: "healthy"}}
	}
	for ad, tc := range map[string]struct {
		s      sahte
		hedef  string
		gecti  bool
		gecici bool
		kosan  string
	}{
		"olağan":                      {sahte{ozet: eski, prod: eski, alan: u.Imaj + ":production"}, yeni, true, false, eski},
		"geri alınmış yayından sonra": {sahte{ozet: eski, prod: dusen, alan: u.Imaj + "@" + eski}, yeni, true, false, eski},
		"terfi olmuş, yazılmamış":     {sahte{ozet: eski, prod: dusen, alan: u.Imaj + ":production"}, yeni, true, false, eski},
		"geri alma yayını":            {sahte{ozet: eski, prod: dusen, alan: u.Imaj + "@" + eski}, eski, true, false, eski},
		"imaj alanı düşen özette":     {sahte{ozet: eski, prod: dusen, alan: u.Imaj + "@" + dusen}, yeni, false, false, eski},
		"görevler iki ayrı özette":    {sahte{prod: dusen, alan: u.Imaj + ":production", gorevler: iki(eski, dusen)}, yeni, false, false, ""},
		"özeti okunamayan görev":      {sahte{prod: eski, alan: u.Imaj + ":production", gorevler: iki(eski, "")}, yeni, false, false, ""},
		"görev yeniden başlıyor": {sahte{prod: eski, alan: u.Imaj + ":production",
			gorevler: []docker.Gorev{{Ozet: eski, Saglik: "healthy"}, {Saglik: docker.KapYok}}}, yeni, false, true, eski},
		"görev yok":          {sahte{prod: eski, alan: u.Imaj + ":production", gorevler: []docker.Gorev{}}, yeni, false, false, ""},
		"araya yayın girmiş": {sahte{ozet: eski, prod: yeni, alan: u.Imaj + ":production"}, yeni, false, false, eski},
	} {
		s := tc.s
		s.saglik, s.kodlar = "healthy", []int{200, 200, 200}
		onceki := dusen
		if ad == "olağan" || s.prod == eski {
			onceki = eski
		}
		d := &Denetci{Dokploy: &s, Docker: &s, GHCR: &s, Saglik: &s}
		r := d.Hazirlik(t.Context(), u, plan.Urun{OncekiOzet: onceki, HedefOzet: tc.hedef}, false)
		if r.Gecti != tc.gecti || r.Gecici != tc.gecici || r.Kosan != tc.kosan {
			t.Errorf("%s: geçti=%v geçici=%v koşan=%s\n%s", ad, r.Gecti, r.Gecici, r.Kosan, metin(r))
		}
	}
	// Dönülecek özet yayının kendisiyse geri dönüş otomatik değildir.
	if otomatik, satir := GeriAlma(u, plan.Urun{Ad: u.Ad, OncekiOzet: yeni, HedefOzet: yeni}); otomatik || rapor.Temiz(satir.Ileti) != nil {
		t.Errorf("otomatik=%v %q", otomatik, satir.Ileti)
	}
}

// Siteye bağlanılamaması sitenin yanlış yanıt vermesinden ayrıdır: canlıda ilki geçici, ikincisi düşüştür.
func TestDisSaglikBaglanti(t *testing.T) {
	u, _ := politika.UrunBul("skymail-frontend")
	for _, tc := range []struct {
		kodlar        []int
		gecti, gecici bool
	}{
		{[]int{200, 200, 200}, true, false},
		{nil, false, true},
		{[]int{200, 200}, false, true},
		{[]int{503, 503, 503, 503, 503, 503, 503, 503, 503}, false, false},
	} {
		s := &sahte{kodlar: tc.kodlar}
		if r := (&Denetci{Saglik: s}).YazimOncesi(t.Context(), u); r.Gecti != tc.gecti || r.Gecici != tc.gecici {
			t.Errorf("%v: geçti=%v geçici=%v", tc.kodlar, r.Gecti, r.Gecici)
		}
	}
	if r := (&Denetci{}).YazimOncesi(t.Context(), u); r.Gecti || r.Gecici {
		t.Error("denetçisiz dış sağlık geçti")
	}
}

// Geri dönüşte yeniden dağıtım istenmemiş olabilir: son Dokploy kaydı düşen yayınındır, Swarm kendisi dönmüştür.
func TestGeriDonusDagitimsiz(t *testing.T) {
	u, _ := politika.UrunBul("skymail-frontend")
	e := "sha256:" + strings.Repeat("e", 64)
	s := &sahte{ozet: e, alan: u.Imaj + "@" + e, guncelleme: "rollback_completed", dagitim: "error", saglik: "healthy", kodlar: []int{200, 200, 200}}
	d := &Denetci{Dokploy: s, Docker: s, GHCR: s, Saglik: s}
	if r := d.GeriDonusDogrulama(t.Context(), u, plan.Urun{HedefOzet: "sha256:" + strings.Repeat("d", 64), OncekiOzet: e}); !r.Gecti {
		t.Errorf("%s", metin(r))
	}
}
