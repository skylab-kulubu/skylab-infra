package sunucu

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

const (
	son0, goc1, goc2, yasak1 = "20261226040000", "20261228100000", "20261228110000", "20261228120000"
	gb                       = int64(1) << 30
	mb                       = int64(1) << 20
)

// sahteGoc bir veritabanı ve onu çalıştıran sunucudur. var_ nesneleri yerinde olan göçlerdir (doğrulama sorgusu = sürüm).
type sahteGoc struct {
	kayitlar        []veritabani.GocKaydi // sırayla okunur, sonuncusu kalır
	var_            map[string]bool
	mesgul          veritabani.Mesguliyet
	boylar          map[string]int64 // tablo → bayt; "" bütün veritabanı
	eksik           int
	indeks          veritabani.Indeksler
	servis, dokploy bool
	pay             time.Duration
	bos             int64
	dolu            bool // ortak kilit
	hata            map[string]error
	okuma           int
	mesgulTablolar  []string
}

func iyiGoc() *sahteGoc {
	return &sahteGoc{kayitlar: []veritabani.GocKaydi{{Surum: son0}}, var_: map[string]bool{}, boylar: map[string]int64{"mail_queue": 40 * mb, "": 500 * mb},
		servis: true, dokploy: true, pay: 90 * time.Second, bos: 40 * gb, hata: map[string]error{}}
}

func (s *sahteGoc) GocKaydi(_ context.Context, vt, kilit string) (veritabani.GocKaydi, error) {
	if vt != "skynotify" || kilit != "skynotify-backend migrations" {
		return veritabani.GocKaydi{}, errors.New("yanlış veritabanı")
	}
	s.okuma++
	return s.kayitlar[min(s.okuma, len(s.kayitlar))-1], s.hata["kayit"]
}

func (s *sahteGoc) Dogrula(_ context.Context, _, sorgu string) (bool, error) {
	return s.var_[sorgu], s.hata["dogrula"]
}

func (s *sahteGoc) Mesgul(_ context.Context, _ string, tablolar []string) (veritabani.Mesguliyet, error) {
	s.mesgulTablolar = tablolar
	return s.mesgul, s.hata["mesgul"]
}

func (s *sahteGoc) TabloBoylari(_ context.Context, _ string, tablolar []string) (veritabani.Boylar, error) {
	b := veritabani.Boylar{Eksik: s.eksik}
	if len(tablolar) == 0 {
		tablolar = []string{""}
	}
	for _, t := range tablolar {
		b.Toplam += s.boylar[t]
		b.EnBuyuk = max(b.EnBuyuk, s.boylar[t])
	}
	return b, s.hata["boy"]
}

func (s *sahteGoc) Indeksler(context.Context, string) (veritabani.Indeksler, error) {
	return s.indeks, s.hata["indeks"]
}

type sahteGocDokploy struct{ *sahteGoc }

func (s sahteGocDokploy) OrtamdaMi(_ context.Context, _, ad, deger string) (bool, error) {
	return s.dokploy && ad == "DATABASE_MIGRATIONS_MODE" && deger == "apply", s.hata["dokploy"]
}

type sahteGocDocker struct{ *sahteGoc }

func (s sahteGocDocker) OrtamdaMi(_ context.Context, _, ad, deger string) (bool, error) {
	return s.servis && ad == "DATABASE_MIGRATIONS_MODE" && deger == "apply", s.hata["docker"]
}

func (s sahteGocDocker) SaglikPayi(context.Context, string) (time.Duration, error) {
	return s.pay, s.hata["pay"]
}

func (s sahteGocDocker) KokDizin(context.Context) (string, error) {
	return "/var/lib/docker", s.hata["kok"]
}

func (s *sahteGoc) kaynaklar() *GocKaynaklari {
	return &GocKaynaklari{Veritabani: s, Dokploy: sahteGocDokploy{s}, Docker: sahteGocDocker{s},
		BosAlan: func(string) (int64, error) { return s.bos, nil }, KilitBos: func() bool { return !s.dolu },
		DokumHazir: func() error { return s.hata["dokum"] }}
}

func gocPlani() plan.Urun {
	return plan.Urun{Gocler: &plan.Gocler{ProductionSon: son0,
		Yeni:  []plan.Goc{{Surum: goc1, Kilit: []string{"mail_queue"}, Dogrulama: goc1}, {Surum: goc2, Kilit: []string{"mail_queue"}, Dogrulama: goc2}},
		Yasak: []plan.YasakGoc{{Surum: yasak1, Dogrulama: yasak1}}}}
}

func temizMi(t *testing.T, r Sonuc) {
	t.Helper()
	for _, x := range r.Satirlar {
		if rapor.Temiz(x.Ileti) != nil || x.Ileti == rapor.GizliIleti {
			t.Errorf("izinsiz ileti %q", x.Ileti)
		}
	}
}

func TestGocOncesi(t *testing.T) {
	u, _ := politika.UrunBul("skynotify-backend")
	ag := errors.New("Postgres: 55P03 canceling statement")
	for ad, d := range map[string]struct {
		boz           func(s *sahteGoc, p *plan.Gocler)
		gecti, gecici bool
		metin         string
	}{
		"her şey yerinde": {func(*sahteGoc, *plan.Gocler) {}, true, false, "2 göç yaklaşık 4s sürer, sağlık denetimi 1m30s tanıyor"},
		"göç taşımayan yayın": {func(s *sahteGoc, p *plan.Gocler) {
			p.Yeni, s.servis, s.bos, s.mesgul = nil, false, 0, veritabani.Mesguliyet{UzunIslem: 1}
		}, true, false, "uygulanacak göç yok"},
		"ilk göç önceki denemede uygulanmış": {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Surum, s.var_[goc1] = goc1, true }, true, false, "1 göçü önceki bir denemede"},
		"bütün göçler uygulanmış": {func(s *sahteGoc, _ *plan.Gocler) {
			s.kayitlar[0].Surum, s.var_[goc1], s.var_[goc2] = goc2, true, true
		}, true, false, "uygulanacak göç yok"},
		"sağlık denetimi yok": {func(s *sahteGoc, _ *plan.Gocler) { s.pay = 0 }, true, false, "sağlık denetimi yok"},
		"tablo henüz yok":     {func(s *sahteGoc, _ *plan.Gocler) { s.eksik = 1 }, true, false, "1 tablo henüz yok"},
		"göç az önce bitti": {func(s *sahteGoc, _ *plan.Gocler) {
			s.kayitlar = []veritabani.GocKaydi{{Surum: son0, Kirli: true}, {Surum: son0}}
		}, true, false, "ve temiz"},

		"kayıt başka sürümde":            {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Surum = "20261227000000" }, false, false, "göçlerinden biri de değil"},
		"kayıt eski":                     {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Surum = "20261201000000" }, false, false, "göçlerinden biri de değil"},
		"yarıda kalmış göç":              {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Kirli = true }, false, false, "yarıda kalmış (dirty)"},
		"göç koşuyor":                    {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Kirli, s.kayitlar[0].KilitTutan = true, 1 }, false, true, "göç sürüyor"},
		"yeni göçün nesnesi zaten var":   {func(s *sahteGoc, _ *plan.Gocler) { s.var_[goc2] = true }, false, false, "nesneleri veritabanında"},
		"uygulanmış göçün nesnesi yok":   {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Surum = goc1 }, false, false, "nesneleri yerinde değil"},
		"yasak göç uygulanmış":           {func(s *sahteGoc, _ *plan.Gocler) { s.var_[yasak1] = true }, false, false, "yasak göç " + yasak1 + " veritabanında"},
		"yasak göç, yayın göç taşımıyor": {func(s *sahteGoc, p *plan.Gocler) { p.Yeni, s.var_[yasak1] = nil, true }, false, false, "yasak göç"},
		"göç kipi serviste kapalı":       {func(s *sahteGoc, _ *plan.Gocler) { s.servis = false }, false, false, "DATABASE_MIGRATIONS_MODE hem serviste"},
		"göç kipi Dokploy'da kapalı":     {func(s *sahteGoc, _ *plan.Gocler) { s.dokploy = false }, false, false, "DATABASE_MIGRATIONS_MODE hem serviste"},
		"uzun açık işlem":                {func(s *sahteGoc, _ *plan.Gocler) { s.mesgul.UzunIslem = 1 }, false, true, "göçü bekletecek iş var"},
		"tabloda eski kilit":             {func(s *sahteGoc, _ *plan.Gocler) { s.mesgul.EskiKilit = 2 }, false, true, "tablolarda 2 eski kilit"},
		"indeks kuruluyor":               {func(s *sahteGoc, _ *plan.Gocler) { s.indeks.Kurulan = 1 }, false, true, "1 indeks o an kuruluyor"},
		"tamamlanmamış indeks":           {func(s *sahteGoc, _ *plan.Gocler) { s.indeks.Gecersiz = []string{"i"} }, false, false, "1 tamamlanmamış indeks"},
		"disk dar":                       {func(s *sahteGoc, _ *plan.Gocler) { s.bos = 14 * gb }, false, false, "diskte 14 GB boş"},
		"döküm alınamaz":                 {func(s *sahteGoc, _ *plan.Gocler) { s.hata["dokum"] = ag }, false, false, "yayın öncesi döküm alınamaz"},
		"süre yetmez":                    {func(s *sahteGoc, _ *plan.Gocler) { s.boylar["mail_queue"] = 900 * mb }, false, false, "elle yayınlanır"},
		"muaf göç, büyük tablo":          {func(s *sahteGoc, p *plan.Gocler) { p.Yeni[0].Agir, s.boylar["mail_queue"] = true, 65*mb }, false, false, "kilit kurallarından muaf"},
		"muaf göç, başlığı yok":          {func(s *sahteGoc, p *plan.Gocler) { p.Yeni[0].Agir, p.Yeni[0].Kilit = true, nil }, false, false, "kilit kurallarından muaf"},
		"kayıt okunamıyor":               {func(s *sahteGoc, _ *plan.Gocler) { s.hata["kayit"] = ag }, false, true, "Postgres 55P03"},
		"doğrulama okunamıyor":           {func(s *sahteGoc, _ *plan.Gocler) { s.hata["dogrula"] = ag }, false, true, "doğrulanamadı"},
		"işlemler okunamıyor":            {func(s *sahteGoc, _ *plan.Gocler) { s.hata["mesgul"] = ag }, false, true, "açık işlemler okunamadı"},
		"boylar okunamıyor":              {func(s *sahteGoc, _ *plan.Gocler) { s.hata["boy"] = ag }, false, true, "tablo boyları okunamadı"},
		"indeksler okunamıyor":           {func(s *sahteGoc, _ *plan.Gocler) { s.hata["indeks"] = ag }, false, true, "indeksler okunamadı"},
		"sağlık payı okunamıyor":         {func(s *sahteGoc, _ *plan.Gocler) { s.hata["pay"] = ag }, false, true, "sağlık denetiminin süresi"},
		"disk okunamıyor":                {func(s *sahteGoc, _ *plan.Gocler) { s.hata["kok"] = ag }, false, true, "boş disk okunamadı"},
		"Dokploy ortamı okunamıyor":      {func(s *sahteGoc, _ *plan.Gocler) { s.hata["dokploy"] = ag }, false, true, "göç kipi okunamadı"},
	} {
		t.Run(ad, func(t *testing.T) {
			s, p := iyiGoc(), gocPlani()
			d.boz(s, p.Gocler)
			r := (&Denetci{Dokploy: &sahte{}, Goc: s.kaynaklar()}).GocOncesi(t.Context(), u, p, "hazirlik", false)
			if r.Gecti != d.gecti || r.Gecici != d.gecici || !strings.Contains(metin(r), d.metin) {
				t.Fatalf("geçti %v geçici %v\n%s", r.Gecti, r.Gecici, metin(r))
			}
			temizMi(t, r)
		})
	}
}

// Kilit başlığı olmayan tek bir göç varsa bütün tablolara bakılır.
func TestGocKilitTablolari(t *testing.T) {
	u, _ := politika.UrunBul("skynotify-backend")
	s, p := iyiGoc(), gocPlani()
	d := &Denetci{Dokploy: &sahte{}, Goc: s.kaynaklar()}
	p.Gocler.Yeni[1].Kilit = []string{"mail_queue", "mail_accounts"}
	if d.GocOncesi(t.Context(), u, p, "hazirlik", false); strings.Join(s.mesgulTablolar, " ") != "mail_accounts mail_queue" {
		t.Fatalf("tablolar %q", s.mesgulTablolar)
	}
	p.Gocler.Yeni[1].Kilit = nil
	if d.GocOncesi(t.Context(), u, p, "hazirlik", false); s.mesgulTablolar != nil {
		t.Fatalf("tablolar %q", s.mesgulTablolar)
	}
}

// Gölge kipte veritabanına yalnız ortak kilit boşken bakılır: sihirbazın göçü beklemesin.
func TestGocGolge(t *testing.T) {
	u, _ := politika.UrunBul("skynotify-backend")
	s, p := iyiGoc(), gocPlani()
	d := &Denetci{Dokploy: &sahte{}, Goc: s.kaynaklar()}
	s.dolu = true
	if r := d.GocOncesi(t.Context(), u, p, "hazirlik", true); !r.Gecti || s.okuma != 0 || !strings.Contains(metin(r), "veritabanına bakılmadı") {
		t.Fatalf("okuma %d\n%s", s.okuma, metin(r))
	}
	if r := d.GocSonrasi(t.Context(), u, p, true); !r.Gecici || s.okuma != 0 {
		t.Fatalf("okuma %d\n%s", s.okuma, metin(r))
	}
	// Canlı kipte kilit zaten ajandadır.
	if r := d.GocOncesi(t.Context(), u, p, "hazirlik", false); !r.Gecti || s.okuma == 0 {
		t.Fatal(metin(r))
	}
	s.dolu, s.okuma = false, 0
	if r := d.GocOncesi(t.Context(), u, p, "hazirlik", true); !r.Gecti || s.okuma == 0 {
		t.Fatal(metin(r))
	}
	d.Goc.KilitBos, s.okuma = nil, 0
	if r := d.GocOncesi(t.Context(), u, p, "hazirlik", true); !r.Gecti || s.okuma != 0 {
		t.Fatal("kilidin durumu bilinmeden veritabanına bakıldı")
	}
}

func TestGocKaynagiYok(t *testing.T) {
	u, _ := politika.UrunBul("skynotify-backend")
	if r := (&Denetci{}).GocOncesi(t.Context(), u, gocPlani(), "hazirlik", false); r.Gecti || r.Gecici {
		t.Fatal(metin(r))
	}
	if r := (&Denetci{Goc: iyiGoc().kaynaklar()}).GocSonrasi(t.Context(), u, plan.Urun{}, false); r.Gecti || r.Gecici {
		t.Fatal(metin(r))
	}
}

func TestGocSonrasi(t *testing.T) {
	u, _ := politika.UrunBul("skynotify-backend")
	for ad, d := range map[string]struct {
		boz           func(s *sahteGoc, p *plan.Gocler)
		gecti, gecici bool
		metin         string
	}{
		"göçler uygulandı": {func(*sahteGoc, *plan.Gocler) {}, true, false, "2 göç yerinde"},
		"göç taşımayan yayın": {func(s *sahteGoc, p *plan.Gocler) {
			p.Yeni, s.kayitlar[0].Surum, s.indeks.Gecersiz = nil, son0, []string{"i"}
		}, true, false, son0 + " ve temiz"},
		"hiç uygulanmadı":      {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Surum = son0 }, false, false, "beklenen " + goc2},
		"son göç uygulanmadı":  {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Surum = goc1 }, false, false, "beklenen " + goc2},
		"yarıda kaldı":         {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Kirli = true }, false, false, "yarıda kalmış"},
		"sürüyor":              {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].KilitTutan = 1 }, false, true, "göç sürüyor"},
		"nesne eksik":          {func(s *sahteGoc, _ *plan.Gocler) { s.var_[goc1] = false }, false, false, "nesneleri yerinde değil"},
		"yasak göç geldi":      {func(s *sahteGoc, _ *plan.Gocler) { s.var_[yasak1] = true }, false, false, "yasak göç"},
		"yarım kalan indeks":   {func(s *sahteGoc, _ *plan.Gocler) { s.indeks.Gecersiz = []string{"i"} }, false, false, "1 tamamlanmamış indeks"},
		"kayıt okunamıyor":     {func(s *sahteGoc, _ *plan.Gocler) { s.hata["kayit"] = errors.New("Postgres: x") }, false, true, "Postgres okunamadı"},
		"indeksler okunamıyor": {func(s *sahteGoc, _ *plan.Gocler) { s.hata["indeks"] = errors.New("Postgres: x") }, false, true, "indeksler okunamadı"},
	} {
		t.Run(ad, func(t *testing.T) {
			s, p := iyiGoc(), gocPlani()
			s.kayitlar[0].Surum, s.var_[goc1], s.var_[goc2] = goc2, true, true
			d.boz(s, p.Gocler)
			r := (&Denetci{Goc: s.kaynaklar()}).GocSonrasi(t.Context(), u, p, false)
			if r.Gecti != d.gecti || r.Gecici != d.gecici || !strings.Contains(metin(r), d.metin) {
				t.Fatalf("geçti %v geçici %v\n%s", r.Gecti, r.Gecici, metin(r))
			}
			temizMi(t, r)
		})
	}
}

// Göç kapıları hazırlığın ve doğrulamanın parçasıdır; göçsüz üründe hiç koşmaz.
func TestGocKapilariBagli(t *testing.T) {
	u, _ := politika.UrunBul("skymail-frontend")
	h := "sha256:" + strings.Repeat("d", 64)
	p := gocPlani()
	p.KaynakSHA, p.HedefOzet, p.OncekiOzet = kaynakSHA, h, h
	g := iyiGoc()
	s := &sahte{ozet: h, alan: u.Imaj + "@" + h, guncelleme: "completed", dagitim: "done", saglik: "healthy"}
	d := &Denetci{Dokploy: s, Docker: s, GHCR: s, Saglik: s, Isaret: s, Iz: s, Goc: g.kaynaklar()}
	bek := func(gecti bool, is func() Sonuc, var_ string) {
		t.Helper()
		s.kodlar, s.n = []int{200, 200, 200}, 0
		if r := is(); r.Gecti != gecti || !strings.Contains(metin(r), var_) {
			t.Fatalf("geçti %v, %q aranıyordu\n%s", r.Gecti, var_, metin(r))
		}
	}
	hazirlik := func() Sonuc { return d.Hazirlik(t.Context(), u, p, false) }
	dogrulama := func() Sonuc { return d.Dogrulama(t.Context(), u, p, 7, false) }
	bek(true, hazirlik, "dış sağlık")
	bek(true, dogrulama, "dış sağlık")
	if g.okuma != 0 {
		t.Fatal("göçsüz üründe veritabanına bakıldı")
	}
	u.Goc, u.Veritabani = true, politika.Veritabani{Ad: "skynotify", Duzen: politika.GocAcilista, AracKilidi: "skynotify-backend migrations"}
	bek(true, hazirlik, "göç kaydı "+son0+" ve temiz")
	bek(false, dogrulama, "beklenen "+goc2)
	g.kayitlar[0].Surum, g.var_[goc1], g.var_[goc2] = goc2, true, true
	bek(true, dogrulama, "göç kaydı "+goc2+" ve temiz")
	g.kayitlar[0].Kirli = true
	bek(false, hazirlik, "yarıda kalmış")
}

func TestBosAlan(t *testing.T) {
	if b, err := BosAlan(t.TempDir()); err != nil || b <= 0 {
		t.Fatal(b, err)
	}
	if _, err := BosAlan("/olmayan/dizin"); err == nil {
		t.Fatal("olmayan dizin ölçüldü")
	}
}
