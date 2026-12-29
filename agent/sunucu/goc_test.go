package sunucu

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/gocisi"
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
	yazisiz         bool   // göç kipi ortamda hiç yazılı değil
	ad              string // veritabanı; boşsa skynotify
	kip             string // koşan göç kipi; boşsa apply
	pay             time.Duration
	bos, dokumBos   int64
	dolu            bool // ortak kilit
	hata            map[string]error
	okuma           int
	mesgulTablolar  []string
	sorgu           func()                // her sorgudan sonra
	roller          []politika.Veritabani // rolleri denetlenenler
}

func iyiGoc() *sahteGoc {
	return &sahteGoc{kayitlar: []veritabani.GocKaydi{{Surum: son0}}, var_: map[string]bool{}, boylar: map[string]int64{"mail_queue": 40 * mb, "": 500 * mb},
		servis: true, dokploy: true, pay: 90 * time.Second, bos: 40 * gb, dokumBos: 40 * gb, hata: map[string]error{}, sorgu: func() {}}
}

func (s *sahteGoc) GocKaydi(_ context.Context, v politika.Veritabani) (veritabani.GocKaydi, error) {
	if v.Ad != cmp.Or(s.ad, "skynotify") || v.KayitHatasi() != nil {
		return veritabani.GocKaydi{}, errors.New("yanlış veritabanı")
	}
	s.okuma++
	defer s.sorgu()
	return s.kayitlar[min(s.okuma, len(s.kayitlar))-1], s.hata["kayit"]
}

func (s *sahteGoc) Dogrula(_ context.Context, _, sorgu string) (bool, error) {
	s.okuma++
	return s.var_[sorgu], s.hata["dogrula"]
}

func (s *sahteGoc) Mesgul(_ context.Context, _ string, tablolar []string) (veritabani.Mesguliyet, error) {
	s.mesgulTablolar = tablolar
	return s.mesgul, s.hata["mesgul"]
}

func (s *sahteGoc) TabloBoylari(_ context.Context, _ string, tablolar []string) (veritabani.Boylar, error) {
	b := veritabani.Boylar{Eksik: s.eksik}
	if len(tablolar) == 0 {
		tablolar, b.Eksik = []string{""}, 0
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

func (s *sahteGoc) RolDenetimi(_ context.Context, v politika.Veritabani) error {
	s.roller = append(s.roller, v)
	return s.hata["rol"]
}

func (s *sahteGoc) Uygun(context.Context, politika.Urun) error { return s.hata["goc-isi"] }

type sahteGocDokploy struct{ *sahteGoc }

func (s sahteGocDokploy) OrtamdaMi(_ context.Context, _, ad, deger string, yokken bool) (bool, error) {
	if s.yazisiz {
		return yokken, s.hata["dokploy"]
	}
	return s.dokploy && ad == "DATABASE_MIGRATIONS_MODE" && deger == cmp.Or(s.kip, "apply"), s.hata["dokploy"]
}

type sahteGocDocker struct{ *sahteGoc }

func (s sahteGocDocker) OrtamdaMi(_ context.Context, _, ad, deger string, yokken bool) (bool, error) {
	if s.yazisiz {
		return yokken, s.hata["docker"]
	}
	return s.servis && ad == "DATABASE_MIGRATIONS_MODE" && deger == cmp.Or(s.kip, "apply"), s.hata["docker"]
}

func (s sahteGocDocker) SaglikPayi(context.Context, string) (time.Duration, error) {
	return s.pay, s.hata["pay"]
}

func (s sahteGocDocker) KokDizin(context.Context) (string, error) {
	return "/var/lib/docker", s.hata["kok"]
}

func (s *sahteGoc) kaynaklar() *GocKaynaklari {
	return &GocKaynaklari{Veritabani: s, Dokploy: sahteGocDokploy{s}, Docker: sahteGocDocker{s}, GocIsi: s,
		BosAlan: func(yol string) (int64, error) {
			if yol == "/dokum" {
				return s.dokumBos, nil
			}
			return s.bos, nil
		}, DokumDizini: "/dokum", KilitBos: func() bool { return !s.dolu },
		DokumHazir: func() error { return s.hata["dokum"] }}
}

func gocPlani() plan.Urun {
	return plan.Urun{Gocler: &plan.Gocler{ProductionSon: son0, OncekiAcilir: true,
		Yeni:  []plan.Goc{{Surum: goc1, Kilit: []string{"mail_queue"}, Dogrulama: goc1}, {Surum: goc2, Kilit: []string{"mail_queue"}, Dogrulama: goc2}},
		Yasak: []plan.YasakGoc{{Surum: yasak1, Dogrulama: yasak1}}}}
}

// geride: production dalı ilk göçü almış ama sunucuya yazılmamış.
func geride(p *plan.Gocler) {
	p.ProductionSon, p.Taban, p.Arada, p.Yeni = goc1, son0, p.Yeni[:1], p.Yeni[1:]
}

// geriAlinmis: dal ilk göçten önceye geri alınmış; göç veritabanında, kaynakta yok.
func geriAlinmis(p *plan.Gocler) {
	p.Taban, p.Arada, p.Yeni = son0, []plan.Goc{{Surum: goc1, Dogrulama: goc1, KaynaktaYok: true}}, nil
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
		"ilk göç önceki denemede uygulanmış":      {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Surum, s.var_[goc1] = goc1, true }, true, false, "farklı; plan bu sürümü biliyor"},
		"veritabanı production dalının gerisinde": {func(_ *sahteGoc, p *plan.Gocler) { geride(p) }, true, false, "2 göç yaklaşık 4s sürer"},
		"dal geri alınmış, veritabanı ileride": {func(s *sahteGoc, p *plan.Gocler) {
			geriAlinmis(p)
			s.kayitlar[0].Surum, s.var_[goc1] = goc1, true
		}, true, false, "uygulanacak göç yok"},
		"bütün göçler uygulanmış": {func(s *sahteGoc, _ *plan.Gocler) {
			s.kayitlar[0].Surum, s.var_[goc1], s.var_[goc2] = goc2, true, true
		}, true, false, "uygulanacak göç yok"},
		"sağlık denetimi yok": {func(s *sahteGoc, _ *plan.Gocler) { s.pay = 0 }, true, false, "sağlık denetimi yok"},
		"tablo henüz yok":     {func(s *sahteGoc, _ *plan.Gocler) { s.eksik = 1 }, true, false, "bütün tablolara bakılıyor"},
		"göç az önce bitti": {func(s *sahteGoc, _ *plan.Gocler) {
			s.kayitlar = []veritabani.GocKaydi{{Surum: son0, Kirli: true}, {Surum: son0}}
		}, true, false, "ve temiz"},

		"kayıt başka sürümde": {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Surum = "20261227000000" }, false, false, "bu sürüm planda yok"},
		"kayıt eski":          {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Surum = "20261201000000" }, false, false, "bu sürüm planda yok"},
		"kaynakta olmayan göçün üstüne yenisi": {func(s *sahteGoc, p *plan.Gocler) {
			yeni := p.Yeni[1:]
			geriAlinmis(p)
			p.Yeni, s.kayitlar[0].Surum, s.var_[goc1] = yeni, goc1, true
		}, false, false, "yeni imaj açılmaz"},
		"production dalındaki göçün nesnesi yok": {func(s *sahteGoc, p *plan.Gocler) {
			geride(p)
			s.kayitlar[0].Surum = goc1
		}, false, false, "göç " + goc1 + " kayıtta uygulanmış ama"},
		"önceki imajın açıldığı doğrulanmamış": {func(_ *sahteGoc, p *plan.Gocler) { p.OncekiAcilir = false }, false, false, "geri dönüş yolu bilinmeden"},
		"doğrulama sorgusu bozuk": {func(s *sahteGoc, _ *plan.Gocler) {
			s.hata["dogrula"] = fmt.Errorf("%w: %w", veritabani.ErrSorgu, errors.New("Postgres: 42P01 relation"))
		}, false, false, "doğrulama sorgusu bozuk (Postgres 42P01)"},
		"doğrulama 0 ya da 1 vermiyor": {func(s *sahteGoc, _ *plan.Gocler) {
			s.hata["dogrula"] = fmt.Errorf("%w: 0 ya da 1 vermedi", veritabani.ErrSorgu)
		}, false, false, "doğrulama sorgusu bozuk (0 ya da 1 vermedi)"},
		"yarıda kalmış göç":                   {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Kirli = true }, false, false, "yarıda kalmış (dirty)"},
		"göç koşuyor":                         {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Kirli, s.kayitlar[0].KilitTutan = true, 1 }, false, true, "göç sürüyor"},
		"yeni göçün nesnesi zaten var":        {func(s *sahteGoc, _ *plan.Gocler) { s.var_[goc2] = true }, false, false, "nesneleri veritabanında"},
		"uygulanmış göçün nesnesi yok":        {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Surum = goc1 }, false, false, "nesneleri yerinde değil"},
		"yasak göç uygulanmış":                {func(s *sahteGoc, _ *plan.Gocler) { s.var_[yasak1] = true }, false, false, "yasak göç " + yasak1 + " veritabanında"},
		"yasak göç, yayın göç taşımıyor":      {func(s *sahteGoc, p *plan.Gocler) { p.Yeni, s.var_[yasak1] = nil, true }, false, false, "yasak göç"},
		"göç kipi serviste kapalı":            {func(s *sahteGoc, _ *plan.Gocler) { s.servis = false }, false, false, "DATABASE_MIGRATIONS_MODE hem serviste"},
		"göç kipi Dokploy'da kapalı":          {func(s *sahteGoc, _ *plan.Gocler) { s.dokploy = false }, false, false, "DATABASE_MIGRATIONS_MODE hem serviste"},
		"uzun açık işlem":                     {func(s *sahteGoc, _ *plan.Gocler) { s.mesgul.UzunIslem = 1 }, false, true, "göçü bekletecek iş var"},
		"tabloda eski kilit":                  {func(s *sahteGoc, _ *plan.Gocler) { s.mesgul.EskiKilit = 2 }, false, true, "tablolarda 2 eski kilit"},
		"indeks kuruluyor":                    {func(s *sahteGoc, _ *plan.Gocler) { s.indeks.Kurulan = 1 }, false, true, "1 indeks o an kuruluyor"},
		"tamamlanmamış indeks":                {func(s *sahteGoc, _ *plan.Gocler) { s.indeks.Gecersiz = []string{"i"} }, false, false, "1 tamamlanmamış indeks"},
		"disk dar":                            {func(s *sahteGoc, _ *plan.Gocler) { s.bos = 14 * gb }, false, false, "diskte 14 GB boş"},
		"dökümlerin diski dar":                {func(s *sahteGoc, _ *plan.Gocler) { s.dokumBos = 3 * gb }, false, false, "diskte 3 GB boş"},
		"döküm alınamaz":                      {func(s *sahteGoc, _ *plan.Gocler) { s.hata["dokum"] = ag }, false, false, "yayın öncesi döküm alınamaz"},
		"süre yetmez":                         {func(s *sahteGoc, _ *plan.Gocler) { s.boylar["mail_queue"] = 900 * mb }, false, false, "elle yayınlanır"},
		"muaf göç, büyük tablo":               {func(s *sahteGoc, p *plan.Gocler) { p.Yeni[0].Agir, s.boylar["mail_queue"] = true, 65*mb }, false, false, "kilit kurallarından muaf"},
		"muaf göç, tablosu veritabanında yok": {func(s *sahteGoc, p *plan.Gocler) { p.Yeni[0].Agir, s.eksik = true, 1 }, false, false, "kilit kurallarından muaf"},
		"muaf göç, başlığı yok":               {func(s *sahteGoc, p *plan.Gocler) { p.Yeni[0].Agir, p.Yeni[0].Kilit = true, nil }, false, false, "kilit kurallarından muaf"},
		"kayıt okunamıyor":                    {func(s *sahteGoc, _ *plan.Gocler) { s.hata["kayit"] = ag }, false, true, "Postgres 55P03"},
		"doğrulama okunamıyor":                {func(s *sahteGoc, _ *plan.Gocler) { s.hata["dogrula"] = ag }, false, true, "doğrulanamadı"},
		"işlemler okunamıyor":                 {func(s *sahteGoc, _ *plan.Gocler) { s.hata["mesgul"] = ag }, false, true, "açık işlemler okunamadı"},
		"boylar okunamıyor":                   {func(s *sahteGoc, _ *plan.Gocler) { s.hata["boy"] = ag }, false, true, "tabloları okunamadı"},
		"indeksler okunamıyor":                {func(s *sahteGoc, _ *plan.Gocler) { s.hata["indeks"] = ag }, false, true, "indeksler okunamadı"},
		"sağlık payı okunamıyor":              {func(s *sahteGoc, _ *plan.Gocler) { s.hata["pay"] = ag }, false, true, "sağlık denetiminin süresi"},
		"disk okunamıyor":                     {func(s *sahteGoc, _ *plan.Gocler) { s.hata["kok"] = ag }, false, true, "boş disk okunamadı"},
		"Dokploy ortamı okunamıyor":           {func(s *sahteGoc, _ *plan.Gocler) { s.hata["dokploy"] = ag }, false, true, "göç kipi okunamadı"},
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

// Göç aracının kendi tablosuna her zaman, dokunulacak tablo bilinmiyorsa bütün tablolara bakılır.
func TestGocKilitTablolari(t *testing.T) {
	u, _ := politika.UrunBul("skynotify-backend")
	s, p := iyiGoc(), gocPlani()
	d := &Denetci{Dokploy: &sahte{}, Goc: s.kaynaklar()}
	p.Gocler.Yeni[1].Kilit = []string{"mail_queue", "mail_accounts"}
	if d.GocOncesi(t.Context(), u, p, "hazirlik", false); strings.Join(s.mesgulTablolar, " ") != "mail_accounts mail_queue schema_migrations" {
		t.Fatalf("tablolar %q", s.mesgulTablolar)
	}
	s.eksik = 1
	if d.GocOncesi(t.Context(), u, p, "hazirlik", false); s.mesgulTablolar != nil {
		t.Fatalf("başlıktaki tablo veritabanında yok: %q", s.mesgulTablolar)
	}
	s.eksik, p.Gocler.Yeni[1].Kilit = 0, nil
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
	// Kilit iki sorgu arasında alınırsa kalan sorgular gönderilmez.
	s.okuma, s.sorgu = 0, func() { s.dolu = true }
	if r := d.GocOncesi(t.Context(), u, p, "hazirlik", true); !r.Gecti || s.okuma != 1 || !strings.Contains(metin(r), "veritabanına bakılmadı") {
		t.Fatalf("okuma %d\n%s", s.okuma, metin(r))
	}
	s.dolu, s.okuma, s.kayitlar[0].Surum = false, 0, goc2
	if r := d.GocSonrasi(t.Context(), u, p, true); !r.Gecici || s.okuma != 1 {
		t.Fatalf("okuma %d\n%s", s.okuma, metin(r))
	}
	s.kayitlar[0].Surum, s.dolu = son0, false
	d.Goc.KilitBos, s.okuma = nil, 0
	if r := d.GocOncesi(t.Context(), u, p, "hazirlik", true); !r.Gecti || s.okuma != 0 {
		t.Fatal("kilidin durumu bilinmeden veritabanına bakıldı")
	}
}

func TestBekleten(t *testing.T) {
	t1 := &toplayici{}
	t1.iyi("a")
	t1.gecici("göç sürüyor")
	if n := t1.s.Bekleten(); n != "göç sürüyor" {
		t.Error(n)
	}
	t1.gecici("b")
	t1.gecici("c")
	if n := t1.s.Bekleten(); n != "göç sürüyor (ve 2 neden daha)" {
		t.Error(n)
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
		"production dalında bekleyen de uygulandı": {func(_ *sahteGoc, p *plan.Gocler) { geride(p) }, true, false, "2 göç yerinde"},
		"production dalında bekleyen uygulanmadı": {func(s *sahteGoc, p *plan.Gocler) {
			geride(p)
			p.Yeni, s.kayitlar[0].Surum = nil, son0
		}, false, false, "beklenen " + goc1},
		"dal geri alınmış, veritabanı ileride": {func(s *sahteGoc, p *plan.Gocler) { geriAlinmis(p); s.kayitlar[0].Surum = goc1 }, true, false, goc1 + " ve temiz"},
		"hiç uygulanmadı":                      {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Surum = son0 }, false, false, "beklenen " + goc2},
		"son göç uygulanmadı":                  {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Surum = goc1 }, false, false, "beklenen " + goc2},
		"yarıda kaldı":                         {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Kirli = true }, false, false, "yarıda kalmış"},
		"sürüyor":                              {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].KilitTutan = 1 }, false, true, "göç sürüyor"},
		"nesne eksik":                          {func(s *sahteGoc, _ *plan.Gocler) { s.var_[goc1] = false }, false, false, "nesneleri yerinde değil"},
		"yasak göç geldi":                      {func(s *sahteGoc, _ *plan.Gocler) { s.var_[yasak1] = true }, false, false, "yasak göç"},
		"yarım kalan indeks":                   {func(s *sahteGoc, _ *plan.Gocler) { s.indeks.Gecersiz = []string{"i"} }, false, false, "1 tamamlanmamış indeks"},
		"kayıt okunamıyor":                     {func(s *sahteGoc, _ *plan.Gocler) { s.hata["kayit"] = errors.New("Postgres: x") }, false, true, "Postgres okunamadı"},
		"indeksler okunamıyor":                 {func(s *sahteGoc, _ *plan.Gocler) { s.hata["indeks"] = errors.New("Postgres: x") }, false, true, "indeksler okunamadı"},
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
	u.Goc, u.Veritabani = true, politika.Veritabani{Ad: "skynotify", Duzen: politika.GocAcilista, Kayit: politika.KayitGolangMigrate,
		AracKilidi: "skynotify-backend migrations", GocTablosu: "schema_migrations"}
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

// ayriIs skynotify-backend'in göçü ayrı işe alınmış hâlidir.
func ayriIs() politika.Urun {
	u, _ := politika.UrunBul("skynotify-backend")
	u.Veritabani.Duzen = politika.GocAyriIs
	return u
}

// Rolleri ayrılmış üründe denetim yayından önce de sonra da koşar; tutmazsa ya da koşamazsa ürün yayınlanmaz.
func TestRolDenetimiKapisi(t *testing.T) {
	u := ayriIs()
	for ad, d := range map[string]struct {
		hata          error
		gecti, gecici bool
		metin         string
	}{
		"tuttu":           {nil, true, false, "veritabanı rolleri ayrılmış düzende"},
		"sapma":           {fmt.Errorf("x: %w", &veritabani.RolSapmasi{Sapmalar: []string{"iliski-sahibi 2", "sahip-girisi-acik 1", "sahip-oturumu 1", "tur-sahibi 3"}}), false, false, "iliski-sahibi 2, sahip-girisi-acik 1, sahip-oturumu 1 ve 1 sapma daha"},
		"denetim koşmadı": {errors.New("Postgres: 57014 canceling statement"), false, true, "denetlenemedi (Postgres 57014)"},
	} {
		t.Run(ad, func(t *testing.T) {
			s, p := iyiGoc(), gocPlani()
			s.hata["rol"], s.kip = d.hata, "off"
			den := &Denetci{Dokploy: &sahte{}, Goc: s.kaynaklar()}
			bak := func(r Sonuc) {
				t.Helper()
				if r.Gecti != d.gecti || r.Gecici != d.gecici || !strings.Contains(metin(r), d.metin) {
					t.Errorf("geçti %v geçici %v\n%s", r.Gecti, r.Gecici, metin(r))
				}
				temizMi(t, r)
			}
			bak(den.GocOncesi(t.Context(), u, p, "hazirlik", false))
			s.okuma, s.kayitlar[0].Surum, s.var_[goc1], s.var_[goc2] = 0, goc2, true, true
			bak(den.GocSonrasi(t.Context(), u, p, false))
			if len(s.roller) != 2 || s.roller[0].SahipRolu != "skynotify_owner" || s.roller[1].Ad != "skynotify" {
				t.Fatalf("denetlenenler %+v", s.roller)
			}
		})
	}
	// Gölge kipte ortak kilit doluyken veritabanına gitmez.
	s := iyiGoc()
	s.sorgu = func() { s.dolu = true }
	if r := (&Denetci{Dokploy: &sahte{}, Goc: s.kaynaklar()}).GocOncesi(t.Context(), u, gocPlani(), "hazirlik", true); !r.Gecti || len(s.roller) != 0 {
		t.Fatalf("%+v\n%s", s.roller, metin(r))
	}
}

// Göçü ayrı işte uygulanan üründe uygulama göç uygulamamalı: kip bekleyen göç olmasa da serviste ve Dokploy kaydında kapalı
// olmalıdır. Göç işinin süresi sağlık denetiminin payıyla değil kendi sınırıyla ölçülür.
func TestAyriIsKapilari(t *testing.T) {
	for ad, d := range map[string]struct {
		boz   func(s *sahteGoc)
		gecti bool
		metin string
	}{
		"kapalı":                     {func(*sahteGoc) {}, true, "göç kipi serviste ve Dokploy kaydında off"},
		"kapalı, göç yok":            {func(s *sahteGoc) { s.kayitlar[0].Surum, s.var_[goc1], s.var_[goc2] = goc2, true, true }, true, "uygulanacak göç yok"},
		"açık":                       {func(s *sahteGoc) { s.kip = "apply" }, false, "off olmalı"},
		"açık, göç yok":              {func(s *sahteGoc) { s.kip, s.kayitlar[0].Surum, s.var_[goc1], s.var_[goc2] = "apply", goc2, true, true }, false, "off olmalı"},
		"serviste açık":              {func(s *sahteGoc) { s.servis = false }, false, "off olmalı"},
		"sağlık payı kısa, göç uzun": {func(s *sahteGoc) { s.pay, s.boylar["mail_queue"] = time.Second, 8*gb }, true, "göç işine 15m0s tanınıyor"},
		"göç işine sığmaz":           {func(s *sahteGoc) { s.boylar["mail_queue"] = 40 * gb }, false, "elle yayınlanır"},
	} {
		t.Run(ad, func(t *testing.T) {
			s := iyiGoc()
			s.kip = "off"
			d.boz(s)
			r := (&Denetci{Dokploy: &sahte{}, Goc: s.kaynaklar()}).GocOncesi(t.Context(), ayriIs(), gocPlani(), "hazirlik", false)
			if r.Gecti != d.gecti || r.Gecici || !strings.Contains(metin(r), d.metin) {
				t.Errorf("geçti %v geçici %v\n%s", r.Gecti, r.Gecici, metin(r))
			}
			temizMi(t, r)
		})
	}
}

// Göç işinin koşamayacağı terfiden önce anlaşılır; uygulanacak göç yoksa bakılmaz.
func TestGocIsineUygun(t *testing.T) {
	for ad, d := range map[string]struct {
		hata          error
		gecti, gecici bool
		metin         string
	}{
		"uygun":       {nil, true, false, "uygulamanın veritabanı adresi göç işine uygun"},
		"uygun değil": {&gocisi.Hata{Neden: "veritabanının sertifikası göç kabına bağlanamıyor"}, false, false, "sertifikası göç kabına bağlanamıyor"},
		"okunamadı":   {&gocisi.Hata{Neden: "gizli", Belirsiz: true}, false, true, "uygulamanın veritabanı adresi okunamadı"},
	} {
		t.Run(ad, func(t *testing.T) {
			s := iyiGoc()
			s.kip, s.hata["goc-isi"] = "off", d.hata
			den := &Denetci{Dokploy: &sahte{}, Goc: s.kaynaklar()}
			r := den.GocOncesi(t.Context(), ayriIs(), gocPlani(), "hazirlik", false)
			if r.Gecti != d.gecti || r.Gecici != d.gecici || !strings.Contains(metin(r), d.metin) || strings.Contains(metin(r), "gizli") {
				t.Errorf("geçti %v geçici %v\n%s", r.Gecti, r.Gecici, metin(r))
			}
			temizMi(t, r)
			s.okuma, s.kayitlar[0].Surum, s.var_[goc1], s.var_[goc2] = 0, goc2, true, true
			if r = den.GocOncesi(t.Context(), ayriIs(), gocPlani(), "hazirlik", false); !r.Gecti || strings.Contains(metin(r), "göç işine uygun") {
				t.Errorf("göç yokken\n%s", metin(r))
			}
		})
	}
	s := iyiGoc()
	s.kip = "off"
	k := s.kaynaklar()
	k.GocIsi = nil
	if r := (&Denetci{Dokploy: &sahte{}, Goc: k}).GocOncesi(t.Context(), ayriIs(), gocPlani(), "hazirlik", true); r.Gecti || !strings.Contains(metin(r), "göç işini koşturamıyor") {
		t.Errorf("bağsız\n%s", metin(r))
	}
}

// Göçleri yeni imajın açılırken uyguladığı üründe rol denetimi hiç koşmaz ve raporun metni değişmez.
func TestAcilistaDuzeniDegismez(t *testing.T) {
	u, _ := politika.UrunBul("skynotify-backend")
	if u.Veritabani.Duzen != politika.GocAcilista {
		t.Fatal(u.Veritabani.Duzen)
	}
	s, p := iyiGoc(), gocPlani()
	d := &Denetci{Dokploy: &sahte{}, Goc: s.kaynaklar()}
	once := metin(d.GocOncesi(t.Context(), u, p, "hazirlik", false))
	s.okuma, s.kayitlar[0].Surum, s.var_[goc1], s.var_[goc2] = 0, goc2, true, true
	sonra := metin(d.GocSonrasi(t.Context(), u, p, false))
	if len(s.roller) != 0 {
		t.Fatalf("rol denetimi koştu: %+v", s.roller)
	}
	if once != acilistaOnce || sonra != acilistaSonra {
		t.Fatalf("metin değişti:\n%s\n---\n%s", once, sonra)
	}
}

const (
	acilistaOnce = `- hazirlik skynotify-backend: GEÇTİ — göç kaydı 20261226040000 ve temiz
- hazirlik skynotify-backend: BİLGİ — doğrulama sorguları: 0 göç yerinde, 2 göç bekliyor, 1 yasak göç yok
- hazirlik skynotify-backend: GEÇTİ — göç kipi serviste ve Dokploy kaydında apply
- hazirlik skynotify-backend: GEÇTİ — diskte 40 GB boş
- hazirlik skynotify-backend: GEÇTİ — uzun açık işlem ve tablolarda eski kilit yok
- hazirlik skynotify-backend: GEÇTİ — 2 göç yaklaşık 4s sürer, sağlık denetimi 1m30s tanıyor
`
	acilistaSonra = `- goc skynotify-backend: GEÇTİ — göç kaydı 20261228110000 ve temiz
- goc skynotify-backend: BİLGİ — doğrulama sorguları: 2 göç yerinde, 0 göç bekliyor, 1 yasak göç yok
`
)
