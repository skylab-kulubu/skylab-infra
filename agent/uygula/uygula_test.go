package uygula

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/docker"
	"github.com/skylab-kulubu/skylab-infra/agent/dokploy"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/sunucu"
)

const kosu = 4242

var (
	hedef  = "sha256:" + strings.Repeat("d", 64)
	onceki = "sha256:" + strings.Repeat("e", 64)
	yabanc = "sha256:" + strings.Repeat("9", 64)
	saat0  = time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	urun   = func() politika.Urun { u, _ := politika.UrunBul("skymail-frontend"); return u }()
	pl     = plan.Urun{Ad: "skymail-frontend", HedefOzet: hedef, OncekiOzet: onceki, KaynakSHA: strings.Repeat("a", 40)}
)

// oldu, testte ajan sürecinin aniden ölmesidir: hiçbir temizlik kodu koşmaz.
type oldu struct{}

// dunya sahte sunucudur. Dokploy dağıtımı gerçekteki gibi istekten sonra kendi başına, dünyanın saatiyle sürer.
type dunya struct {
	t       *testing.T
	simdi   time.Time
	ghcr    string
	konu    string
	alan    string
	kimlik  bool
	kosan   string
	swarm   string
	kayitli []dokploy.Dagitim
	// surer bir dağıtımın süresi; gecikme isteğin kayıt olarak görünmesine dek geçen süre.
	surer, gecikme time.Duration
	bekleyen       []time.Time // istenmiş, henüz kaydı görünmeyen dağıtımlar
	bitis          time.Time   // süren dağıtımın bitişi
	suren          string      // süren dağıtımın özeti

	// Kötü özet: bu özet dağıtılınca ne olur (sagliksiz, swarm, duser, dis, sayfa).
	kotu, kotuluk string
	hata          map[string]error // okuma adı → hata
	imajYaz       func() error     // nil değilse alanı yazmadan önce
	yutulan       bool             // Dokploy alanı kaydetmiyor
	dagit         func() (al bool, err error)
	olum          func() bool // her beklemede: süreç burada ölsün mü

	yazimlar []string
	isaretli []bool // her yazımda yarım yayın işareti yerinde miydi
	k        *gunluk.Kayit
	satirlar []rapor.Satir
	ayrinti  []string
}

func yeni(t *testing.T) *dunya {
	t.Helper()
	g, err := gunluk.Ac(filepath.Join(t.TempDir(), "gunluk"))
	if err != nil {
		t.Fatal(err)
	}
	k, err := g.Sahiplen(gunluk.Bilgi{ID: 9001, Tur: politika.Toplu, Kosu: kosu, Deneme: 1, Kip: gunluk.KipCanli}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &dunya{t: t, simdi: saat0, ghcr: hedef, konu: "Yayın (toplu 4242)", alan: urun.Imaj + ":production", kosan: onceki,
		swarm: "completed", surer: 40 * time.Second, gecikme: 5 * time.Second, hata: map[string]error{}, k: k,
		kayitli: []dokploy.Dagitim{{Durum: "done", Olusturma: "2026-12-01T00:00:00.000Z"}}}
}

func damga(z time.Time) string { return z.UTC().Format("2006-01-02T15:04:05.000Z") }

// ilerle Dokploy'un ve Swarm'ın o ana dek yaptıklarını işler.
func (d *dunya) ilerle() {
	if d.suren == "" && len(d.bekleyen) > 0 && !d.simdi.Before(d.bekleyen[0]) {
		d.kayitli = append(d.kayitli, dokploy.Dagitim{Durum: "running", Olusturma: damga(d.bekleyen[0])})
		d.bitis, d.suren = d.bekleyen[0].Add(d.surer), strings.TrimPrefix(d.alan, urun.Imaj+"@")
		d.bekleyen = d.bekleyen[1:]
	}
	if d.suren == "" || d.simdi.Before(d.bitis) {
		return
	}
	son, ozet := &d.kayitli[len(d.kayitli)-1], d.suren
	d.suren = ""
	kotu := ozet == d.kotu
	if kotu && d.kotuluk == "duser" {
		son.Durum = "error"
		return
	}
	son.Durum = "done"
	if kotu && d.kotuluk == "swarm" {
		d.swarm = "rollback_completed"
		return
	}
	d.kosan, d.swarm = ozet, "completed"
}

func (d *dunya) yazdi(ne string) {
	_, var_, err := d.k.YarimOku()
	d.yazimlar, d.isaretli = append(d.yazimlar, ne), append(d.isaretli, var_ && err == nil)
}

func (d *dunya) UygulamaBul(_ context.Context, ad string) (dokploy.Uygulama, error) {
	return dokploy.Uygulama{ID: "app-1", Ad: ad, Imaj: d.alan, Kaynak: "docker", KimlikVar: d.kimlik}, d.hata["uygulama"]
}

func (d *dunya) SonDagitim(context.Context, string) (dokploy.Dagitim, bool, error) {
	d.ilerle()
	return d.kayitli[len(d.kayitli)-1], true, d.hata["dagitim"]
}

func (d *dunya) ImajYaz(_ context.Context, id, imaj string) error {
	d.yazdi("imaj " + rapor.KisaOzet(imaj[strings.Index(imaj, "@")+1:]))
	if d.imajYaz != nil {
		if err := d.imajYaz(); err != nil {
			return err
		}
	}
	if !d.yutulan {
		d.alan = imaj
	}
	return nil
}

func (d *dunya) DagitimIste(context.Context, string, string) error {
	d.yazdi("dağıtım")
	if d.dagit != nil {
		if al, err := d.dagit(); !al || err != nil {
			if al {
				d.bekleyen = append(d.bekleyen, d.simdi.Add(d.gecikme))
			}
			return err
		}
	}
	d.bekleyen = append(d.bekleyen, d.simdi.Add(d.gecikme))
	return nil
}

func (d *dunya) Servis(context.Context, string) (docker.Servis, error) {
	d.ilerle()
	return docker.Servis{Imaj: urun.Imaj + "@" + d.kosan, Guncelleme: d.swarm}, d.hata["servis"]
}

func (d *dunya) KosanGorevler(context.Context, string, string) ([]docker.Gorev, error) {
	d.ilerle()
	s := "healthy"
	if d.kosan == d.kotu && d.kotuluk == "sagliksiz" {
		s = "unhealthy"
	}
	return []docker.Gorev{{Ozet: d.kosan, Saglik: s}}, d.hata["gorevler"]
}

func (d *dunya) Ozet(context.Context, string, string) (string, error) { return d.ghcr, d.hata["ghcr"] }

func (d *dunya) Kod(context.Context, string) (int, error) {
	if d.kosan == d.kotu && d.kotuluk == "dis" {
		return 503, nil
	}
	return 200, nil
}

// Derleme dışarıdan görünen sayfanın derlemesidir.
func (d *dunya) Derleme(context.Context, string) (string, error) {
	if d.kosan == d.kotu && d.kotuluk == "sayfa" {
		return strings.Repeat("b", 40), nil
	}
	return pl.KaynakSHA, nil
}

func (d *dunya) ProductionKonusu(context.Context, string) (string, error) {
	return d.konu, d.hata["iz"]
}

// kos Kos'u çağırır. olum dediyse süreç ölür: oldu true döner, sonuç yoktur.
func (d *dunya) kos(u politika.Urun) (s Sonuc, oldu_ bool) {
	d.t.Helper()
	y := &Uygulayici{Dokploy: d, Denetci: &sunucu.Denetci{Dokploy: d, Docker: d, GHCR: d, Saglik: d, Isaret: d, Iz: d}, Sureler: VarsayilanSureler(),
		Yaz:     func(x ...rapor.Satir) { d.satirlar = append(d.satirlar, x...) },
		Ayrinti: func(f string, a ...any) { d.ayrinti = append(d.ayrinti, fmt.Sprintf(f, a...)) },
		Saat:    func() time.Time { return d.simdi },
		Uyu: func(_ context.Context, sure time.Duration) error {
			if d.olum != nil && d.olum() {
				panic(oldu{})
			}
			d.simdi = d.simdi.Add(sure)
			return nil
		}}
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(oldu); !ok {
				panic(r)
			}
			oldu_ = true
		}
	}()
	s, err := y.Kos(d.t.Context(), d.k, u, pl, kosu)
	if err != nil {
		d.t.Fatal(err)
	}
	return s, false
}

func (d *dunya) isaret() bool {
	_, var_, err := d.k.YarimOku()
	if err != nil {
		d.t.Fatal(err)
	}
	return var_
}

func (d *dunya) dagitimSayisi() (n int) {
	for _, y := range d.yazimlar {
		if y == "dağıtım" {
			n++
		}
	}
	return n
}

// bek sonucu, işareti ve ürünün son halini denetler; her yazımda işaretin yerinde olduğunu ve satırların temizliğini de.
func (d *dunya) bek(s Sonuc, tur Tur, isaret bool, alan, kosan string) {
	d.t.Helper()
	if s.Tur != tur || d.isaret() != isaret || d.alan != alan || d.kosan != kosan {
		d.t.Fatalf("sonuç %d (%s), işaret %v, alan %s, koşan %s\n%s", s.Tur, s.Neden, d.isaret(), d.alan, rapor.KisaOzet(d.kosan), rapor.Ozet(d.satirlar))
	}
	for j, var_ := range d.isaretli {
		if !var_ {
			d.t.Errorf("%q yazılırken yarım yayın işareti diskte değildi", d.yazimlar[j])
		}
	}
	for _, x := range d.satirlar {
		if rapor.Temiz(x.Ileti) != nil || x.Ileti == rapor.GizliIleti {
			d.t.Errorf("izinsiz satır %q", x.Ileti)
		}
	}
	if rapor.Temiz(s.Neden) != nil {
		d.t.Errorf("neden rapora giremez: %q", s.Neden)
	}
}

var (
	alanHedef  = urun.Imaj + "@" + hedef
	alanOnceki = urun.Imaj + "@" + onceki
	alanEtiket = urun.Imaj + ":production"
)

func TestBasariVeTekrar(t *testing.T) {
	d := yeni(t)
	s, _ := d.kos(urun)
	d.bek(s, Yayinda, false, alanHedef, hedef)
	if strings.Join(d.yazimlar, ", ") != "imaj dddddddddddd, dağıtım" {
		t.Fatalf("yazımlar %v", d.yazimlar)
	}
	// Tekrar çalıştırma: her şey yerinde, hiçbir şey yazılmaz.
	s, _ = d.kos(urun)
	d.bek(s, Yayinda, false, alanHedef, hedef)
	if len(d.yazimlar) != 2 {
		t.Fatalf("ikinci koşu yazdı: %v", d.yazimlar)
	}
}

// Kapı tutmazsa production'a hiçbir şey yazılmaz.
func TestKapilar(t *testing.T) {
	ag := errors.New("dial tcp 192.0.2.7:443")
	for ad, tc := range map[string]struct {
		boz func(d *dunya)
		tur Tur
	}{
		"imaj özeti uyuşmuyor":       {func(d *dunya) { d.ghcr = yabanc }, Yazilmadi},
		"terfi olmamış":              {func(d *dunya) { d.ghcr = onceki }, Yazilmadi},
		"dalda bu yayının izi yok":   {func(d *dunya) { d.konu = "Yayın (toplu 4243)" }, Yazilmadi},
		"imaj alanı başka":           {func(d *dunya) { d.alan = urun.Imaj + "@" + yabanc }, Yazilmadi},
		"kayıt defteri kimliği dolu": {func(d *dunya) { d.kimlik = true }, Yazilmadi},
		"koşan imaj başka":           {func(d *dunya) { d.kosan = yabanc }, Yazilmadi},
		"önceki dağıtım bitmiyor":    {func(d *dunya) { d.kayitli[0].Durum = "running" }, Yazilmadi},
		"GHCR okunamıyor":            {func(d *dunya) { d.hata["ghcr"] = ag }, Bekle},
		"dal okunamıyor":             {func(d *dunya) { d.hata["iz"] = ag }, Bekle},
		"Dokploy okunamıyor":         {func(d *dunya) { d.hata["uygulama"] = ag }, Bekle},
		"docker okunamıyor":          {func(d *dunya) { d.hata["gorevler"] = ag }, Bekle},
	} {
		t.Run(ad, func(t *testing.T) {
			d := yeni(t)
			tc.boz(d)
			alan, kosan := d.alan, d.kosan
			s, _ := d.kos(urun)
			d.bek(s, tc.tur, false, alan, kosan)
			if len(d.yazimlar) != 0 {
				t.Fatalf("yazdı: %v", d.yazimlar)
			}
		})
	}
}

// Önceki bir dağıtım sürüyorsa bitmesi beklenir, sonra yazılır.
func TestOncekiDagitimBeklenir(t *testing.T) {
	d := yeni(t)
	d.kayitli = append(d.kayitli, dokploy.Dagitim{Durum: "running", Olusturma: damga(d.simdi)})
	d.bitis, d.suren = d.simdi.Add(3*time.Minute), onceki
	d.imajYaz = func() error {
		if d.suren != "" {
			t.Error("dağıtım sürerken imaj alanı yazıldı")
		}
		return nil
	}
	s, _ := d.kos(urun)
	d.bek(s, Yayinda, false, alanHedef, hedef)
}

func TestGeriDonus(t *testing.T) {
	for ad, tc := range map[string]struct {
		boz    func(d *dunya)
		dagita int // toplam dağıtım isteği
	}{
		"görevler sağlıksız":        {func(d *dunya) { d.kotuluk = "sagliksiz" }, 2},
		"Swarm kendisi geri döndü":  {func(d *dunya) { d.kotuluk = "swarm" }, 2},
		"Dokploy dağıtımı düştü":    {func(d *dunya) { d.kotuluk = "duser" }, 2},
		"dış sağlık tutmuyor":       {func(d *dunya) { d.kotuluk = "dis" }, 2},
		"sayfa eski derlemenin":     {func(d *dunya) { d.kotuluk = "sayfa" }, 2},
		"dağıtım isteği reddedildi": {func(d *dunya) { d.dagit = func() (bool, error) { return false, &dokploy.HTTPHatasi{Kod: 400} } }, 1},
		"istek ulaşmadı, kayıt yok": {func(d *dunya) { d.dagit = func() (bool, error) { return false, errors.New("zaman aşımı") } }, 1},
		"Dokploy alanı kaydetmiyor": {func(d *dunya) { d.yutulan = true; d.alan = alanOnceki }, 0},
		"alan yazımı hiç ulaşmıyor": {func(d *dunya) { d.imajYaz = func() error { d.imajYaz = nil; return errors.New("zaman aşımı") } }, 0},
	} {
		t.Run(ad, func(t *testing.T) {
			d := yeni(t)
			d.kotu = hedef
			tc.boz(d)
			s, _ := d.kos(urun)
			d.bek(s, GeriAlindi, false, alanOnceki, onceki)
			if d.dagitimSayisi() != tc.dagita {
				t.Fatalf("dağıtım isteği %d, beklenen %d: %v", d.dagitimSayisi(), tc.dagita, d.yazimlar)
			}
			if !strings.Contains(s.Neden, "geri alındı; neden: ") {
				t.Fatalf("neden %q", s.Neden)
			}
			// Swarm'ın kendi geri dönüşü yerleşme süresinin dolması beklenmeden görülür.
			if d.kotuluk == "swarm" && !strings.Contains(s.Neden, "Swarm yeni görevi tutamadı") {
				t.Fatalf("neden %q", s.Neden)
			}
		})
	}
}

// Yanıtı gelmeyen istek yinelenmez: Dokploy işlemişse sonucu izlenir.
func TestBelirsizIstek(t *testing.T) {
	d := yeni(t)
	d.dagit = func() (bool, error) { return true, errors.New("zaman aşımı") }
	d.imajYaz = func() error { d.alan = alanHedef; return errors.New("zaman aşımı") }
	s, _ := d.kos(urun)
	d.bek(s, Yayinda, false, alanHedef, hedef)
	if len(d.yazimlar) != 2 {
		t.Fatalf("istek yinelendi: %v", d.yazimlar)
	}
}

// Dokploy isteği kabul ettikten sonra ajan aniden ölür: dağıtım ajansız sürer. Yeniden başlayan ajan dağıtım hâlâ sürerken de
// bittikten sonra da ikinci bir dağıtım istemeden sonucu izler ve doğrular.
func TestIstektenSonraOlum(t *testing.T) {
	for ad, gecen := range map[string]time.Duration{
		"kayıt daha görünmemiş": 0,
		"dağıtım sürüyor":       20 * time.Second,
		"dağıtım bitmiş":        5 * time.Minute,
	} {
		for _, sonuc := range []string{"iyi", "sagliksiz"} {
			t.Run(ad+", "+sonuc, func(t *testing.T) {
				d := yeni(t)
				if sonuc != "iyi" {
					d.kotu, d.kotuluk = hedef, sonuc
				}
				d.olum = func() bool { return d.dagitimSayisi() == 1 }
				if _, oldu := d.kos(urun); !oldu {
					t.Fatal("süreç ölmedi")
				}
				y, var_, err := d.k.YarimOku()
				if err != nil || !var_ || !y.DagitimIstendi || y.Yon != gunluk.YonIleri || y.Ozet != hedef {
					t.Fatalf("işaret %+v %v %v", y, var_, err)
				}
				d.olum, d.simdi = nil, d.simdi.Add(gecen)
				s, _ := d.kos(urun)
				if sonuc == "iyi" {
					d.bek(s, Yayinda, false, alanHedef, hedef)
					if len(d.yazimlar) != 2 {
						t.Fatalf("yeniden başlayınca yazdı: %v", d.yazimlar)
					}
					return
				}
				d.bek(s, GeriAlindi, false, alanOnceki, onceki)
				if d.dagitimSayisi() != 2 {
					t.Fatalf("yazımlar %v", d.yazimlar)
				}
			})
		}
	}
}

// Ajan öteki anlarda ölür: imaj alanı yazılmış ama dağıtım istenmemiş; istek hiç ulaşmamış; geri dönüş sürüyor.
func TestYaridaKesilme(t *testing.T) {
	t.Run("alan yazıldı, dağıtım istenmedi", func(t *testing.T) {
		d := yeni(t)
		d.imajYaz = func() error { d.alan = alanHedef; panic(oldu{}) }
		if _, oldu := d.kos(urun); !oldu || !d.isaret() {
			t.Fatal("süreç ölmedi ya da işaret yok")
		}
		d.imajYaz = nil
		s, _ := d.kos(urun)
		d.bek(s, Yayinda, false, alanHedef, hedef)
		if strings.Join(d.yazimlar, ", ") != "imaj dddddddddddd, dağıtım" {
			t.Fatalf("yazımlar %v", d.yazimlar)
		}
	})
	t.Run("istek ulaşmadan öldü", func(t *testing.T) {
		d := yeni(t)
		d.dagit = func() (bool, error) { panic(oldu{}) }
		if _, oldu := d.kos(urun); !oldu {
			t.Fatal("süreç ölmedi")
		}
		d.dagit = nil
		s, _ := d.kos(urun)
		d.bek(s, Yayinda, false, alanHedef, hedef)
	})
	t.Run("geri dönüş sürerken öldü", func(t *testing.T) {
		d := yeni(t)
		d.kotu, d.kotuluk = hedef, "sagliksiz"
		d.olum = func() bool { return d.dagitimSayisi() == 2 }
		if _, oldu := d.kos(urun); !oldu {
			t.Fatal("süreç ölmedi")
		}
		if y, _, _ := d.k.YarimOku(); y.Yon != gunluk.YonGeri {
			t.Fatalf("işaret %+v", y)
		}
		d.olum, d.simdi = nil, d.simdi.Add(time.Hour)
		s, _ := d.kos(urun)
		d.bek(s, GeriAlindi, false, alanOnceki, onceki)
		// Yayın yeniden denenmez, dönüşün dağıtımı ikinci kez istenmez.
		if len(d.yazimlar) != 4 {
			t.Fatalf("yazımlar %v", d.yazimlar)
		}
	})
}

// Ajan durdurulurken (bağlam iptali) iş yarım bırakılır, karar verilmez: işaret kalır.
func TestAjanDurduruluyor(t *testing.T) {
	d := yeni(t)
	ctx, iptal := context.WithCancel(t.Context())
	y := &Uygulayici{Dokploy: d, Denetci: &sunucu.Denetci{Dokploy: d, Docker: d, GHCR: d, Saglik: d, Isaret: d, Iz: d}, Sureler: VarsayilanSureler(),
		Saat: func() time.Time { return d.simdi },
		Uyu:  func(ctx context.Context, _ time.Duration) error { iptal(); return ctx.Err() }}
	if _, err := y.Kos(ctx, d.k, urun, pl, kosu); !errors.Is(err, context.Canceled) || !d.isaret() {
		t.Fatalf("%v, işaret %v", err, d.isaret())
	}
	s, _ := d.kos(urun)
	d.bek(s, Yayinda, false, alanHedef, hedef)
}

// Ne yeni ne eski özet doğrulanabiliyorsa ajan durur ve işaret kalır.
func TestYarimKalir(t *testing.T) {
	t.Run("geri dönüş de tutmuyor", func(t *testing.T) {
		d := yeni(t)
		d.dagit = func() (bool, error) { return d.dagitimSayisi() == 1, nil }
		d.kotu, d.kotuluk = hedef, "sagliksiz"
		s, _ := d.kos(urun)
		d.bek(s, Yarim, true, alanOnceki, hedef)
	})
	t.Run("araya başka yayın girdi", func(t *testing.T) {
		d := yeni(t)
		d.dagit = func() (bool, error) { d.ghcr = yabanc; return true, nil }
		s, _ := d.kos(urun)
		d.bek(s, Yarim, true, alanHedef, hedef)
		if d.dagitimSayisi() != 1 {
			t.Fatal("başka yayının üstüne geri dönüldü")
		}
	})
	t.Run("göçlü ürün kendiliğinden geri dönmez", func(t *testing.T) {
		d := yeni(t)
		d.kotu, d.kotuluk = hedef, "sagliksiz"
		u := urun
		u.Goc = true
		s, _ := d.kos(u)
		d.bek(s, Yarim, true, alanHedef, hedef)
	})
	t.Run("kilidin en uzun süresi doldu", func(t *testing.T) {
		d := yeni(t)
		d.surer = 3 * time.Hour
		d.dagit = func() (bool, error) { d.simdi = d.simdi.Add(59 * time.Minute); return true, nil }
		s, _ := d.kos(urun)
		d.bek(s, Yarim, true, alanHedef, onceki)
		if s.Neden != errSure.Error() || d.dagitimSayisi() != 1 {
			t.Fatalf("%q %v", s.Neden, d.yazimlar)
		}
	})
}

// Yeniden başladıktan sonra kaynak okunamıyorsa önce beklenir; en uzun süre dolunca yayın yarım bekletilmez, geri dönülür.
func TestSurerkenOkunamayan(t *testing.T) {
	d := yeni(t)
	d.olum = func() bool { return d.dagitimSayisi() == 1 }
	d.kos(urun)
	d.olum, d.simdi = nil, d.simdi.Add(5*time.Minute)
	d.hata["iz"] = errors.New("HTTP 502")
	s, _ := d.kos(urun)
	d.bek(s, Bekle, true, alanHedef, hedef)
	d.simdi = d.simdi.Add(time.Hour)
	s, _ = d.kos(urun)
	d.bek(s, GeriAlindi, false, alanOnceki, onceki)
}

func TestBozukIsaret(t *testing.T) {
	d := yeni(t)
	if err := d.k.YarimYaz(gunluk.Yarim{Urun: "baska-urun", Yon: gunluk.YonIleri, Ozet: hedef}); err != nil {
		t.Fatal(err)
	}
	s, _ := d.kos(urun)
	d.bek(s, Yarim, true, alanEtiket, onceki)
	if len(d.yazimlar) != 0 {
		t.Fatalf("yazdı: %v", d.yazimlar)
	}
}
