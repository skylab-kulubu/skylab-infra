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
	tanim   string // Swarm servis tanımının imajı
	swarm   string
	kayitli []dokploy.Dagitim
	// surer bir dağıtımın süresi; gecikme isteğin kayıt olarak görünmesine dek geçen süre.
	surer, gecikme time.Duration
	bekleyen       []time.Time // istenmiş, sırası gelmemiş dağıtımların başlayacağı anlar
	mesgul         time.Time   // ortak kuyrukta başka bir uygulamanın işi bu ana dek koşuyor
	silinmez       bool        // Dokploy bekleyen isteği kuyruktan silmiyor
	bitis          time.Time   // süren dağıtımın bitişi
	suren          string      // süren dağıtımın özeti

	// gorevler nil değilse koşan görevler budur (birden çok görev, güncelleme arası).
	gorevler func(kosan string) []docker.Gorev

	// Kötü özet: bu özet dağıtılınca ne olur (sagliksiz, swarm, duser, dis, sayfa).
	kotu, kotuluk string
	hata          map[string]error // okuma adı → hata
	imajYaz       func() error     // nil değilse alanı yazmadan önce
	yutulan       bool             // Dokploy alanı kaydetmiyor
	dagit         func() (al bool, err error)
	olum          func() bool     // her beklemede: süreç burada ölsün mü
	kapida        func()          // yazımdan önceki son kapı okunurken
	ctx           context.Context // boşsa testin bağlamı; iptal edilirse kosPlan süreç ölmüş gibi döner
	disKesik      time.Time       // bu ana dek siteye dışarıdan bağlanılamıyor
	izOkuma       int
	goc           *vt    // veritabanı olan üründe
	gocIsi        GocIsi // göçü ayrı işte uygulanan üründe

	yazimlar []string
	isaretli []bool // her yazımda yarım yayın işareti yerinde miydi
	k        *gunluk.Kayit
	bellek   *bellekIsaret // k yerine (diske yazmadan)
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
	d := kayitsiz(t)
	d.k = k
	return d
}

func kayitsiz(t *testing.T) *dunya {
	return &dunya{t: t, simdi: saat0, ghcr: hedef, konu: "Yayın (toplu 4242)", alan: alanEtiket, tanim: alanEtiket, kosan: onceki,
		swarm: "completed", surer: 40 * time.Second, gecikme: 5 * time.Second, hata: map[string]error{},
		kayitli: []dokploy.Dagitim{{Durum: "done", Olusturma: "2026-12-01T00:00:00.000Z"}}}
}

func (d *dunya) yarimOku() (gunluk.Yarim, bool, error) {
	if d.bellek != nil {
		return d.bellek.YarimOku()
	}
	return d.k.YarimOku()
}

func damga(z time.Time) string { return z.UTC().Format("2006-01-02T15:04:05.000Z") }

// ilerle Dokploy'un ve Swarm'ın o ana dek yaptıklarını işler.
func (d *dunya) ilerle() {
	for j := range d.bekleyen {
		if d.bekleyen[j].Before(d.mesgul) {
			d.bekleyen[j] = d.mesgul
		}
	}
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
	if kotu && d.kotuluk == "swarm" { // Swarm önceki tanımı da geri getirir
		d.swarm = "rollback_completed"
		return
	}
	d.kosan, d.tanim, d.swarm = ozet, urun.Imaj+"@"+ozet, "completed"
	if d.goc != nil && ozet == hedef && d.goc.uygula != nil {
		d.goc.uygula(d.goc)
	}
}

// sadeIsaret ürünün sonucunu yazmaz: onu ajan paketi yapar.
type sadeIsaret struct{ *gunluk.Kayit }

func (i sadeIsaret) Kapat(Tur) error { return i.YarimSil() }

func (d *dunya) yazdi(ne string) {
	_, var_, err := d.yarimOku()
	d.yazimlar, d.isaretli = append(d.yazimlar, ne), append(d.isaretli, var_ && err == nil)
}

func (d *dunya) UygulamaBul(_ context.Context, ad string) (dokploy.Uygulama, error) {
	return dokploy.Uygulama{ID: "app-1", Ad: ad, Imaj: d.alan, Kaynak: "docker", KimlikVar: d.kimlik}, d.hata["uygulama"]
}

func (d *dunya) SonDagitim(context.Context, string) (dokploy.Dagitim, bool, error) {
	d.ilerle()
	return d.kayitli[len(d.kayitli)-1], true, d.hata["dagitim"]
}

func (d *dunya) SiraOku(context.Context, string) (dokploy.Sira, error) {
	d.ilerle()
	s := dokploy.Sira{Bekleyen: len(d.bekleyen) > 0, Calisan: d.suren != "", Toplam: len(d.bekleyen)}
	if d.suren != "" {
		s.Toplam++
	}
	if d.simdi.Before(d.mesgul) {
		s.Toplam++
	}
	if err := d.hata["kuyruk"]; err != nil {
		return dokploy.Sira{}, err
	}
	return s, nil
}

func (d *dunya) SiradanCikar(context.Context, string) error {
	d.yazdi("kuyruktan sil")
	if !d.silinmez {
		d.bekleyen = nil
	}
	return d.hata["silme"]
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
	return docker.Servis{Imaj: d.tanim, Guncelleme: d.swarm}, d.hata["servis"]
}

func (d *dunya) KosanGorevler(context.Context, string, string) ([]docker.Gorev, error) {
	d.ilerle()
	s := "healthy"
	if d.kosan == d.kotu && d.kotuluk == "sagliksiz" {
		s = "unhealthy"
	}
	if d.gorevler != nil {
		return d.gorevler(d.kosan), d.hata["gorevler"]
	}
	return []docker.Gorev{{Ozet: d.kosan, Saglik: s}}, d.hata["gorevler"]
}

func (d *dunya) Ozet(context.Context, string, string) (string, error) { return d.ghcr, d.hata["ghcr"] }

func (d *dunya) Kod(context.Context, string) (int, error) {
	if d.simdi.Before(d.disKesik) {
		return 0, errors.New("dial tcp 192.0.2.7:443")
	}
	if d.kosan == d.kotu && d.kotuluk == "dis" {
		return 503, nil
	}
	return 200, nil
}

// Derleme dışarıdan görünen sayfanın derlemesidir.
func (d *dunya) Derleme(context.Context, string) (string, error) {
	if d.simdi.Before(d.disKesik) {
		return "", errors.New("dial tcp 192.0.2.7:443")
	}
	if d.kosan == d.kotu && d.kotuluk == "sayfa" {
		return strings.Repeat("b", 40), nil
	}
	return pl.KaynakSHA, nil
}

func (d *dunya) ProductionKonusu(context.Context, string) (string, error) {
	d.izOkuma++
	if d.kapida != nil {
		d.kapida()
	}
	return d.konu, d.hata["iz"]
}

// kos Kos'u çağırır. olum dediyse süreç ölür: oldu true döner, sonuç yoktur.
func (d *dunya) kos(u politika.Urun) (s Sonuc, oldu_ bool) {
	d.t.Helper()
	return d.kosPlan(u, pl)
}

func (d *dunya) kosPlan(u politika.Urun, p plan.Urun) (s Sonuc, oldu_ bool) {
	d.t.Helper()
	y := &Uygulayici{Dokploy: d, Denetci: &sunucu.Denetci{Dokploy: d, Docker: d, GHCR: d, Saglik: d, Isaret: d, Iz: d}, Sureler: UrunSureleri(u),
		GocIsi:  d.gocIsi,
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
	if d.goc != nil {
		y.Denetci.Goc = &sunucu.GocKaynaklari{Veritabani: d.goc, Dokploy: d.goc, Docker: d.goc, GocIsi: d.goc, BosAlan: func(string) (int64, error) { return 1 << 40, nil },
			DokumHazir: func() error { return nil }}
	}
	var isaret Isaret = sadeIsaret{d.k}
	if d.bellek != nil {
		y.Dokploy, isaret = kesilenDokploy{d}, d.bellek
		if d.gocIsi != nil {
			y.GocIsi = kesilenIs{d.gocIsi, d}
		}
	}
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(oldu); !ok {
				panic(r)
			}
			oldu_ = true
		}
	}()
	ctx := d.ctx
	if ctx == nil {
		ctx = d.t.Context()
	}
	s, err := y.Kos(ctx, isaret, u, p, kosu)
	if err != nil {
		if ctx.Err() != nil && errors.Is(err, context.Canceled) {
			return s, true
		}
		d.t.Fatal(err)
	}
	return s, false
}

func (d *dunya) isaret() bool {
	_, var_, err := d.yarimOku()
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

// Dış adresi olmayan üründe siteye hiç sorulmaz (sahte site burada hep bağlantıyı reddeder); karar görevlerin sağlığıyla
// verilir ve bakılmadığı satırlara yazılır.
func TestDisAdresiOlmayanUrun(t *testing.T) {
	u := urun
	u.Saglik, u.SaglikKod, u.Isaretli = "", 0, ""
	kur := func() *dunya {
		d := yeni(t)
		d.disKesik = d.simdi.Add(24 * time.Hour)
		return d
	}
	d := kur()
	s, _ := d.kos(u)
	d.bek(s, Yayinda, false, alanHedef, hedef)
	if !strings.Contains(rapor.Ozet(d.satirlar), "dış sağlık denetlenmedi") {
		t.Fatalf("bakılmadığı yazılmadı:\n%s", rapor.Ozet(d.satirlar))
	}
	// Görevler yazımdan önce sağlıksızsa hiçbir şey yazılmaz.
	d = kur()
	d.kotu, d.kotuluk = onceki, "sagliksiz"
	s, _ = d.kos(u)
	d.bek(s, Bekle, false, alanEtiket, onceki)
	if len(d.yazimlar) != 0 || len(s.Sagliksiz) == 0 || s.Neden != "görevler sağlıklı değil" {
		t.Fatalf("yazımlar %v, neden %q", d.yazimlar, s.Neden)
	}
	// Yeni imajın görevleri sağlıksızsa ya da kabın sağlık denetimi yoksa yayın tutmamıştır.
	for _, saglik := range []string{"unhealthy", "yok"} {
		d = kur()
		d.gorevler = func(kosan string) []docker.Gorev {
			if kosan == hedef {
				return []docker.Gorev{{Ozet: kosan, Saglik: saglik}}
			}
			return []docker.Gorev{{Ozet: kosan, Saglik: "healthy"}}
		}
		if s, _ = d.kos(u); s.Tur == Yayinda || d.kosan != onceki {
			t.Fatalf("%s: sonuç %d (%s), koşan %s", saglik, s.Tur, s.Neden, rapor.KisaOzet(d.kosan))
		}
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
		"site zaten sağlıksız":       {func(d *dunya) { d.kotu, d.kotuluk = onceki, "dis" }, Bekle},
		"siteye bağlanılamıyor":      {func(d *dunya) { d.disKesik = d.simdi.Add(time.Hour) }, Bekle},
		"önceki dağıtım sürüyor":     {func(d *dunya) { d.kayitli[0].Durum = "running" }, Bekle},
		"kuyruk dolu":                {func(d *dunya) { d.mesgul = d.simdi.Add(time.Hour) }, Bekle},
		"dağıtımlar okunamıyor":      {func(d *dunya) { d.hata["dagitim"] = ag }, Bekle},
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
			// Yalnız sitenin kötü yanıtı ayrıca söylenir: çağıran onu birkaç dakika bekler.
			if (len(s.Sagliksiz) > 0) != (ad == "site zaten sağlıksız") {
				t.Fatalf("sağlıksız satırları %v", s.Sagliksiz)
			}
		})
	}
}

// Yeni imaj sağlıksızken Dokploy da okunamıyor: ajan tutmayan yazımdan sonra araya giren yayını bir kez sorar, yanıt
// beklemez. Bozuk imaj koşarken geri dönüş ve haber gecikmesin.
func TestArayaBakisGeciktirmez(t *testing.T) {
	for ad, d := range map[string]struct {
		kur  func(*dunya) (politika.Urun, plan.Urun)
		sure func(Sureler) time.Duration // ajanın kendi beklemeleri
	}{
		"göçsüz ürün":               {func(*dunya) (politika.Urun, plan.Urun) { return urun, pl }, func(s Sureler) time.Duration { return s.Yerlesme + s.Yon }},
		"göçü ayrı işte":            {func(d *dunya) (politika.Urun, plan.Urun) { u, p, _ := ayriIs(d); return u, p }, func(s Sureler) time.Duration { return s.Yerlesme + s.Yon }},
		"açılışta göçlü (dönülmez)": {func(d *dunya) (politika.Urun, plan.Urun) { return goclu(d, yeniGoc) }, func(s Sureler) time.Duration { return s.Yerlesme }},
	} {
		t.Run(ad, func(t *testing.T) {
			w := yeni(t)
			u, p := d.kur(w)
			w.kotu, w.kotuluk = hedef, "sagliksiz"
			w.dagit = func() (bool, error) { w.dagit, w.hata["uygulama"] = nil, errors.New("HTTP 502"); return true, nil }
			s, _ := w.kosPlan(u, p)
			w.bek(s, Yarim, true, alanHedef, hedef)
			if gecen, enCok := w.simdi.Sub(saat0), d.sure(UrunSureleri(u))+w.surer+time.Minute; gecen > enCok {
				t.Errorf("ajan %s sonra durdu, en çok %s olmalı (%s)", gecen, enCok, s.Neden)
			}
		})
	}
}

// GitHub'ın kimliksiz okuma sınırı dar: production dalı ancak öbür kapılar geçince okunur.
func TestIzEnSonda(t *testing.T) {
	d := yeni(t)
	d.disKesik = d.simdi.Add(time.Hour)
	d.mesgul = d.simdi.Add(time.Minute)
	for range 3 {
		if s, _ := d.kos(urun); s.Tur != Bekle || d.izOkuma != 0 {
			t.Fatalf("sonuç %d, %d okuma", s.Tur, d.izOkuma)
		}
		d.simdi = d.simdi.Add(time.Minute)
	}
	d.disKesik = time.Time{}
	d.dagit = func() (bool, error) { d.disKesik = d.simdi.Add(4 * time.Minute); return true, nil }
	s, _ := d.kos(urun)
	d.bek(s, Yayinda, false, alanHedef, hedef)
	if d.izOkuma != 2 { // ilk yazımdan önce ve doğrulamanın sonunda
		t.Fatalf("%d okuma", d.izOkuma)
	}
}

// Kuyruk doluyken yazım başlamaz; kilit bırakılır, boşalınca yeniden denenir.
func TestDokployMesgulkenYazilmaz(t *testing.T) {
	d := yeni(t)
	d.mesgul = d.simdi.Add(3 * time.Minute)
	bas := d.simdi
	s, _ := d.kos(urun)
	d.bek(s, Bekle, false, alanEtiket, onceki)
	if len(d.yazimlar) != 0 || d.simdi != bas {
		t.Fatalf("yazımlar %v, kilit altında %s beklendi", d.yazimlar, d.simdi.Sub(bas))
	}
	d.simdi = d.mesgul
	s, _ = d.kos(urun)
	d.bek(s, Yayinda, false, alanHedef, hedef)
}

// İstekten hemen sonra kuyruğa başka bir uygulamanın dağıtımı girer.
func TestKuyruktaBekleme(t *testing.T) {
	girer := func(d *dunya, sure time.Duration) {
		d.dagit = func() (bool, error) { d.mesgul = d.simdi.Add(sure); return true, nil }
	}
	t.Run("3 dakika: beklenir, yayın sürer", func(t *testing.T) {
		d := yeni(t)
		girer(d, 3*time.Minute)
		s, _ := d.kos(urun)
		d.bek(s, Yayinda, false, alanHedef, hedef)
	})
	t.Run("sırada geçen süre yayının süresini yemez", func(t *testing.T) {
		d := yeni(t)
		girer(d, 290*time.Second)
		d.surer = 230 * time.Second
		d.gorevler = yavasGorevler(d, 230*time.Second)
		s, _ := d.kos(urun)
		d.bek(s, Yayinda, false, alanHedef, hedef)
	})
	t.Run("6 dakika: istek silinir, düşüş sayılmaz, sonra yeniden denenir", func(t *testing.T) {
		d := yeni(t)
		girer(d, 6*time.Minute)
		s, _ := d.kos(urun)
		d.bek(s, Baslamadi, false, alanOnceki, onceki)
		if strings.Join(d.yazimlar, ", ") != "imaj dddddddddddd, dağıtım, kuyruktan sil, imaj eeeeeeeeeeee" {
			t.Fatalf("yazımlar %v", d.yazimlar)
		}
		d.simdi, d.dagit = d.simdi.Add(2*time.Minute), nil
		if d.ilerle(); d.kosan != onceki || len(d.kayitli) != 1 {
			t.Fatal("silinen istek yine de çalıştı")
		}
		s, _ = d.kos(urun)
		d.bek(s, Yayinda, false, alanHedef, hedef)
	})
	t.Run("istek silinemiyor: geri dönülür", func(t *testing.T) {
		d := yeni(t)
		d.silinmez, d.tanim = true, alanOnceki
		girer(d, time.Hour)
		s, _ := d.kos(urun)
		d.bek(s, GeriAlindi, false, alanOnceki, onceki)
		if !strings.HasPrefix(s.Neden, "geri alındı; kuyrukta bekleyen istek eski imajı dağıtacak; neden: ") {
			t.Fatalf("neden %q", s.Neden)
		}
	})
	t.Run("istek silinemiyor, servis tanımı etikette: insan bakar", func(t *testing.T) {
		d := yeni(t)
		d.silinmez = true
		girer(d, time.Hour)
		s, _ := d.kos(urun)
		d.bek(s, Yarim, true, alanOnceki, onceki)
		if !strings.HasSuffix(s.Neden, "bekleyen istek eski imajı dağıtacak") {
			t.Fatalf("neden %q", s.Neden)
		}
	})
	t.Run("silerken başladı: yayın sürer", func(t *testing.T) {
		d := yeni(t)
		d.silinmez = true
		girer(d, 5*time.Minute)
		s, _ := d.kos(urun)
		d.bek(s, Yayinda, false, alanHedef, hedef)
	})
	t.Run("kuyruk okunamıyor: dağıtım süresi kadar beklenir", func(t *testing.T) {
		d := yeni(t)
		d.hata["kuyruk"] = errors.New("HTTP 404")
		girer(d, 3*time.Minute)
		s, _ := d.kos(urun)
		d.bek(s, Yayinda, false, alanHedef, hedef)
	})
	t.Run("kuyruk okunamıyor, dağıtım hiç başlamıyor", func(t *testing.T) {
		d := yeni(t)
		d.hata["kuyruk"] = errors.New("HTTP 404")
		girer(d, time.Hour)
		s, _ := d.kos(urun)
		d.bek(s, Baslamadi, false, alanOnceki, onceki)
	})
	t.Run("geri dönüşün isteği silinmez", func(t *testing.T) {
		d := yeni(t)
		d.kotu, d.kotuluk = hedef, "sagliksiz"
		d.dagit = func() (bool, error) {
			if d.dagitimSayisi() == 2 {
				d.mesgul = d.simdi.Add(3 * time.Minute)
			}
			return true, nil
		}
		s, _ := d.kos(urun)
		d.bek(s, GeriAlindi, false, alanOnceki, onceki)
		if strings.Contains(strings.Join(d.yazimlar, ", "), "sil") {
			t.Fatalf("yazımlar %v", d.yazimlar)
		}
	})
}

// Ajan iptalin ortasında ölürse yeniden başlayınca yayını sürdürmez, iptali bitirir.
func TestIptalSirasindaOlum(t *testing.T) {
	d := yeni(t)
	d.dagit = func() (bool, error) { return false, errors.New("zaman aşımı") }
	n := 0
	d.imajYaz = func() error {
		if n++; n == 2 {
			panic(oldu{})
		}
		return nil
	}
	if _, oldu := d.kos(urun); !oldu {
		t.Fatal("süreç ölmedi")
	}
	if y, _, _ := d.k.YarimOku(); y.Yon != gunluk.YonIptal || d.alan != alanHedef {
		t.Fatalf("işaret %+v, alan %s", y, d.alan)
	}
	s, _ := d.kos(urun)
	d.bek(s, Baslamadi, false, alanOnceki, onceki)
	if d.dagitimSayisi() != 1 {
		t.Fatalf("yazımlar %v", d.yazimlar)
	}
}

// yavasGorevler: iki görev; dağıtımdan sonra yenisi sure boyunca başlıyor, eskisi o sırada hâlâ koşuyor.
func yavasGorevler(d *dunya, sure time.Duration) func(string) []docker.Gorev {
	var gecis time.Time
	son := d.kosan
	return func(kosan string) []docker.Gorev {
		if kosan != son {
			son, gecis = kosan, d.simdi.Add(sure)
		}
		if d.simdi.Before(gecis) {
			eski := onceki
			if kosan == onceki {
				eski = hedef
			}
			return []docker.Gorev{{Ozet: kosan, Saglik: "starting"}, {Ozet: eski, Saglik: "healthy"}, {Saglik: docker.KapYok}}
		}
		return []docker.Gorev{{Ozet: kosan, Saglik: "healthy"}, {Ozet: kosan, Saglik: "healthy"}}
	}
}

// Birden çok görev: güncelleme arasında eski ve yeni görev birlikte koşar.
func TestBirdenCokGorev(t *testing.T) {
	t.Run("güncelleme bitene dek beklenir", func(t *testing.T) {
		d := yeni(t)
		d.gorevler = yavasGorevler(d, 90*time.Second)
		s, _ := d.kos(urun)
		d.bek(s, Yayinda, false, alanHedef, hedef)
	})
	t.Run("ajan güncellemenin ortasında ölür", func(t *testing.T) {
		d := yeni(t)
		d.gorevler = yavasGorevler(d, 90*time.Second)
		d.olum = func() bool { return d.kosan == hedef }
		if _, oldu := d.kos(urun); !oldu {
			t.Fatal("süreç ölmedi")
		}
		d.olum = nil
		s, _ := d.kos(urun)
		d.bek(s, Yayinda, false, alanHedef, hedef)
		if d.dagitimSayisi() != 1 {
			t.Fatalf("yazımlar %v", d.yazimlar)
		}
	})
	t.Run("görevlerden biri yeni özette sağlıksız", func(t *testing.T) {
		d := yeni(t)
		d.gorevler = func(kosan string) []docker.Gorev {
			g := []docker.Gorev{{Ozet: kosan, Saglik: "healthy"}, {Ozet: kosan, Saglik: "healthy"}}
			if kosan == hedef {
				g[1].Saglik = "unhealthy"
			}
			return g
		}
		s, _ := d.kos(urun)
		d.bek(s, GeriAlindi, false, alanOnceki, onceki)
	})
}

func TestGeriDonus(t *testing.T) {
	for ad, tc := range map[string]struct {
		boz    func(d *dunya)
		dagita int // toplam dağıtım isteği
	}{
		"görevler sağlıksız": {func(d *dunya) { d.kotuluk = "sagliksiz" }, 2},
		// Görevler zaten eski özette ama servis tanımı ":production": yeniden başlayan görev düşen imajla gelirdi.
		"Swarm kendisi geri döndü, tanım etikette": {func(d *dunya) { d.kotuluk = "swarm" }, 2},
		"Dokploy dağıtımı düştü, tanım etikette":   {func(d *dunya) { d.kotuluk = "duser" }, 2},
		// Tanım da eski özete sabitse yalnız imaj alanı döner.
		"Swarm kendisi geri döndü": {func(d *dunya) { d.tanim, d.kotuluk = alanOnceki, "swarm" }, 1},
		"Dokploy dağıtımı düştü":   {func(d *dunya) { d.tanim, d.kotuluk = alanOnceki, "duser" }, 1},
		// Tanım eski özette ama bir görev hâlâ yenisinde.
		"Swarm geri döndü, görev kaldı": {func(d *dunya) {
			d.tanim, d.kotuluk = alanOnceki, "swarm"
			d.gorevler = func(kosan string) []docker.Gorev {
				g := []docker.Gorev{{Ozet: kosan, Saglik: "healthy"}, {Ozet: kosan, Saglik: "healthy"}}
				if d.swarm == "rollback_completed" {
					g[1].Ozet = hedef
				}
				return g
			}
		}, 2},
		"dış sağlık tutmuyor":   {func(d *dunya) { d.kotuluk = "dis" }, 2},
		"sayfa eski derlemenin": {func(d *dunya) { d.kotuluk = "sayfa" }, 2},
		"dağıtım isteği reddedildi": {func(d *dunya) {
			d.dagit = func() (bool, error) {
				if d.dagitimSayisi() == 1 {
					return false, &dokploy.HTTPHatasi{Kod: 400}
				}
				return true, nil
			}
		}, 2},
		"Dokploy alanı kaydetmiyor": {func(d *dunya) { d.yutulan = true; d.alan, d.tanim = alanOnceki, alanOnceki }, 0},
		"alan yazımı hiç ulaşmıyor": {func(d *dunya) {
			d.tanim = alanOnceki
			d.imajYaz = func() error { d.imajYaz = nil; return errors.New("zaman aşımı") }
		}, 0},
	} {
		t.Run(ad, func(t *testing.T) {
			d := yeni(t)
			d.kotu = hedef
			tc.boz(d)
			s, _ := d.kos(urun)
			d.bek(s, GeriAlindi, false, alanOnceki, onceki)
			if d.tanim != alanOnceki {
				t.Fatalf("servis tanımı %s", d.tanim)
			}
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
	for _, yanit := range []error{errors.New("zaman aşımı"), &dokploy.HTTPHatasi{Kod: 502}} {
		d := yeni(t)
		d.dagit = func() (bool, error) { return true, yanit }
		d.imajYaz = func() error { d.alan = alanHedef; return errors.New("zaman aşımı") }
		s, _ := d.kos(urun)
		d.bek(s, Yayinda, false, alanHedef, hedef)
		if len(d.yazimlar) != 2 {
			t.Fatalf("istek yinelendi: %v", d.yazimlar)
		}
	}
	// Kayıt ve kuyruk göstermiyor ama servis tanımı yeni özete geçmiş: dokunulmamış sayılmaz, eski özet dağıtılır.
	// Düzeltme yayınında dönülmez, insan bakar.
	for _, duzeltme := range []bool{false, true} {
		d := yeni(t)
		d.dagit = func() (bool, error) {
			if d.dagitimSayisi() == 1 {
				d.tanim = alanHedef
				return false, errors.New("zaman aşımı")
			}
			return true, nil
		}
		p := pl
		p.Duzeltme = duzeltme
		s, _ := d.kosPlan(urun, p)
		if duzeltme {
			d.bek(s, Yarim, true, alanOnceki, onceki)
		} else {
			d.bek(s, GeriAlindi, false, alanOnceki, onceki)
		}
		if d.dagitimSayisi() == 1 != duzeltme {
			t.Fatalf("düzeltme=%v, yazımlar %v", duzeltme, d.yazimlar)
		}
	}
	// Hiç ulaşmamış: kayıtta da kuyrukta da yok. Görevlere dokunulmadı, düşüş sayılmaz.
	d := yeni(t)
	d.dagit = func() (bool, error) { return false, errors.New("zaman aşımı") }
	s, _ := d.kos(urun)
	d.bek(s, Baslamadi, false, alanOnceki, onceki)
	if d.dagitimSayisi() != 1 {
		t.Fatalf("yazımlar %v", d.yazimlar)
	}
}

// Görevler yeni özette sağlıklıyken yalnız dışarıdan bağlanılamıyorsa ajan yönün süresi bitene dek bekler ve geri dönmez.
// Site kötü yanıt vermeye başlarsa döner.
func TestDisKesinti(t *testing.T) {
	for sure, tc := range map[time.Duration]struct {
		tur    Tur
		isaret bool
	}{
		45 * time.Second: {Yayinda, false},
		8 * time.Minute:  {Yayinda, false},
		time.Hour:        {Yarim, true},
	} {
		d := yeni(t)
		d.dagit = func() (bool, error) {
			if d.dagitimSayisi() == 1 {
				d.disKesik = d.simdi.Add(50*time.Second + sure)
			}
			return true, nil
		}
		bas := d.simdi
		d.olum = func() bool { // kesinti sürerken Swarm da bir kez okunamaz
			if delete(d.hata, "servis"); d.simdi.Sub(bas) == 6*time.Minute {
				d.hata["servis"] = errors.New("docker: zaman aşımı")
			}
			return false
		}
		s, _ := d.kos(urun)
		d.bek(s, tc.tur, tc.isaret, alanHedef, hedef)
		if gecen := d.simdi.Sub(bas); d.dagitimSayisi() != 1 || gecen > 11*time.Minute {
			t.Fatalf("%s: %d dağıtım, %s", sure, d.dagitimSayisi(), gecen)
		}
		if tc.isaret && !strings.Contains(s.Neden, "yeni özet koşuyor, geri dönülmedi") {
			t.Fatalf("neden %q", s.Neden)
		}
		if tc.isaret && s.Donus != sunucu.DonusUlasilmaz {
			t.Fatalf("dönüş kararı %q", s.Donus)
		}
	}
	d := yeni(t)
	d.kotu, d.kotuluk = hedef, "dis"
	d.dagit = func() (bool, error) {
		if d.dagitimSayisi() == 1 {
			d.disKesik = d.simdi.Add(5 * time.Minute)
		}
		return true, nil
	}
	s, _ := d.kos(urun)
	d.bek(s, GeriAlindi, false, alanOnceki, onceki)
}

// Düzeltme yayını: site yayından önce zaten bozuk. Ajan bunu bilgi olarak yazar ve yayını yapar; yayın da tutmazsa bozuk
// eski imaja kendiliğinden dönmez.
func TestDuzeltmeYayini(t *testing.T) {
	p := pl
	p.Duzeltme = true
	bozuklar := map[string]func(d *dunya){
		"site 503":            func(d *dunya) { d.kotu, d.kotuluk = onceki, "dis" },
		"siteye bağlanılamaz": func(d *dunya) { d.disKesik = d.simdi.Add(30 * time.Second) },
		"görev yok": func(d *dunya) {
			d.gorevler = func(kosan string) []docker.Gorev {
				if kosan == onceki {
					return nil
				}
				return []docker.Gorev{{Ozet: kosan, Saglik: "healthy"}}
			}
		},
		"görev açılıp düşüyor": func(d *dunya) {
			d.gorevler = func(kosan string) []docker.Gorev {
				if kosan == onceki {
					return []docker.Gorev{{Saglik: docker.KapYok}}
				}
				return []docker.Gorev{{Ozet: kosan, Saglik: "healthy"}}
			}
		},
	}
	for ad, boz := range bozuklar {
		t.Run(ad, func(t *testing.T) {
			d := yeni(t)
			boz(d)
			s, _ := d.kosPlan(urun, p)
			d.bek(s, Yayinda, false, alanHedef, hedef)
		})
		t.Run(ad+", dağıtım başlamıyor", func(t *testing.T) {
			d := yeni(t)
			boz(d)
			d.dagit = func() (bool, error) { return false, errors.New("zaman aşımı") }
			s, _ := d.kosPlan(urun, p)
			d.bek(s, Baslamadi, false, alanOnceki, onceki)
		})
	}
	t.Run("yayın da tutmuyor", func(t *testing.T) {
		d := yeni(t)
		d.kotu, d.kotuluk = hedef, "sagliksiz"
		s, _ := d.kosPlan(urun, p)
		d.bek(s, Yarim, true, alanHedef, hedef)
		if d.dagitimSayisi() != 1 || !strings.Contains(s.Neden, "geri dönüş elle") || s.Donus != sunucu.DonusDuzeltme {
			t.Fatalf("%q %v", s.Neden, d.yazimlar)
		}
	})
	t.Run("öbür kapılar yerinde", func(t *testing.T) {
		d := yeni(t)
		d.konu = "Yayın (toplu 4243)"
		s, _ := d.kosPlan(urun, p)
		d.bek(s, Yazilmadi, false, alanEtiket, onceki)
	})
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
	y := &Uygulayici{Dokploy: d, Denetci: &sunucu.Denetci{Dokploy: d, Docker: d, GHCR: d, Saglik: d, Isaret: d, Iz: d}, Sureler: UrunSureleri(urun),
		Saat: func() time.Time { return d.simdi },
		Uyu:  func(ctx context.Context, _ time.Duration) error { iptal(); return ctx.Err() }}
	if _, err := y.Kos(ctx, sadeIsaret{d.k}, urun, pl, kosu); !errors.Is(err, context.Canceled) || !d.isaret() {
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
		if s.Donus != sunucu.DonusVar {
			t.Fatalf("dönüş kararı %q", s.Donus)
		}
	})
	t.Run("Dokploy hiçbir dağıtımı kabul etmiyor", func(t *testing.T) {
		d := yeni(t)
		d.dagit = func() (bool, error) { return false, &dokploy.HTTPHatasi{Kod: 400} }
		s, _ := d.kos(urun)
		d.bek(s, Yarim, true, alanOnceki, onceki)
	})
	t.Run("geri dönüşün isteği kuyrukta kaldı", func(t *testing.T) {
		d := yeni(t)
		d.kotu, d.kotuluk = hedef, "sagliksiz"
		d.dagit = func() (bool, error) {
			if d.dagitimSayisi() == 2 {
				d.mesgul = d.simdi.Add(time.Hour)
			}
			return true, nil
		}
		s, _ := d.kos(urun)
		d.bek(s, Yarim, true, alanOnceki, hedef)
		if !strings.HasSuffix(s.Neden, "bekleyen istek eski imajı dağıtacak") || strings.Contains(strings.Join(d.yazimlar, ", "), "sil") {
			t.Fatalf("neden %q, yazımlar %v", s.Neden, d.yazimlar)
		}
		// Sırası gelince eski imaj gerçekten gelir.
		d.simdi = d.mesgul.Add(5 * time.Minute)
		d.ilerle()
		d.simdi = d.simdi.Add(5 * time.Minute)
		if d.ilerle(); d.kosan != onceki {
			t.Fatalf("koşan %s", d.kosan)
		}
	})
	t.Run("geri dönüş başlamıyor, kuyruk da okunamıyor", func(t *testing.T) {
		d := yeni(t)
		d.kotu, d.kotuluk = hedef, "sagliksiz"
		d.dagit = func() (bool, error) {
			if d.dagitimSayisi() == 2 {
				d.hata["kuyruk"] = errors.New("HTTP 404")
				d.mesgul = d.simdi.Add(time.Hour)
			}
			return true, nil
		}
		s, _ := d.kos(urun)
		d.bek(s, Yarim, true, alanOnceki, hedef)
		if !strings.Contains(s.Neden, "bekleyen istek varsa eski imajı dağıtacak") {
			t.Fatalf("neden %q", s.Neden)
		}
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
	t.Run("dağıtım hiç bitmiyor", func(t *testing.T) {
		d := yeni(t)
		d.surer = 3 * time.Hour
		s, _ := d.kos(urun)
		d.bek(s, Yarim, true, alanHedef, onceki)
		if d.dagitimSayisi() != 1 {
			t.Fatalf("%q %v", s.Neden, d.yazimlar)
		}
	})
	t.Run("yayından önce de aynı özet koşuyordu", func(t *testing.T) {
		d := yeni(t)
		d.kosan, d.alan = hedef, alanEtiket
		d.dagit = func() (bool, error) { d.kotu, d.kotuluk = hedef, "dis"; return true, nil }
		d.kayitli[0].Durum = "error"
		p := pl
		p.OncekiOzet = hedef
		s, _ := d.kosPlan(urun, p)
		d.bek(s, Yarim, true, alanHedef, hedef)
		if s.Donus != sunucu.DonusAyniOzet {
			t.Fatalf("dönüş kararı %q", s.Donus)
		}
	})
}

// Yeni özetin süresi dolunca geri dönüş kendi süresiyle başlar.
func TestIleriSureDolar(t *testing.T) {
	d := yeni(t)
	d.surer = 230 * time.Second
	d.gorevler = yavasGorevler(d, 230*time.Second)
	bas := d.simdi
	d.imajYaz = func() error { d.hata["uygulama"] = errors.New("HTTP 502"); return nil }
	d.olum = func() bool {
		switch gecen := d.simdi.Sub(bas); {
		case gecen == time.Minute:
			delete(d.hata, "uygulama")
			d.imajYaz = nil
		case gecen >= 11*time.Minute:
			delete(d.hata, "dagitim")
		case gecen >= 530*time.Second: // görevler yerleşti, sıra doğrulamada
			d.hata["dagitim"] = errors.New("HTTP 502")
		}
		return false
	}
	s, _ := d.kos(urun)
	d.bek(s, GeriAlindi, false, alanOnceki, onceki)
	if !strings.Contains(s.Neden, errSure.Error()) {
		t.Fatalf("neden %q", s.Neden)
	}
	if gecen := d.simdi.Sub(bas); gecen < 15*time.Minute || gecen > 20*time.Minute {
		t.Fatalf("kilit %s tutuldu", gecen)
	}
}

// Ajan dağıtım istedikten sonra bir saatten uzun kapalı kalır. Süre onun kapalı kaldığı zamanı saymaz; yeniden başlayınca
// tek bir okuma hatası da dışarıdaki bir kesinti de sağlam yayını geri aldırmaz.
func TestUzunKapaliKalma(t *testing.T) {
	d := yeni(t)
	d.olum = func() bool { return d.dagitimSayisi() == 1 }
	d.kos(urun)
	d.olum, d.simdi = nil, d.simdi.Add(61*time.Minute)
	d.hata["iz"], d.hata["ghcr"] = errors.New("HTTP 502"), errors.New("HTTP 502")
	for _, ad := range []string{"uygulama", "dagitim", "gorevler", "servis"} {
		d.hata[ad] = errors.New("HTTP 502")
	}
	donus := d.simdi.Add(90 * time.Second)
	d.olum = func() bool {
		if !d.simdi.Before(donus) {
			for _, ad := range []string{"uygulama", "dagitim", "gorevler", "servis"} {
				delete(d.hata, ad)
			}
		}
		return false
	}
	s, _ := d.kos(urun)
	d.bek(s, Yayinda, false, alanHedef, hedef)
	if len(d.yazimlar) != 2 {
		t.Fatalf("yeniden başlayınca yazdı: %v", d.yazimlar)
	}
}

// Yazım başladıktan sonra sunucu uzun süre okunamazsa kilit süresiz tutulmaz: ajan durur, işaret kalır.
func TestSurerkenOkunamayan(t *testing.T) {
	d := yeni(t)
	d.olum = func() bool { return d.dagitimSayisi() == 1 }
	d.kos(urun)
	d.olum, d.simdi = nil, d.simdi.Add(5*time.Minute)
	d.ilerle()
	d.hata["uygulama"] = errors.New("HTTP 502")
	bas := d.simdi
	s, _ := d.kos(urun)
	d.bek(s, Yarim, true, alanHedef, hedef)
	if gecen := d.simdi.Sub(bas); gecen > 21*time.Minute {
		t.Fatalf("kilit %s tutuldu", gecen)
	}
}

func TestBozukIsaret(t *testing.T) {
	d := yeni(t)
	if err := d.k.YarimYaz(gunluk.Yarim{Urun: "baska-urun", Yon: gunluk.YonIleri, Ozet: hedef}); err != nil {
		t.Fatal(err)
	}
	s, _ := d.kos(urun)
	d.bek(s, Yarim, true, alanEtiket, onceki)
	if len(d.yazimlar) != 0 || s.Donus != sunucu.DonusBelirsiz {
		t.Fatalf("yazdı: %v", d.yazimlar)
	}
}
