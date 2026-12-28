package sunucu

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"syscall"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/dokploy"
	"github.com/skylab-kulubu/skylab-infra/agent/gocisi"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

// Veritabani ürünün Postgres'inden okunanlardır.
type Veritabani interface {
	GocKaydi(ctx context.Context, v politika.Veritabani) (veritabani.GocKaydi, error)
	Dogrula(ctx context.Context, veritabani, sorgu string) (bool, error)
	Mesgul(ctx context.Context, veritabani string, tablolar []string) (veritabani.Mesguliyet, error)
	TabloBoylari(ctx context.Context, veritabani string, tablolar []string) (veritabani.Boylar, error)
	Indeksler(ctx context.Context, veritabani string) (veritabani.Indeksler, error)
	RolDenetimi(ctx context.Context, v politika.Veritabani) error
}

// GocKaynaklari veritabanı olan ürünün göç kapılarının okuduklarıdır (testte sahte).
type GocKaynaklari struct {
	Veritabani Veritabani
	Dokploy    interface {
		OrtamdaMi(ctx context.Context, id, ad, beklenen string, yokken bool) (bool, error)
	}
	Docker interface {
		OrtamdaMi(ctx context.Context, servis, ad, beklenen string, yokken bool) (bool, error)
		SaglikPayi(ctx context.Context, servis string) (time.Duration, error)
		KokDizin(ctx context.Context) (string, error)
	}
	// BosAlan yolun durduğu diskteki boş bayt sayısıdır.
	BosAlan func(yol string) (int64, error)
	// DokumDizini dökümlerin duracağı disktir; Docker'ınkinden ayrı olabilir.
	DokumDizini string
	// DokumHazir yayın öncesi dökümün alınabileceğini denetler (veritabani.Dokumcu.Hazir); döküm almaz.
	DokumHazir func() error
	// GocIsi göçü ayrı işte uygulanan üründe işin koşan uygulamadan aldığı adrese bakar (gocisi.Kosucu).
	GocIsi interface {
		Uygun(ctx context.Context, u politika.Urun) error
	}
	// KilitBos ortak yayın kilidinin boş olduğunu söyler. Yalnız gölge kipte sorulur: orada kilit ajanda değildir ve bir
	// okuma sihirbazın o an koşan göçünü bekletebilir. Canlı kipte kilidi ajanın kendisi tutar.
	KilitBos func() bool
}

const (
	gocKipi, gocKipiAcik, gocKipiKapali = "DATABASE_MIGRATIONS_MODE", "apply", "off"
	// enBuyukAgir: kilit kurallarından muaf bir göç bundan büyük tabloya dokunuyorsa ajan durur.
	enBuyukAgir = 64 << 20
	// enAzDisk: göç, indeks ve döküm için Docker'ın ve dökümlerin diskinde gereken boş yer.
	enAzDisk = 15 << 30
	// Göçün tahmini süresi: göç başına bir saniye, dokunulan her 20 MB için bir saniye.
	gocHizi = 20 << 20
)

// GocOncesi göçlü ürünün yayından önceki kapılarıdır: göçler uygulanabilir mi ve veritabanı planın beklediği yerde mi.
// Göç kaydı planın bildiği sürümlerden birinde olabilir: production dalının gerisinde (dal ilerlemiş, sunucuya yazılmamış)
// ya da ilerisinde (önceki bir deneme göçleri uygulayıp düşmüş, dal geri alınmış; göçler geri alınmaz). Kaynaktaki
// göçlerden kayda göre uygulanmış olanların nesneleri yerinde, ötekilerinki yok olmalıdır.
//
// Koşan göç, uzun açık işlem ve tablolardaki eski kilitler geçicidir: çağıran bekleyip yeniden dener. Okuma, ortak kilidin
// tutulduğu yerde koşar; gölge kipte kilit doluysa ya da arada alınırsa veritabanına bakılmaz.
func (d *Denetci) GocOncesi(ctx context.Context, u politika.Urun, p plan.Urun, adim string, golge bool) Sonuc {
	if !golge {
		return d.gocOncesi(ctx, u, p, adim, true)
	}
	bakan, k := d.kilideBakan()
	s := bakan.gocOncesi(ctx, u, p, adim, false)
	if k.doldu {
		t := &toplayici{adim: adim, urun: u.Ad, s: Sonuc{Gecti: true}}
		t.bilgi("ortak kilit boş değil; gölge kipte veritabanına bakılmadı")
		return t.s
	}
	return s
}

func (d *Denetci) gocOncesi(ctx context.Context, u politika.Urun, p plan.Urun, adim string, canli bool) Sonuc {
	t := &toplayici{adim: adim, urun: u.Ad, canli: canli, s: Sonuc{Gecti: true}}
	if !d.gocOkunur(t, p) {
		return t.s
	}
	g, vt := d.Goc, u.Veritabani
	kayit, ok := d.gocKaydi(ctx, t, vt)
	if !ok {
		return t.s
	}
	kalan, err := p.Gocler.Kalan(kayit.Surum, kayit.Uygulanan)
	if err != nil {
		t.kotu("göç kaydı %s, production dalındaki son göç %s: %v", kayit.Surum, p.Gocler.ProductionSon, err)
		return t.s
	}
	t.iyi("göç kaydı %s ve temiz", kayit.Surum)
	if kayit.Surum != p.Gocler.ProductionSon {
		t.bilgi("göç kaydı production dalındaki son göçten (%s) farklı; plan bu sürümü biliyor", p.Gocler.ProductionSon)
	}
	if n := slices.IndexFunc(kalan, func(x plan.Goc) bool { return x.Surum < kayit.Surum }); n >= 0 {
		t.bilgi("göç %s kayıtta atlanmış; araç onu da uygular", kalan[n].Surum)
	}
	d.roller(ctx, t, vt)
	if vt.Duzen == politika.GocAyriIs && !vt.KipAyariYok {
		// Uygulama göç yapamayan bir rolle koşar: bekleyen göç olmasa da kipi kapalı olmalı.
		d.gocKipi(ctx, t, u, gocKipiKapali)
	}
	d.gocDogrula(ctx, t, vt, p.Gocler, kayit)
	if len(kalan) == 0 {
		t.iyi("uygulanacak göç yok")
		return t.s
	}
	if !p.Gocler.OncekiAcilir {
		t.kotu("önceki imajın yeni şemayla açıldığı doğrulanmamış; geri dönüş yolu bilinmeden göç uygulanmaz")
	}
	if vt.Duzen != politika.GocAyriIs {
		d.gocKipi(ctx, t, u, gocKipiAcik)
	} else {
		d.gocIsineUygun(ctx, t, u)
	}
	d.disk(ctx, t)
	if err := d.Goc.DokumHazir(); err != nil {
		t.kotu("yayın öncesi döküm alınamaz: şifreleme aracı ya da alıcısı hazır değil")
	}

	tablolar, err := d.gocTablolari(ctx, t, vt, kalan)
	if err != nil {
		t.okunamadi("göçlerin tabloları okunamadı (%s)", hataSinifi(err))
		return t.s
	}
	kilitler := tablolar
	if len(kilitler) > 0 {
		// Göç aracı kaydını her göçte yazar.
		kilitler = append(slices.Clone(kilitler), vt.GocTablosu)
	}
	if m, err := g.Veritabani.Mesgul(ctx, vt.Ad, kilitler); err != nil {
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

// gocIsineUygun göç işinin koşabileceğine terfiden önce de bakar: sonra anlaşılırsa ürün terfi etmiş ama dağıtılmamış kalır.
func (d *Denetci) gocIsineUygun(ctx context.Context, t *toplayici, u politika.Urun) {
	if d.Goc.GocIsi == nil {
		t.kotu("ajan göç işini koşturamıyor")
		return
	}
	err := d.Goc.GocIsi.Uygun(ctx, u)
	var h *gocisi.Hata
	switch {
	case err == nil:
		t.iyi("uygulamanın veritabanı adresi göç işine uygun")
	case errors.As(err, &h) && !h.Belirsiz:
		t.kotu("%s", h.Neden)
	default:
		t.okunamadi("uygulamanın veritabanı adresi okunamadı")
	}
}

// GocSonrasi göçlü ürünün dağıtımdan sonraki denetimleridir: kayıt planın son göçünde ve temiz, her göçün nesneleri yerinde,
// yasak göçlerinki yok, yarım kalan indeks yok. Süren göç geçicidir.
func (d *Denetci) GocSonrasi(ctx context.Context, u politika.Urun, p plan.Urun, golge bool) Sonuc {
	if !golge {
		return d.gocSonrasi(ctx, u, p, true)
	}
	bakan, k := d.kilideBakan()
	s := bakan.gocSonrasi(ctx, u, p, false)
	if k.doldu {
		t := &toplayici{adim: "goc", urun: u.Ad}
		t.gecici("ortak kilit boş değil; göç kaydına sihirbaz kilidi bırakınca bakılır")
		return t.s
	}
	return s
}

func (d *Denetci) gocSonrasi(ctx context.Context, u politika.Urun, p plan.Urun, canli bool) Sonuc {
	t := &toplayici{adim: "goc", urun: u.Ad, canli: canli, s: Sonuc{Gecti: true}}
	if !d.gocOkunur(t, p) {
		return t.s
	}
	kayit, ok := d.gocKaydi(ctx, t, u.Veritabani)
	if !ok {
		return t.s
	}
	switch kalan, err := p.Gocler.Kalan(kayit.Surum, kayit.Uygulanan); {
	case err == nil && len(kalan) == 0:
	case kayit.Uygulanan == nil:
		t.kotu("göç kaydı %s, beklenen %s", kayit.Surum, p.Gocler.Son())
		return t.s
	case err != nil:
		t.kotu("göç kaydı plana uymuyor: %v", err)
		return t.s
	default:
		t.kotu("göç %s kayıtta yok; yayının %d göçü uygulanmamış", kalan[0].Surum, len(kalan))
		return t.s
	}
	t.iyi("göç kaydı %s ve temiz", kayit.Surum)
	d.roller(ctx, t, u.Veritabani)
	d.gocDogrula(ctx, t, u.Veritabani, p.Gocler, kayit)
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
	k, err := d.Goc.Veritabani.GocKaydi(ctx, u.Veritabani)
	if err != nil {
		return nil, err
	}
	return &k, nil
}

// YarimIndeks düşen göçün, onu kaydına yazmayan araçta bırakabileceği tek izdir: tamamlanmamış ve o an kurulmayan bir indeks.
// Yayından önce böyle bir indeks olmadığına GocOncesi baktı.
func (d *Denetci) YarimIndeks(ctx context.Context, u politika.Urun) (bool, error) {
	if !u.Veritabani.Kayit.SatirBasina() || d.Goc == nil {
		return false, nil
	}
	x, err := d.Goc.Veritabani.Indeksler(ctx, u.Veritabani.Ad)
	return err == nil && x.Kurulan == 0 && len(x.Gecersiz) > 0, err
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

// kilideBakan veritabanına her sorgudan önce ortak kilidin hâlâ boş olduğuna bakarak giden bir denetçi verir.
func (d *Denetci) kilideBakan() (*Denetci, *kilitBakan) {
	k := &kilitBakan{}
	if d.Goc == nil {
		return d, k
	}
	k.v, k.bos = d.Goc.Veritabani, d.Goc.KilitBos
	c, g := *d, *d.Goc
	g.Veritabani, c.Goc = k, &g
	return &c, k
}

var errKilitDolu = errors.New("Postgres: ortak kilit boş değil")

// kilitBakan kilit dolunca sorguyu göndermez; doldu öyle kalır.
type kilitBakan struct {
	v     Veritabani
	bos   func() bool
	doldu bool
}

func bosken[T any](k *kilitBakan, sor func() (T, error)) (T, error) {
	if k.doldu = k.doldu || k.bos == nil || !k.bos(); k.doldu {
		var yok T
		return yok, errKilitDolu
	}
	return sor()
}

func (k *kilitBakan) GocKaydi(ctx context.Context, v politika.Veritabani) (veritabani.GocKaydi, error) {
	return bosken(k, func() (veritabani.GocKaydi, error) { return k.v.GocKaydi(ctx, v) })
}

func (k *kilitBakan) Dogrula(ctx context.Context, ad, sorgu string) (bool, error) {
	return bosken(k, func() (bool, error) { return k.v.Dogrula(ctx, ad, sorgu) })
}

func (k *kilitBakan) Mesgul(ctx context.Context, ad string, tablolar []string) (veritabani.Mesguliyet, error) {
	return bosken(k, func() (veritabani.Mesguliyet, error) { return k.v.Mesgul(ctx, ad, tablolar) })
}

func (k *kilitBakan) TabloBoylari(ctx context.Context, ad string, tablolar []string) (veritabani.Boylar, error) {
	return bosken(k, func() (veritabani.Boylar, error) { return k.v.TabloBoylari(ctx, ad, tablolar) })
}

func (k *kilitBakan) Indeksler(ctx context.Context, ad string) (veritabani.Indeksler, error) {
	return bosken(k, func() (veritabani.Indeksler, error) { return k.v.Indeksler(ctx, ad) })
}

func (k *kilitBakan) RolDenetimi(ctx context.Context, v politika.Veritabani) error {
	_, err := bosken(k, func() (struct{}, error) { return struct{}{}, k.v.RolDenetimi(ctx, v) })
	return err
}

// gocKaydi kaydı okur ve temiz olduğunu denetler. "dirty" işareti koşan göçte de vardır; araç kilidi boşken art arda iki
// okumada aynı sürümde duruyorsa göç yarıda kalmıştır. Göç başına satır tutan araçta bu işaret yoktur: düşen göç orada
// kaydı olmayan göçtür, onu çağıran plandan anlar.
func (d *Denetci) gocKaydi(ctx context.Context, t *toplayici, vt politika.Veritabani) (veritabani.GocKaydi, bool) {
	var once veritabani.GocKaydi
	for n := 0; ; n++ {
		k, err := d.Goc.Veritabani.GocKaydi(ctx, vt)
		switch {
		case err != nil:
			t.okunamadi("göç kaydı okunamadı (%s)", hataSinifi(err))
		case k.KilitTutan > 0:
			t.gecici("göç sürüyor (kayıt %s)", k.Surum)
		case !k.Kirli:
			return k, true
		case n > 0 && k.AyniKayit(once):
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

// gocDogrula kaynaktaki göçlerden kayda göre uygulanmış olanların nesnelerinin yerinde, ötekilerin ve yasak göçlerin
// nesnelerinin yok olduğunu doğrular. Yalnız son sürümü tutan aracın atladığı bir göç burada görünür.
func (d *Denetci) gocDogrula(ctx context.Context, t *toplayici, vt politika.Veritabani, g *plan.Gocler, kayit veritabani.GocKaydi) {
	denetle := func(goc, sorgu string, beklenen bool, kotu string) bool {
		var_, err := d.Goc.Veritabani.Dogrula(ctx, vt.Ad, sorgu)
		if errors.Is(err, veritabani.ErrSorgu) {
			t.kotu("göç %s: doğrulama sorgusu bozuk (%s); beklemekle düzelmez", goc, hataSinifi(err))
		} else if err != nil {
			t.okunamadi("göç %s doğrulanamadı (%s)", goc, hataSinifi(err))
		} else if var_ != beklenen {
			t.kotu(kotu, goc)
		}
		return err == nil && var_ == beklenen
	}
	uygulanan, bekleyen := 0, 0
	for _, x := range g.Liste() {
		if x.KaynaktaYok {
			continue
		}
		if kayit.Uygulandi(x.Surum) {
			if denetle(x.Surum, x.Dogrulama, true, "göç %s kayıtta uygulanmış ama nesneleri yerinde değil") {
				uygulanan++
			}
		} else if denetle(x.Surum, x.Dogrulama, false, "göç %s kayıtta yok ama nesneleri veritabanında") {
			bekleyen++
		}
	}
	yasak := 0
	for _, x := range g.Yasak {
		if kayit.Yazili(x.Surum) {
			t.kotu("yasak göç %s kayıtta", x.Surum)
		} else if denetle(x.Surum, x.Dogrulama, false, "yasak göç %s veritabanında") {
			yasak++
		}
	}
	if len(g.Liste())+len(g.Yasak) > 0 {
		t.bilgi("doğrulama sorguları: %d göç yerinde, %d göç bekliyor, %d yasak göç yok", uygulanan, bekleyen, yasak)
	}
}

// roller göçü ayrı işte uygulanan ürünün veritabanı rollerini denetler. Öbür ürünlerde veritabanına gitmez, satır yazmaz.
func (d *Denetci) roller(ctx context.Context, t *toplayici, vt politika.Veritabani) {
	if vt.Duzen != politika.GocAyriIs {
		return
	}
	err := d.Goc.Veritabani.RolDenetimi(ctx, vt)
	var s *veritabani.RolSapmasi
	switch {
	case errors.As(err, &s):
		t.kotu("veritabanı rolleri ayrılmış düzende değil: %s", s.Kisa())
	case err != nil:
		t.okunamadi("veritabanı rolleri denetlenemedi (%s)", hataSinifi(err))
	default:
		t.iyi("veritabanı rolleri ayrılmış düzende")
	}
}

// gocKipi yeni imajın göç kipini doğrular (açılırken uygular ya da hiç dokunmaz): hem koşan serviste hem Dokploy'un
// dağıtacağı kayıtta.
func (d *Denetci) gocKipi(ctx context.Context, t *toplayici, u politika.Urun, kip string) {
	yokken := u.Veritabani.KipYokken == kip
	servis, err := d.Goc.Docker.OrtamdaMi(ctx, u.Uygulama, gocKipi, kip, yokken)
	var a dokploy.Uygulama
	kayitta := false
	if err == nil {
		if a, err = d.Dokploy.UygulamaBul(ctx, u.Uygulama); err == nil {
			kayitta, err = d.Goc.Dokploy.OrtamdaMi(ctx, a.ID, gocKipi, kip, yokken)
		}
	}
	switch {
	case err != nil:
		t.okunamadi("göç kipi okunamadı (%s)", hataSinifi(err))
	case !servis || !kayitta:
		t.kotu("%s hem serviste hem Dokploy kaydında %s olmalı", gocKipi, kip)
	default:
		t.iyi("göç kipi serviste ve Dokploy kaydında %s", kip)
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
	bos := int64(math.MaxInt64)
	for _, yol := range []string{kok, d.Goc.DokumDizini} {
		if err == nil {
			var b int64
			b, err = d.Goc.BosAlan(yol)
			bos = min(bos, b)
		}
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

// gocTablolari göçlerin dokunacağı tablolardır; nil, veritabanının bütün tablolarıdır. Başlığı olmayan tek bir göç ya da
// başlıkta olup veritabanında olmayan tek bir tablo varsa hangi tabloya dokunulacağı bilinmez: hepsine bakılır.
func (d *Denetci) gocTablolari(ctx context.Context, t *toplayici, vt politika.Veritabani, gocler []plan.Goc) ([]string, error) {
	var tablolar []string
	for _, x := range gocler {
		if len(x.Kilit) == 0 {
			return nil, nil
		}
		tablolar = append(tablolar, x.Kilit...)
	}
	slices.Sort(tablolar)
	tablolar = slices.Compact(tablolar)
	b, err := d.Goc.Veritabani.TabloBoylari(ctx, vt.Ad, tablolar)
	if err != nil {
		return nil, err
	}
	if b.Eksik > 0 {
		t.bilgi("kilit başlığındaki %d tablo veritabanında yok; bütün tablolara bakılıyor", b.Eksik)
		return nil, nil
	}
	return tablolar, nil
}

// gocSuresi göçlerin kendilerine tanınan sürede biteceğini tahmin eder. Göçü açılışta uygulayan üründe bu, yeni görevin
// sağlık denetiminin payıdır: bitmezse Swarm görevi göçün ortasında öldürür. Göçü ayrı işte uygulanan üründe işin en uzun
// süresidir: bitmezse ajan kabı siler. Kilit kurallarından muaf bir göç büyük bir tabloya dokunuyorsa da durulur.
func (d *Denetci) gocSuresi(ctx context.Context, t *toplayici, u politika.Urun, kalan []plan.Goc, tablolar []string) {
	for _, x := range kalan {
		if !x.Agir {
			continue
		}
		agir, err := d.gocTablolari(ctx, t, u.Veritabani, []plan.Goc{x})
		var b veritabani.Boylar
		if err == nil {
			b, err = d.Goc.Veritabani.TabloBoylari(ctx, u.Veritabani.Ad, agir)
		}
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
	tahmin := time.Duration(int64(len(kalan))+b.Toplam/gocHizi) * time.Second
	if u.Veritabani.Duzen == politika.GocAyriIs {
		if 2*tahmin > veritabani.EnUzunGoc {
			t.kotu("%d göç yaklaşık %s sürer, göç işine %s tanınıyor; elle yayınlanır", len(kalan), tahmin, veritabani.EnUzunGoc)
		} else {
			t.iyi("%d göç yaklaşık %s sürer, göç işine %s tanınıyor", len(kalan), tahmin, veritabani.EnUzunGoc)
		}
		return
	}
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
	case k.Uygulanan != nil:
		return fmt.Sprintf("son göç %s, %d göç kayıtlı", cmp.Or(k.Surum, "yok"), len(k.Uygulanan))
	case k.Kirli:
		return k.Surum + ", dirty"
	}
	return k.Surum + ", temiz"
}
