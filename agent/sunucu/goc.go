package sunucu

import (
	"context"
	"slices"
	"syscall"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/dokploy"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

// GocKaynaklari veritabanı olan ürünün göç kapılarının okuduklarıdır (testte sahte).
type GocKaynaklari struct {
	Veritabani interface {
		GocKaydi(ctx context.Context, veritabani, aracKilidi string) (veritabani.GocKaydi, error)
		Dogrula(ctx context.Context, veritabani, sorgu string) (bool, error)
		Mesgul(ctx context.Context, veritabani string, tablolar []string) (veritabani.Mesguliyet, error)
		TabloBoylari(ctx context.Context, veritabani string, tablolar []string) (veritabani.Boylar, error)
		Indeksler(ctx context.Context, veritabani string) (veritabani.Indeksler, error)
	}
	Dokploy interface {
		OrtamdaMi(ctx context.Context, id, ad, beklenen string) (bool, error)
	}
	Docker interface {
		OrtamdaMi(ctx context.Context, servis, ad, beklenen string) (bool, error)
		SaglikPayi(ctx context.Context, servis string) (time.Duration, error)
		KokDizin(ctx context.Context) (string, error)
	}
	// BosAlan yolun durduğu diskteki boş bayt sayısıdır.
	BosAlan func(yol string) (int64, error)
	// DokumHazir yayın öncesi dökümün alınabileceğini denetler (veritabani.Dokumcu.Hazir); döküm almaz.
	DokumHazir func() error
	// KilitBos ortak yayın kilidinin boş olduğunu söyler. Yalnız gölge kipte sorulur: orada kilit ajanda değildir ve bir
	// okuma sihirbazın o an koşan göçünü bekletebilir. Canlı kipte kilidi ajanın kendisi tutar.
	KilitBos func() bool
}

const (
	gocKipi, gocKipiAcik = "DATABASE_MIGRATIONS_MODE", "apply"
	// enBuyukAgir: kilit kurallarından muaf bir göç bundan büyük tabloya dokunuyorsa ajan durur.
	enBuyukAgir = 64 << 20
	// enAzDisk: göç, indeks ve döküm için gereken boş yer.
	enAzDisk = 15 << 30
	// Göçün tahmini süresi: göç başına bir saniye, dokunulan her 20 MB için bir saniye.
	gocHizi = 20 << 20
)

// GocOncesi göçlü ürünün yayından önceki kapılarıdır: göçler uygulanabilir mi ve veritabanı planın beklediği yerde mi.
// Göç kaydı production dalındaki son göçte ya da bu yayının göçlerinden birinde olabilir: önceki bir deneme göçleri
// uygulayıp düşmüşse veritabanı ileride kalır (göçler geri alınmaz). O sürüme kadar olan göçlerin nesneleri yerinde,
// sonrakilerinki yok olmalıdır.
//
// Koşan göç, uzun açık işlem ve tablolardaki eski kilitler geçicidir: çağıran bekleyip yeniden dener. Okuma, ortak kilidin
// tutulduğu yerde koşar; gölge kipte kilit doluysa veritabanına hiç bakılmaz.
func (d *Denetci) GocOncesi(ctx context.Context, u politika.Urun, p plan.Urun, adim string, golge bool) Sonuc {
	t := &toplayici{adim: adim, urun: u.Ad, canli: !golge, s: Sonuc{Gecti: true}}
	switch {
	case !d.gocOkunur(t, p):
		return t.s
	case golge && !d.kilitBos():
		t.bilgi("ortak kilit boş değil; gölge kipte veritabanına bakılmadı")
		return t.s
	}
	g, vt := d.Goc, u.Veritabani
	kayit, ok := d.gocKaydi(ctx, t, vt)
	if !ok {
		return t.s
	}
	surumler := []string{p.Gocler.ProductionSon}
	for _, x := range p.Gocler.Yeni {
		surumler = append(surumler, x.Surum)
	}
	if !slices.Contains(surumler, kayit.Surum) {
		t.kotu("göç kaydı %s; production dalındaki son göç %s, bu yayının göçlerinden biri de değil", kayit.Surum, p.Gocler.ProductionSon)
		return t.s
	}
	t.iyi("göç kaydı %s ve temiz", kayit.Surum)
	d.gocDogrula(ctx, t, vt, p.Gocler, kayit.Surum)

	var kalan []plan.Goc
	for _, x := range p.Gocler.Yeni {
		if x.Surum > kayit.Surum {
			kalan = append(kalan, x)
		}
	}
	if n := len(p.Gocler.Yeni) - len(kalan); n > 0 {
		t.bilgi("yayının %d göçü önceki bir denemede uygulanmış", n)
	}
	if len(kalan) == 0 {
		t.iyi("uygulanacak göç yok")
		return t.s
	}
	d.gocKipi(ctx, t, u)
	d.disk(ctx, t)
	if err := d.Goc.DokumHazir(); err != nil {
		t.kotu("yayın öncesi döküm alınamaz: şifreleme aracı ya da alıcısı hazır değil")
	}

	// Başlığı olmayan tek bir göç bile varsa hangi tabloya dokunulacağı bilinmez: hepsine bakılır.
	var tablolar []string
	basliksiz := slices.ContainsFunc(kalan, func(x plan.Goc) bool { return len(x.Kilit) == 0 })
	for _, x := range kalan {
		if !basliksiz {
			tablolar = append(tablolar, x.Kilit...)
		}
	}
	slices.Sort(tablolar)
	tablolar = slices.Compact(tablolar)
	if m, err := g.Veritabani.Mesgul(ctx, vt.Ad, tablolar); err != nil {
		t.okunamadi("açık işlemler okunamadı (%s)", hataSinifi(err))
	} else if m.UzunIslem > 0 || m.EskiKilit > 0 {
		t.gecici("göçü bekletecek iş var: %d uzun açık işlem, tablolarda %d eski kilit", m.UzunIslem, m.EskiKilit)
	} else {
		t.iyi("uzun açık işlem ve tablolarda eski kilit yok")
	}
	if x, err := g.Veritabani.Indeksler(ctx, vt.Ad); err != nil {
		t.okunamadi("indeksler okunamadı (%s)", hataSinifi(err))
	} else if x.Kurulan > 0 {
		t.gecici("%d indeks o an kuruluyor", x.Kurulan)
	} else if len(x.Gecersiz) > 0 {
		t.kotu("%d tamamlanmamış indeks var; önce o temizlenir", len(x.Gecersiz))
	}
	d.gocSuresi(ctx, t, u, kalan, tablolar)
	return t.s
}

// GocSonrasi göçlü ürünün dağıtımdan sonraki denetimleridir: kayıt planın son göçünde ve temiz, her göçün nesneleri yerinde,
// yasak göçlerinki yok, yarım kalan indeks yok. Süren göç geçicidir.
func (d *Denetci) GocSonrasi(ctx context.Context, u politika.Urun, p plan.Urun, golge bool) Sonuc {
	t := &toplayici{adim: "goc", urun: u.Ad, canli: !golge, s: Sonuc{Gecti: true}}
	switch {
	case !d.gocOkunur(t, p):
		return t.s
	case golge && !d.kilitBos():
		t.gecici("ortak kilit boş değil; göç kaydına sihirbaz kilidi bırakınca bakılır")
		return t.s
	}
	kayit, ok := d.gocKaydi(ctx, t, u.Veritabani)
	if !ok {
		return t.s
	}
	if kayit.Surum != p.Gocler.Son() {
		t.kotu("göç kaydı %s, beklenen %s", kayit.Surum, p.Gocler.Son())
		return t.s
	}
	t.iyi("göç kaydı %s ve temiz", kayit.Surum)
	d.gocDogrula(ctx, t, u.Veritabani, p.Gocler, kayit.Surum)
	if x, err := d.Goc.Veritabani.Indeksler(ctx, u.Veritabani.Ad); err != nil {
		t.okunamadi("indeksler okunamadı (%s)", hataSinifi(err))
	} else if p.Gocler.Var() && len(x.Gecersiz) > 0 {
		t.kotu("%d tamamlanmamış indeks var", len(x.Gecersiz))
	}
	return t.s
}

// GocKaydi geri dönüş kararından hemen önce okunan kayıttır (GeriAlma). Göçsüz üründe ve okunamazsa nil.
func (d *Denetci) GocKaydi(ctx context.Context, u politika.Urun) (*veritabani.GocKaydi, error) {
	if !u.Goc || d.Goc == nil {
		return nil, nil
	}
	k, err := d.Goc.Veritabani.GocKaydi(ctx, u.Veritabani.Ad, u.Veritabani.AracKilidi)
	if err != nil {
		return nil, err
	}
	return &k, nil
}

func (d *Denetci) gocOkunur(t *toplayici, p plan.Urun) bool {
	switch {
	case p.Gocler == nil:
		t.kotu("planda göç bilgisi yok")
	case d.Goc == nil:
		t.kotu("göç denetçisi yok")
	default:
		return true
	}
	return false
}

func (d *Denetci) kilitBos() bool { return d.Goc.KilitBos != nil && d.Goc.KilitBos() }

// gocKaydi kaydı okur ve temiz olduğunu denetler. "dirty" işareti koşan göçte de vardır; araç kilidi boşken art arda iki
// okumada aynı sürümde duruyorsa göç yarıda kalmıştır.
func (d *Denetci) gocKaydi(ctx context.Context, t *toplayici, vt politika.Veritabani) (veritabani.GocKaydi, bool) {
	var once veritabani.GocKaydi
	for n := 0; ; n++ {
		k, err := d.Goc.Veritabani.GocKaydi(ctx, vt.Ad, vt.AracKilidi)
		switch {
		case err != nil:
			t.okunamadi("göç kaydı okunamadı (%s)", hataSinifi(err))
		case k.KilitTutan > 0:
			t.gecici("göç sürüyor (kayıt %s)", k.Surum)
		case !k.Kirli:
			return k, true
		case n > 0 && k == once:
			t.kotu("göç %s yarıda kalmış (dirty); kayıt onarılmadan hiçbir imaj açılmaz", k.Surum)
		case n < 5:
			once = k
			select {
			case <-ctx.Done():
			case <-time.After(d.SaglikAraligi):
			}
			continue
		default:
			t.gecici("göç kaydı durulmadı")
		}
		return veritabani.GocKaydi{}, false
	}
}

// gocDogrula surum'e kadar olan göçlerin nesnelerinin yerinde, sonrakilerin ve yasak göçlerin nesnelerinin yok olduğunu
// doğrular.
func (d *Denetci) gocDogrula(ctx context.Context, t *toplayici, vt politika.Veritabani, g *plan.Gocler, surum string) {
	denetle := func(goc, sorgu string, beklenen bool, kotu string) bool {
		var_, err := d.Goc.Veritabani.Dogrula(ctx, vt.Ad, sorgu)
		if err != nil {
			t.okunamadi("göç %s doğrulanamadı (%s)", goc, hataSinifi(err))
		} else if var_ != beklenen {
			t.kotu(kotu, goc)
		}
		return err == nil && var_ == beklenen
	}
	uygulanan, bekleyen := 0, 0
	for _, x := range g.Yeni {
		if x.Surum <= surum {
			if denetle(x.Surum, x.Dogrulama, true, "göç %s kayıtta uygulanmış ama nesneleri yerinde değil") {
				uygulanan++
			}
		} else if denetle(x.Surum, x.Dogrulama, false, "göç %s kayıtta yok ama nesneleri veritabanında") {
			bekleyen++
		}
	}
	yasak := 0
	for _, x := range g.Yasak {
		if x.Surum == surum {
			t.kotu("yasak göç %s kayıtta", x.Surum)
		} else if denetle(x.Surum, x.Dogrulama, false, "yasak göç %s veritabanında") {
			yasak++
		}
	}
	if len(g.Yeni)+len(g.Yasak) > 0 {
		t.bilgi("doğrulama sorguları: %d göç yerinde, %d göç bekliyor, %d yasak göç yok", uygulanan, bekleyen, yasak)
	}
}

// gocKipi yeni imajın göçleri açılırken uygulayacağını doğrular: hem koşan serviste hem Dokploy'un dağıtacağı kayıtta.
func (d *Denetci) gocKipi(ctx context.Context, t *toplayici, u politika.Urun) {
	servis, err := d.Goc.Docker.OrtamdaMi(ctx, u.Uygulama, gocKipi, gocKipiAcik)
	var a dokploy.Uygulama
	kayitta := false
	if err == nil {
		if a, err = d.Dokploy.UygulamaBul(ctx, u.Uygulama); err == nil {
			kayitta, err = d.Goc.Dokploy.OrtamdaMi(ctx, a.ID, gocKipi, gocKipiAcik)
		}
	}
	switch {
	case err != nil:
		t.okunamadi("göç kipi okunamadı (%s)", hataSinifi(err))
	case !servis || !kayitta:
		t.kotu("%s hem serviste hem Dokploy kaydında %s olmalı", gocKipi, gocKipiAcik)
	default:
		t.iyi("göç kipi serviste ve Dokploy kaydında %s", gocKipiAcik)
	}
}

// BosAlan yolun durduğu diskte sıradan süreçlere açık boş bayt sayısıdır.
func BosAlan(yol string) (int64, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(yol, &s); err != nil {
		return 0, err
	}
	return int64(s.Bavail) * int64(s.Bsize), nil
}

func (d *Denetci) disk(ctx context.Context, t *toplayici) {
	kok, err := d.Goc.Docker.KokDizin(ctx)
	var bos int64
	if err == nil {
		bos, err = d.Goc.BosAlan(kok)
	}
	switch {
	case err != nil:
		t.okunamadi("boş disk okunamadı")
	case bos < enAzDisk:
		t.kotu("diskte %d GB boş; en az %d GB gerekir", bos>>30, int64(enAzDisk)>>30)
	default:
		t.iyi("diskte %d GB boş", bos>>30)
	}
}

// gocSuresi göçlerin, yeni görevin sağlık denetiminin tanıdığı sürede biteceğini tahmin eder: bitmezse Swarm görevi göçün
// ortasında öldürür. Kilit kurallarından muaf bir göç büyük bir tabloya dokunuyorsa da durulur.
func (d *Denetci) gocSuresi(ctx context.Context, t *toplayici, u politika.Urun, kalan []plan.Goc, tablolar []string) {
	for _, x := range kalan {
		if !x.Agir {
			continue
		}
		b, err := d.Goc.Veritabani.TabloBoylari(ctx, u.Veritabani.Ad, x.Kilit)
		switch {
		case err != nil:
			t.okunamadi("tablo boyları okunamadı (%s)", hataSinifi(err))
		case b.EnBuyuk > enBuyukAgir:
			t.kotu("göç %s kilit kurallarından muaf ve %d MB'lık bir tabloya dokunabilir; elle yayınlanır", x.Surum, b.EnBuyuk>>20)
		}
	}
	b, err := d.Goc.Veritabani.TabloBoylari(ctx, u.Veritabani.Ad, tablolar)
	if err != nil {
		t.okunamadi("tablo boyları okunamadı (%s)", hataSinifi(err))
		return
	}
	if b.Eksik > 0 {
		// Aynı yayının önceki göçü tabloyu açıyor olabilir.
		t.bilgi("göçlerin kilit başlığındaki %d tablo henüz yok", b.Eksik)
	}
	tahmin := time.Duration(int64(len(kalan))+b.Toplam/gocHizi) * time.Second
	pay, err := d.Goc.Docker.SaglikPayi(ctx, u.Uygulama)
	switch {
	case err != nil:
		t.okunamadi("sağlık denetiminin süresi okunamadı (%s)", hataSinifi(err))
	case pay == 0:
		t.bilgi("serviste sağlık denetimi yok; %d göç için tahmin %s", len(kalan), tahmin)
	case 2*tahmin > pay:
		t.kotu("%d göç yaklaşık %s sürer, sağlık denetimi %s tanıyor; elle yayınlanır", len(kalan), tahmin, pay)
	default:
		t.iyi("%d göç yaklaşık %s sürer, sağlık denetimi %s tanıyor", len(kalan), tahmin, pay)
	}
}

// gocOzeti göç kaydının geri alma metnindeki kısa halidir.
func gocOzeti(k *veritabani.GocKaydi) string {
	switch {
	case k == nil:
		return "okunmadı"
	case k.KilitTutan > 0:
		return k.Surum + ", göç sürüyor"
	case k.Kirli:
		return k.Surum + ", dirty"
	}
	return k.Surum + ", temiz"
}
