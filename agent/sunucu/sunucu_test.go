package sunucu

import (
	"cmp"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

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
	prod                                    string                 // GHCR :production; boşsa ozet
	gorevler                                []docker.Gorev         // boşsa ozet'te iki görev
	gorevAn                                 func(okuma int) string // doluysa görevin okumadaki sağlığı; boş metin: healthy
	gorevOkuma                              int
	sayfa                                   func() (string, error) // nil ise kaynakSHA
}

var kaynakSHA = strings.Repeat("c", 40)

// yanitsiz sahte sitenin bağlantıyı kurup yanıt vermediği denemedir.
const yanitsiz = -1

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
	if s.gorevOkuma++; s.gorevAn != nil {
		g := docker.Gorev{Ozet: s.ozet, Saglik: cmp.Or(s.gorevAn(s.gorevOkuma), "healthy")}
		if g.Saglik == docker.KapYok {
			g.Ozet = ""
		}
		return []docker.Gorev{g, {Ozet: s.ozet, Saglik: cmp.Or(s.saglik, "healthy")}}, nil
	}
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
	if s.kodlar[s.n-1] == yanitsiz {
		return 0, ErrYanitYok
	}
	return s.kodlar[s.n-1], nil
}
func (s *sahte) Derleme(context.Context, string) (string, error) {
	if s.sayfa != nil {
		return s.sayfa()
	}
	return kaynakSHA, nil
}
func (s *sahte) ProductionKonusu(context.Context, string) (string, error) {
	return "x (toplu 7)", s.izHatasi
}

func metin(r Sonuc) string { return rapor.Ozet(r.Satirlar) }

func TestDogrulamaDusenDenetimler(t *testing.T) {
	u, _ := politika.UrunBul("skymail-frontend")
	h := "sha256:" + strings.Repeat("d", 64)
	p := plan.Urun{KaynakSHA: kaynakSHA, HedefOzet: h, OncekiOzet: "sha256:" + strings.Repeat("e", 64)}
	iyi := func() *sahte {
		return &sahte{ozet: h, alan: u.Imaj + "@" + h, guncelleme: "completed", dagitim: "done", saglik: "healthy", kodlar: []int{200, 200, 200}}
	}
	d := func(s *sahte) *Denetci { return &Denetci{Dokploy: s, Docker: s, GHCR: s, Saglik: s, Isaret: s, Iz: s} }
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
	p := plan.Urun{KaynakSHA: kaynakSHA, HedefOzet: h, OncekiOzet: "sha256:" + strings.Repeat("e", 64)}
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
		r := (&Denetci{Dokploy: s, Docker: s, GHCR: s, Saglik: s, Isaret: s, Iz: s}).Dogrulama(t.Context(), u, p, 7, tc.golge)
		if r.Gecti != tc.gecti || !strings.Contains(metin(r), tc.ileti) {
			t.Errorf("%+v: geçti=%v\n%s", tc, r.Gecti, metin(r))
		}
	}
}

// Canlıda bir kaynağın o an okunamaması iyi bir yayını düşürmez.
func TestCanlidaOkunamayanKaynak(t *testing.T) {
	u, _ := politika.UrunBul("skymail-frontend")
	h, e := "sha256:"+strings.Repeat("d", 64), "sha256:"+strings.Repeat("e", 64)
	p := plan.Urun{KaynakSHA: kaynakSHA, HedefOzet: h, OncekiOzet: e}
	iyi := func(ozet string) *sahte {
		return &sahte{ozet: ozet, alan: u.Imaj + "@" + ozet, guncelleme: "completed", dagitim: "done", saglik: "healthy", kodlar: []int{200, 200, 200}}
	}
	d := func(s *sahte) *Denetci { return &Denetci{Dokploy: s, Docker: s, GHCR: s, Saglik: s, Isaret: s, Iz: s} }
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

// Ön yüzün sayfası plandaki kaynak commit'ten derlenmiş olmalı; iki kez art arda görülür.
func TestDerlemeIsareti(t *testing.T) {
	kaynak, eski := strings.Repeat("a", 40), strings.Repeat("b", 40)
	sayfa := func(derleme string) string {
		return `<script src="/_next/static/chunks/main.js?dpl=` + derleme + `"></script>`
	}
	for ad, tc := range map[string]struct {
		govdeler []string // sırayla; sonuncusu yinelenir
		kod      int
		gecti    bool
		neden    string
	}{
		"kaynak":              {[]string{sayfa(kaynak)}, 200, true, ""},
		"önce eski görev":     {[]string{sayfa(eski), sayfa(kaynak)}, 200, true, ""},
		"karışık, sonra yeni": {[]string{sayfa(kaynak), sayfa(eski), sayfa(kaynak)}, 200, true, ""},
		"hep eski":            {[]string{sayfa(eski)}, 200, false, "başka bir derlemenin"},
		"işaret yok":          {[]string{"<html></html>"}, 200, false, "işaret yok"},
		"sayfa düşüyor":       {[]string{sayfa(kaynak)}, 500, false, "sayfa açılmadı"},
		"yönlendiriyor":       {[]string{sayfa(kaynak)}, 302, false, "sayfa açılmadı"},
	} {
		t.Run(ad, func(t *testing.T) {
			n := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.kod == 302 {
					w.Header().Set("Location", "/baska")
				}
				w.WriteHeader(tc.kod)
				_, _ = w.Write([]byte(tc.govdeler[min(n, len(tc.govdeler)-1)]))
				n++
			}))
			defer srv.Close()
			x := &toplayici{adim: "dogrulama", urun: "u", s: Sonuc{Gecti: true}}
			(&Denetci{Isaret: HTTPSaglik{}}).derlemeIsareti(t.Context(), x, politika.Urun{Isaretli: srv.URL}, kaynak)
			if x.s.Gecti != tc.gecti || !strings.Contains(metin(x.s), tc.neden) || n > 9 {
				t.Fatalf("geçti %v, istek %d: %s", x.s.Gecti, n, metin(x.s))
			}
			for _, s := range x.s.Satirlar {
				if rapor.Temiz(s.Ileti) != nil {
					t.Errorf("izinsiz ileti %q", s.Ileti)
				}
			}
		})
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
		d := &Denetci{Dokploy: &s, Docker: &s, GHCR: &s, Saglik: &s, Isaret: &s}
		r := d.Hazirlik(t.Context(), u, plan.Urun{OncekiOzet: onceki, HedefOzet: tc.hedef}, false)
		if r.Gecti != tc.gecti || r.Gecici != tc.gecici || r.Kosan != tc.kosan {
			t.Errorf("%s: geçti=%v geçici=%v koşan=%s\n%s", ad, r.Gecti, r.Gecici, r.Kosan, metin(r))
		}
	}
}

// Siteye bağlanılamaması sitenin yanlış yanıt vermesinden ayrıdır: canlıda ilki geçici, ikincisi düşüştür. Yayından önce
// sayfada herhangi bir derlemenin işareti yeter.
func TestDisOnceBaglanti(t *testing.T) {
	u, _ := politika.UrunBul("skymail-frontend")
	iyi := []int{200, 200, 200}
	sayfa := func(isaret string, err error) func() (string, error) {
		return func() (string, error) { return isaret, err }
	}
	for ad, tc := range map[string]struct {
		kodlar        []int
		sayfa         func() (string, error)
		gecti, gecici bool
	}{
		"sağlıklı":               {iyi, nil, true, false},
		"bağlanılamıyor":         {nil, nil, false, true},
		"üçüncüde bağlanılamadı": {[]int{200, 200}, nil, false, true},
		"503":                    {[]int{503, 503, 503, 503, 503, 503, 503, 503, 503}, nil, false, false},
		"sayfada işaret yok":     {iyi, sayfa("", nil), false, false},
		"sayfa 500":              {iyi, sayfa("", &YanitHatasi{500}), false, false},
		"sayfaya bağlanılamıyor": {iyi, sayfa("", errors.New("dial tcp 192.0.2.1:443")), false, true},
		"yanıt gelmiyor":         {slices.Repeat([]int{yanitsiz}, 9), nil, false, false},
		"bir kez yanıt gelmedi":  {[]int{200, 200, yanitsiz, 200, 200, 200}, nil, true, false},
		"yanıtsız, sonra kopuk":  {[]int{yanitsiz, yanitsiz}, nil, false, true},
		"sayfa yanıt vermiyor":   {iyi, sayfa("", ErrYanitYok), false, false},
	} {
		s := &sahte{kodlar: tc.kodlar, sayfa: tc.sayfa}
		r := (&Denetci{Saglik: s, Isaret: s}).YazimOncesi(t.Context(), u, plan.Urun{})
		if r.Gecti != tc.gecti || r.Gecici != tc.gecici {
			t.Errorf("%s: geçti=%v geçici=%v", ad, r.Gecti, r.Gecici)
		}
		for _, x := range r.Satirlar {
			if rapor.Temiz(x.Ileti) != nil {
				t.Errorf("%s: izinsiz ileti %q", ad, x.Ileti)
			}
		}
	}
	// Denetçisi olmayan denetim geçmiş sayılmaz.
	for _, d := range []*Denetci{{}, {Saglik: &sahte{kodlar: iyi}}} {
		if r := d.YazimOncesi(t.Context(), u, plan.Urun{}); r.Gecti || r.Gecici {
			t.Error("denetçisiz geçti")
		}
	}
}

// Düzeltme yayınında site zaten bozuktur: görevlerin ve sitenin sağlığı bilgi olarak yazılır, yayını durdurmaz. İmajla ve
// Dokploy ayarıyla ilgili kapılar aynen kalır; yayından sonraki denetimler de. İşaretsiz planda hiçbiri geçmez.
func TestDuzeltmeYayini(t *testing.T) {
	u, _ := politika.UrunBul("skymail-frontend")
	eski, dusen, yeni := "sha256:"+strings.Repeat("e", 64), "sha256:"+strings.Repeat("f", 64), "sha256:"+strings.Repeat("d", 64)
	etiket, kotu503 := u.Imaj+":production", []int{503, 503, 503, 503, 503, 503, 503, 503, 503}
	for ad, tc := range map[string]struct {
		s     sahte
		gecti bool
		kosan string
	}{
		"site 503":              {sahte{ozet: eski, saglik: "healthy", kodlar: kotu503}, true, eski},
		"yalnız görev bozuk":    {sahte{ozet: eski, saglik: "unhealthy", kodlar: []int{200, 200, 200}}, true, eski},
		"görev sağlıksız":       {sahte{ozet: eski, saglik: "unhealthy", kodlar: kotu503}, true, eski},
		"görev başlıyor":        {sahte{ozet: eski, saglik: "starting", kodlar: kotu503}, true, eski},
		"görev yok":             {sahte{ozet: eski, gorevler: []docker.Gorev{}, kodlar: kotu503}, true, eski},
		"görev açılıp düşüyor":  {sahte{ozet: eski, gorevler: []docker.Gorev{{Saglik: docker.KapYok}}, kodlar: kotu503}, true, eski},
		"görevler iki özette":   {sahte{ozet: eski, gorevler: []docker.Gorev{{Ozet: eski, Saglik: "healthy"}, {Ozet: yeni, Saglik: "healthy"}}, kodlar: kotu503}, false, ""},
		"imaj alanı başkasında": {sahte{ozet: eski, alan: "ghcr.io/skylab-kulubu/baska:production", kodlar: kotu503}, false, eski},
		"docker okunamıyor":     {sahte{ozet: eski, dockerHatasi: errors.New("docker: yok"), kodlar: kotu503}, false, eski},
		"araya yayın girmiş":    {sahte{ozet: eski, prod: yeni, kodlar: kotu503}, false, eski},
		"görev yok, alan sabit": {sahte{ozet: eski, prod: dusen, gorevler: []docker.Gorev{}, alan: u.Imaj + "@" + eski, kodlar: kotu503}, true, eski},
	} {
		for _, duzeltme := range []bool{true, false} {
			s := tc.s
			if s.prod == "" {
				s.prod = eski
			}
			if s.alan == "" {
				s.alan = etiket
			}
			d := &Denetci{Dokploy: &s, Docker: &s, GHCR: &s, Saglik: &s, Isaret: &s}
			onceki := eski
			if s.prod == dusen { // önceki yayın geri alınmış
				onceki = dusen
			}
			r := d.Hazirlik(t.Context(), u, plan.Urun{OncekiOzet: onceki, HedefOzet: yeni, Duzeltme: duzeltme}, false)
			if gecti := tc.gecti && duzeltme; r.Gecti != gecti || r.Gecti && r.Gecici || duzeltme && r.Kosan != tc.kosan {
				t.Errorf("%s, düzeltme=%v: geçti=%v geçici=%v koşan=%s\n%s", ad, duzeltme, r.Gecti, r.Gecici, r.Kosan, metin(r))
			}
			for _, x := range r.Satirlar {
				if rapor.Temiz(x.Ileti) != nil || r.Gecti && (x.Sonuc == rapor.Kaldi || x.Sonuc == rapor.Bekle) {
					t.Errorf("%s: satır %v", ad, x)
				}
			}
		}
	}
	// İşaret yalnız ölçülen sağlık kötüyse geçerlidir. Bağlanılamayan site ölçülmemiştir, çağıran bekler.
	for ad, tc := range map[string]struct {
		kodlar         []int
		isaret, gecici bool
	}{
		"sağlıklı, işaretli":        {[]int{200, 200, 200}, true, false},
		"sağlıklı, işaretsiz":       {[]int{200, 200, 200}, false, false},
		"bağlanılamıyor, işaretli":  {nil, true, true},
		"bağlanılamıyor, işaretsiz": {nil, false, true},
	} {
		s := &sahte{ozet: eski, prod: eski, alan: etiket, saglik: "healthy", kodlar: tc.kodlar}
		r := (&Denetci{Dokploy: s, Docker: s, GHCR: s, Saglik: s, Isaret: s}).Hazirlik(t.Context(), u, plan.Urun{OncekiOzet: eski, HedefOzet: yeni, Duzeltme: tc.isaret}, false)
		if r.Gecti != (!tc.isaret && !tc.gecici) || r.Gecici != tc.gecici {
			t.Errorf("%s: geçti=%v geçici=%v\n%s", ad, r.Gecti, r.Gecici, metin(r))
		}
		for _, x := range r.Satirlar {
			if rapor.Temiz(x.Ileti) != nil {
				t.Errorf("%s: izinsiz ileti %q", ad, x.Ileti)
			}
		}
	}
	// Bağlantıyı kuran ama yanıt vermeyen site ölçülmüştür: düzeltme çıkar, olağan yayın çıkmaz.
	for _, duzeltme := range []bool{true, false} {
		s := &sahte{ozet: eski, prod: eski, alan: etiket, saglik: "healthy", kodlar: slices.Repeat([]int{yanitsiz}, 9)}
		r := (&Denetci{Dokploy: s, Docker: s, GHCR: s, Saglik: s, Isaret: s}).Hazirlik(t.Context(), u, plan.Urun{OncekiOzet: eski, HedefOzet: yeni, Duzeltme: duzeltme}, false)
		if r.Gecti != duzeltme || r.Gecici {
			t.Errorf("yanıtsız site, düzeltme=%v: geçti=%v geçici=%v\n%s", duzeltme, r.Gecti, r.Gecici, metin(r))
		}
	}
	p := plan.Urun{Ad: u.Ad, OncekiOzet: eski, HedefOzet: yeni, KaynakSHA: kaynakSHA, Duzeltme: true}
	s := &sahte{ozet: yeni, alan: u.Imaj + "@" + yeni, guncelleme: "completed", dagitim: "done", saglik: "healthy", kodlar: kotu503}
	d := &Denetci{Dokploy: s, Docker: s, GHCR: s, Saglik: s, Isaret: s, Iz: s}
	if r := d.Dogrulama(t.Context(), u, p, 7, false); r.Gecti {
		t.Error("yayından sonraki sağlık denetimi de bilgi sayıldı")
	}
}

// DisariYok yalnız sunucudaki her şey yerindeyken ve sitenin hiç kötü yanıtı yokken doğrudur.
func TestDisariYok(t *testing.T) {
	u, _ := politika.UrunBul("skymail-frontend")
	yeni := "sha256:" + strings.Repeat("d", 64)
	iyi, kopuk := []int{200, 200, 200}, func() (string, error) { return "", errors.New("dial tcp 192.0.2.1:443") }
	for ad, tc := range map[string]struct {
		s   sahte
		bek bool
	}{
		"site hiç yok":                {sahte{sayfa: kopuk}, true},
		"yalnız sayfa yok":            {sahte{kodlar: iyi, sayfa: kopuk}, true},
		"sağlık yok, sayfa eski":      {sahte{sayfa: func() (string, error) { return "baska", nil }}, false},
		"sağlık 503, sayfa yok":       {sahte{kodlar: []int{503, 503, 503, 503, 503, 503, 503, 503, 503}, sayfa: kopuk}, false},
		"görev sağlıksız, site yok":   {sahte{saglik: "unhealthy", sayfa: kopuk}, false},
		"dağıtım sürüyor, site yok":   {sahte{dagitim: "running", sayfa: kopuk}, false},
		"sunucu okunamıyor, site yok": {sahte{dockerHatasi: errors.New("docker: yok"), sayfa: kopuk}, false},
		"her şey yerinde":             {sahte{kodlar: iyi}, false},
	} {
		s := tc.s
		s.ozet, s.alan, s.guncelleme = yeni, u.Imaj+"@"+yeni, "completed"
		if s.dagitim == "" {
			s.dagitim = "done"
		}
		if s.saglik == "" {
			s.saglik = "healthy"
		}
		d := &Denetci{Dokploy: &s, Docker: &s, GHCR: &s, Saglik: &s, Isaret: &s, Iz: &s}
		if r := d.Dogrulama(t.Context(), u, plan.Urun{HedefOzet: yeni, KaynakSHA: kaynakSHA}, 7, false); r.DisariYok != tc.bek {
			t.Errorf("%s: %v\n%s", ad, r.DisariYok, metin(r))
		}
	}
}

// asiliSite bağlantıyı kurar ama yanıt vermez; her deneme HTTPSaglik'ın zaman aşımı kadar sürer.
type asiliSite struct{ saglik, sayfa int }

func (s *asiliSite) Kod(context.Context, string) (int, error) {
	s.saglik++
	time.Sleep(15 * time.Second)
	return 0, ErrYanitYok
}

func (s *asiliSite) Derleme(context.Context, string) (string, error) {
	s.sayfa++
	time.Sleep(15 * time.Second)
	return "", ErrYanitYok
}

// Yayından sonra site asılı kalırsa dokuz denemelik tek bir denetim yeter, geri dönüş sayfa denetimini beklemez. Gölgede
// kimse beklemediği için ikisi de yazılır.
func TestAsiliSiteSuresi(t *testing.T) {
	u, _ := politika.UrunBul("skymail-frontend")
	yeni := "sha256:" + strings.Repeat("d", 64)
	const denetim = 9*15*time.Second + 8*5*time.Second
	for golge, want := range map[bool]struct {
		sayfa int
		sure  time.Duration
	}{false: {0, denetim}, true: {9, 2 * denetim}} {
		synctest.Test(t, func(t *testing.T) {
			s := &sahte{ozet: yeni, alan: u.Imaj + "@" + yeni, guncelleme: "completed", dagitim: "done", saglik: "healthy"}
			site := &asiliSite{}
			d := &Denetci{Dokploy: s, Docker: s, GHCR: s, Saglik: site, Isaret: site, Iz: s, SaglikAraligi: 5 * time.Second}
			bas := time.Now()
			r := d.Dogrulama(t.Context(), u, plan.Urun{HedefOzet: yeni, KaynakSHA: kaynakSHA}, 7, golge)
			if sure := time.Since(bas); r.Gecti || r.Gecici || site.saglik != 9 || site.sayfa != want.sayfa || sure != want.sure {
				t.Errorf("gölge=%v: geçti=%v geçici=%v, %d sağlık ve %d sayfa denemesi, %s", golge, r.Gecti, r.Gecici, site.saglik, site.sayfa, sure)
			}
		})
	}
}

// Yeniden başlayan görev kendi başına arıza değildir: kısa süre yeniden okunur. Açılırsa ve site de sağlıklıysa düzeltme
// işareti geçersizdir, açılamazsa geçerlidir.
func TestDuzeltmeYenidenBaslayanGorev(t *testing.T) {
	u, _ := politika.UrunBul("skymail-frontend")
	eski, yeni := "sha256:"+strings.Repeat("e", 64), "sha256:"+strings.Repeat("d", 64)
	sonra := func(ilk, son string, n int) func(int) string {
		return func(okuma int) string {
			if okuma <= n {
				return ilk
			}
			return son
		}
	}
	for ad, tc := range map[string]struct {
		an       func(int) string
		duzeltme bool
		gecti    bool
		gecici   bool
		okuma    int
	}{
		"sağlık denetimi başlıyor, açıldı": {sonra("starting", "", 5), true, false, false, 6},
		"kabı açık değil, açıldı":          {sonra(docker.KapYok, "", 5), true, false, false, 6},
		"son okumada açıldı":               {sonra("starting", "", acilisDenemesi), true, false, false, acilisDenemesi + 1},
		"hep başlıyor":                     {sonra("starting", "", 99), true, true, false, acilisDenemesi + 1},
		"kabı hiç açılmıyor":               {sonra(docker.KapYok, "", 99), true, true, false, acilisDenemesi + 1},
		"açılırken sağlıksız":              {sonra("starting", "unhealthy", 2), true, true, false, 3},
		"zaten sağlıksız":                  {sonra("unhealthy", "", 1), true, true, false, 1},
		"olağan yayın beklemez":            {sonra("starting", "", 1), false, false, true, 1},
	} {
		s := &sahte{ozet: eski, alan: u.Imaj + ":production", gorevAn: tc.an, kodlar: []int{200, 200, 200}}
		r := (&Denetci{Dokploy: s, Docker: s, GHCR: s, Saglik: s, Isaret: s}).Hazirlik(t.Context(), u, plan.Urun{OncekiOzet: eski, HedefOzet: yeni, Duzeltme: tc.duzeltme}, false)
		if r.Gecti != tc.gecti || r.Gecici != tc.gecici || s.gorevOkuma != tc.okuma {
			t.Errorf("%s: geçti=%v geçici=%v, %d okuma\n%s", ad, r.Gecti, r.Gecici, s.gorevOkuma, metin(r))
		}
	}
	// Yanında sağlıksız bir görev varsa arıza ölçülmüştür, beklenmez.
	bozuk := &sahte{ozet: eski, alan: u.Imaj + ":production", saglik: "unhealthy", gorevAn: sonra("starting", "", 99), kodlar: []int{200, 200, 200}}
	if r := (&Denetci{Dokploy: bozuk, Docker: bozuk, GHCR: bozuk, Saglik: bozuk, Isaret: bozuk}).Hazirlik(t.Context(), u, plan.Urun{OncekiOzet: eski, HedefOzet: yeni, Duzeltme: true}, false); !r.Gecti || bozuk.gorevOkuma != 1 {
		t.Errorf("biri sağlıksız: %d okuma\n%s", bozuk.gorevOkuma, metin(r))
	}
	// Beklerken iş iptal edilirse görevler ölçülmemiştir.
	ctx, iptal := context.WithCancel(t.Context())
	s := &sahte{ozet: eski, alan: u.Imaj + ":production", kodlar: []int{200, 200, 200}, gorevAn: func(int) string { iptal(); return "starting" }}
	d := &Denetci{Dokploy: s, Docker: s, GHCR: s, Saglik: s, Isaret: s, SaglikAraligi: time.Hour}
	if r := d.Hazirlik(ctx, u, plan.Urun{OncekiOzet: eski, HedefOzet: yeni, Duzeltme: true}, false); r.Gecti || !r.Gecici {
		t.Errorf("iptal: %s", metin(r))
	}
}

// Bağlantı kurulup yanıt gelmemesi sitenin arızasıdır, bağlanamamak değildir.
func TestYanitYok(t *testing.T) {
	bekle := make(chan struct{})
	var asili, kopuk atomic.Bool
	site := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/yarim" { // Başlık gelir, gövde gelmez.
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			<-bekle
		}
		if asili.Load() {
			<-bekle
		}
	}))
	site.EnableHTTP2 = true
	site.StartTLS()
	t.Cleanup(site.Close)
	t.Cleanup(func() { close(bekle) })
	tasiyici := site.Client().Transport.(*http.Transport)
	tasiyici.DialContext = func(ctx context.Context, ag, adres string) (net.Conn, error) {
		if kopuk.Load() {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return new(net.Dialer).DialContext(ctx, ag, adres)
	}
	h := HTTPSaglik{HTTP: &http.Client{Transport: tasiyici, Timeout: 500 * time.Millisecond}}
	yanitYok := func(ad string, want bool, err error) {
		t.Helper()
		if err == nil || errors.Is(err, ErrYanitYok) != want {
			t.Errorf("%s: %v", ad, err)
		}
	}
	if kod, err := h.Kod(t.Context(), site.URL); err != nil || kod != 200 {
		t.Fatalf("%d %v", kod, err)
	}
	_, err := h.Derleme(t.Context(), site.URL+"/yarim")
	yanitYok("yarım sayfa", true, err)
	asili.Store(true)
	for range 2 {
		_, err = h.Kod(t.Context(), site.URL)
		yanitYok("asılı site", true, err)
		_, err = h.Derleme(t.Context(), site.URL)
		yanitYok("asılı sayfa", true, err)
	}
	ctx, iptal := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer iptal()
	_, err = h.Kod(ctx, site.URL)
	yanitYok("iş iptal edildi", false, err)
	// Önceki bağlantı açık kalsaydı ağ kesintisi asılı site gibi görünürdü.
	asili.Store(false)
	if _, err := h.Kod(t.Context(), site.URL); err != nil {
		t.Fatal(err)
	}
	asili.Store(true)
	kopuk.Store(true)
	_, err = h.Kod(t.Context(), site.URL)
	yanitYok("bağlantı zaman aşımı", false, err)
	kopuk.Store(false)
	_, err = h.Kod(t.Context(), "https://127.0.0.1:1")
	yanitYok("bağlantı reddedildi", false, err)
}

// Geri dönüşte yeniden dağıtım istenmemiş olabilir: son Dokploy kaydı düşen yayınındır, Swarm kendisi dönmüştür.
func TestGeriDonusDagitimsiz(t *testing.T) {
	u, _ := politika.UrunBul("skymail-frontend")
	e := "sha256:" + strings.Repeat("e", 64)
	s := &sahte{ozet: e, alan: u.Imaj + "@" + e, guncelleme: "rollback_completed", dagitim: "error", saglik: "healthy", kodlar: []int{200, 200, 200}}
	d := &Denetci{Dokploy: s, Docker: s, GHCR: s, Saglik: s, Isaret: s}
	if r := d.GeriDonusDogrulama(t.Context(), u, plan.Urun{HedefOzet: "sha256:" + strings.Repeat("d", 64), OncekiOzet: e}); !r.Gecti {
		t.Errorf("%s", metin(r))
	}
}

// Dış adresi olmayan üründe ajan bakmadığını yazar ve yalnız görevlere dayanır: hepsi beklenen özette ve kabın kendi sağlık
// denetiminden geçmiş olmalı. Sağlık denetimi olmayan kap kanıt değildir.
func TestDisAdresiOlmayanUrun(t *testing.T) {
	adresli, _ := politika.UrunBul("skymail-frontend")
	adressiz := adresli
	adressiz.Saglik, adressiz.SaglikKod, adressiz.Isaretli = "", 0, ""
	yeni, eski := "sha256:"+strings.Repeat("d", 64), "sha256:"+strings.Repeat("e", 64)
	p := plan.Urun{KaynakSHA: kaynakSHA, HedefOzet: yeni, OncekiOzet: eski}
	denetimler := map[string]struct {
		ozet string
		kos  func(*Denetci, politika.Urun) Sonuc
	}{
		"hazırlık":     {eski, func(d *Denetci, u politika.Urun) Sonuc { return d.Hazirlik(t.Context(), u, p, false) }},
		"yazım öncesi": {eski, func(d *Denetci, u politika.Urun) Sonuc { return d.YazimOncesi(t.Context(), u, p) }},
		"doğrulama":    {yeni, func(d *Denetci, u politika.Urun) Sonuc { return d.Dogrulama(t.Context(), u, p, 7, false) }},
		"geri dönüş":   {eski, func(d *Denetci, u politika.Urun) Sonuc { return d.GeriDonusDogrulama(t.Context(), u, p) }},
		"sonra":        {yeni, func(d *Denetci, u politika.Urun) Sonuc { return d.SaglikDenetimi(t.Context(), u) }},
	}
	for ad, x := range denetimler {
		for hal, tc := range map[string]struct {
			boz           func(*sahte)
			gecti, gecici bool
			ileti         string
		}{
			"sağlıklı":            {func(*sahte) {}, true, false, "2/2 görev sağlıklı"},
			"sağlıksız":           {func(s *sahte) { s.saglik = "unhealthy" }, false, false, "1/2 görev sağlıklı"},
			"sağlık denetimi yok": {func(s *sahte) { s.saglik = "yok" }, false, false, "1/2 görevin sağlık denetimi yok"},
			"görev yok":           {func(s *sahte) { s.gorevler = []docker.Gorev{} }, false, false, "koşan görev yok"},
			"görevler iki özette": {func(s *sahte) {
				s.gorevler = []docker.Gorev{{Ozet: eski, Saglik: "healthy"}, {Ozet: yeni, Saglik: "healthy"}}
			}, false, false, "beklenen özette değil"},
			"görev yeniden başlıyor": {func(s *sahte) { s.saglik = "starting" }, false, true, "sağlık denetimi başlıyor"},
			"docker okunamıyor":      {func(s *sahte) { s.dockerHatasi = errors.New("docker: yok") }, false, true, "okunamadı"},
		} {
			s := &sahteAdressiz{sahte{ozet: x.ozet, alan: adressiz.Imaj + "@" + x.ozet, guncelleme: "completed", dagitim: "done", saglik: "healthy"}}
			tc.boz(&s.sahte)
			r := x.kos(&Denetci{Dokploy: s, Docker: s, GHCR: s, Saglik: s, Isaret: s, Iz: s}, adressiz)
			if r.Gecti != tc.gecti || r.Gecici != tc.gecici || !strings.Contains(metin(r), tc.ileti) {
				t.Errorf("%s, %s: geçti=%v geçici=%v\n%s", ad, hal, r.Gecti, r.Gecici, metin(r))
			}
			if tc.gecti && !strings.Contains(metin(r), "dış sağlık denetlenmedi") {
				t.Errorf("%s: dış sağlığa bakılmadığı yazılmadı\n%s", ad, metin(r))
			}
			if s.n != 0 || strings.Contains(metin(r), "dış sağlık 3/3") {
				t.Errorf("%s, %s: boş adrese istek gitti", ad, hal)
			}
			for _, satir := range r.Satirlar {
				if rapor.Temiz(satir.Ileti) != nil {
					t.Errorf("izinsiz ileti %q", satir.Ileti)
				}
			}
		}
		// Adresi olan üründe kabın sağlık denetiminin olmaması bugünkü gibi yeter: site dışarıdan ölçülür.
		s := &sahte{ozet: x.ozet, alan: adresli.Imaj + "@" + x.ozet, guncelleme: "completed", dagitim: "done", saglik: "yok", kodlar: []int{200, 200, 200}}
		if r := x.kos(&Denetci{Dokploy: s, Docker: s, GHCR: s, Saglik: s, Isaret: s, Iz: s}, adresli); !r.Gecti || strings.Contains(metin(r), "denetlenmedi") {
			t.Errorf("%s, adresli ürün:\n%s", ad, metin(r))
		}
	}
	// Düzeltme yayını yalnız ölçülen sağlık kötüyse çıkar; burada ölçülen, görevlerdir.
	p.Duzeltme = true
	for saglik, gecti := range map[string]bool{"healthy": false, "unhealthy": true, "yok": true} {
		s := &sahte{ozet: eski, alan: adressiz.Imaj + "@" + eski, saglik: saglik}
		r := (&Denetci{Dokploy: s, Docker: s, GHCR: s}).Hazirlik(t.Context(), adressiz, p, false)
		if r.Gecti != gecti || r.Gecici {
			t.Errorf("düzeltme, %s: geçti=%v geçici=%v\n%s", saglik, r.Gecti, r.Gecici, metin(r))
		}
	}
}

// sahteAdressiz docker okunamadığında görev listesini de vermez.
type sahteAdressiz struct{ sahte }

func (s *sahteAdressiz) KosanGorevler(ctx context.Context, u, i string) ([]docker.Gorev, error) {
	if s.dockerHatasi != nil {
		return nil, s.dockerHatasi
	}
	return s.sahte.KosanGorevler(ctx, u, i)
}
