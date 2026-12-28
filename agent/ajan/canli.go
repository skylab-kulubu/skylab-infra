package ajan

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/adim"
	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/kilit"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/uygula"
)

// Canli, canlı kipin yazan parçalarıdır. Ajan'da nil ise ajan gölge kiptedir ve hiçbir şey yazmaz. Dört anahtar vardır ve
// hepsi varsayılan kapalıdır: genel anahtar (Canli'nin kurulması, -kip canli), ürün anahtarı (Urunler), ayar anahtarı ve
// görev anahtarı.
type Canli struct {
	// Urunler production'a yazılmasına izin verilen ürünlerdir. Planında başka bir ürün olan yayın bütünüyle gölgede
	// izlenir.
	Urunler []string
	// Ayar: ajan ayar planını GitHub'a yazar ve onaylanan planı uygular.
	Ayar bool
	// Gorev: ajan onaylı tek seferlik görevleri koşar.
	Gorev   *Gorev
	GitHub  Bildirim
	Dokploy uygula.Dokploy
	// Sureler ürünün yazım süreleridir (uygula.UrunSureleri).
	Sureler func(politika.Urun) uygula.Sureler
	Uyari   rapor.Uyari
	// Dokum göç taşıyan yayının dökümünü alır. Yalnız canlı kipte vardır: gölge kipte döküm alınmaz.
	Dokum Dokumcu
	// GocIsi göçü ayrı işte uygulanan ürünlerin göç kabını koşar.
	GocIsi GocKosucu
	// SahipDosyasi ve Bekleme ortak yayın kilidinin sahip satırı ve bekleme sınırlarıdır.
	SahipDosyasi string
	Bekleme      kilit.Bekleme
	// Uyu testte değişir.
	Uyu func(ctx context.Context, d time.Duration) error
}

// Bildirim ajanın GitHub'a yazdıklarıdır: dağıtım durumu ve check run.
type Bildirim interface {
	DagitimDurumlari(ctx context.Context, id int64) ([]github.DagitimDurumu, error)
	HazirlikTamamYaz(ctx context.Context, id int64) error
	DurumYaz(ctx context.Context, id int64, durum string, s rapor.Satir) error
	PlanOzetiYaz(ctx context.Context, id int64, ozet string) error
	KontrolYaz(ctx context.Context, sha, ad string, basarili bool, baslik rapor.Satir, satirlar []rapor.Satir) error
}

const (
	// Sonucun GitHub'a, check run'a ve postaya ulaştırılması için en uzun denemeler.
	durumDenemesi   = 24 * time.Hour
	bildirimDenemes = time.Hour
	// baslamaDenemesi: Dokploy istenen dağıtımı bu kadar kez başlatmazsa ajan durur.
	baslamaDenemesi = 3
	// sagliksizSuresi: hazırlıktan geçmiş site ilk yazımdan hemen önce bu kadar süre sağlıksız yanıt verirse ajan durur.
	// İmaj o sırada terfi etmiştir; tek bir yanlış yanıt yüzünden sunucuya yazılmadan bırakılmasın.
	sagliksizSuresi = 5 * time.Minute
)

// Günlükteki adım adları.
const (
	adimHazirlik  = "hazirlik"
	adimHazir     = "hazir-bildir"
	adimTerfi     = "terfi"
	adimUygula    = "uygula-"
	adimUrunSonuc = "sonuc-"
	adimKosan     = "kosan-" // hazırlıkta koşan özet: geri dönülecek yer
	adimIptal     = "iptal-" // Dokploy'un başlatmadığı dağıtım
	adimDokum     = "dokum-"
	adimGeriAlma  = "geri-alma-"
	adimSonuc     = "sonuc"
)

const (
	urunYayinda    = "yayında ve doğrulandı"
	urunGeriAlindi = "geri alındı"
)

// durma: iş kesin olarak durdu; nedeni rapora girer.
type durma struct{ neden string }

func (d *durma) Error() string { return d.neden }

// acik plandaki her ürünün ürün anahtarının açık olduğunu söyler.
func (c *Canli) acik(p *plan.Plan) bool {
	return c != nil && p != nil && len(p.Urunler) > 0 &&
		!slices.ContainsFunc(p.Urunler, func(u plan.Urun) bool { return !slices.Contains(c.Urunler, u.Ad) })
}

// surCanli canlı kipte alınmış bir toplu yayını kaldığı yerden sürer.
func (a *Ajan) surCanli(ctx context.Context, k *gunluk.Kayit, b gunluk.Bilgi) {
	ham, err := k.Plan()
	var p *plan.Plan
	if err == nil {
		p, err = plan.Ayristir(ham)
	}
	if a.Canli == nil || err == nil && !a.Canli.acik(p) {
		// Anahtar yayın sürerken kapatıldı: ajan bu kayda dokunmaz. Kayıt "sürüyor" kalır; kurtarma sihirbazı onu görür,
		// anahtar yeniden açılırsa ajan aynı yerden sürer.
		a.dokunma(k.ID)
		return
	}
	_, bitti, serr := k.SonAdim(adimSonuc)
	if serr != nil {
		a.tam("[%d] günlük okunamadı: %v", k.ID, serr)
		return
	}
	if !bitti {
		var bekle *adim.Bekle
		var elle *adim.ElleKurtarildi
		sonuc, neden := gunluk.SonucKaldi, ""
		if err != nil {
			a.tam("[%d] plan: %v", k.ID, err)
			neden = yarimMi(k, "günlükteki plan okunamadı")
		} else {
			err = (&adim.Yurutucu{Kayit: k}).Yurut(ctx, a.canliAdimlari(k, b, p))
			switch {
			case ctx.Err() != nil:
				a.tam("[%d] ajan duruyor; iş kaldığı yerden sürecek", k.ID)
				return
			case errors.As(err, &bekle):
				if bekle.Yeni {
					a.yaz(k.ID, rapor.Yeni("sonuc", "", rapor.Bekle, bekle.Neden))
				}
				return
			case errors.As(err, &elle):
				neden = elleMetni(elle.Sonuc)
				if elle.Sonuc == gunluk.KurtarmaTamamlandi {
					sonuc = gunluk.SonucGecti
				}
			case err != nil:
				a.tam("[%d] durdu: %v", k.ID, err)
				neden = a.durmaNedeni(k, p, err)
			default:
				sonuc, neden = urunlerinSonucu(k, p)
			}
		}
		if err := k.AdimYaz(adimSonuc, sonuc, neden); err != nil {
			a.tam("[%d] sonuç günlüğe yazılamadı: %v", k.ID, err)
			return
		}
	}
	a.kapat(ctx, k, b)
}

// dokunma anahtarı kapatılmış canlı kaydı bir kez raporlar.
func (a *Ajan) dokunma(id int64) {
	if a.susturulan[id] {
		return
	}
	if a.susturulan == nil {
		a.susturulan = map[int64]bool{}
	}
	a.susturulan[id] = true
	a.yaz(id, rapor.Yeni("sur", "", rapor.Bekle, "canlı kayıt; canlı kip kapalı olduğu için dokunulmadı"))
}

func elleMetni(sonuc string) string { return "elle kurtarıldı (" + sonuc + ")" }

// durmaNedeni duran işin nedenine production'ın ne durumda kaldığını ekler.
func (a *Ajan) durmaNedeni(k *gunluk.Kayit, p *plan.Plan, err error) string {
	neden := "beklenmeyen hata; ayrıntı sunucu günlüğünde"
	var d *durma
	switch {
	case errors.As(err, &d):
		neden = d.neden
	case errors.Is(err, adim.ErrKanitTutmuyor):
		neden = "geçmiş bir yazımın sonucu artık yerinde değil"
	}
	if ek := yarimMi(k, neden); ek != neden {
		return ek
	}
	var yazilmayan []string
	for _, u := range p.Urunler {
		if urunSonucu(k, u.Ad) == "" {
			yazilmayan = append(yazilmayan, u.Ad)
		}
	}
	terfi, terr := a.gecti(k, adimTerfi)
	switch {
	case len(yazilmayan) == 0:
		return neden
	case terfi || terr != nil:
		return neden + "; terfi edilen imaj sunucuya yazılmadı (" + strings.Join(yazilmayan, ", ") + "), kurtarma gerekir"
	}
	return neden + "; production'a yazılmadı"
}

// yarimMi yarım yayın işareti yerindeyse nedene bunu ekler.
func yarimMi(k *gunluk.Kayit, neden string) string {
	if _, yarim, err := k.YarimOku(); yarim || err != nil {
		return neden + "; yayın yarım kaldı, kurtarma gerekir"
	}
	return neden
}

func urunSonucu(k *gunluk.Kayit, urun string) string {
	s, var_, err := k.SonAdim(adimUrunSonuc + urun)
	if err != nil || !var_ {
		return ""
	}
	return s.Kanit
}

func urunlerinSonucu(k *gunluk.Kayit, p *plan.Plan) (sonuc, neden string) {
	var geri []string
	for _, u := range p.Urunler {
		if urunSonucu(k, u.Ad) != urunYayinda {
			geri = append(geri, u.Ad)
		}
	}
	if len(geri) == 0 {
		return gunluk.SonucGecti, fmt.Sprintf("%d ürün %s", len(p.Urunler), urunYayinda)
	}
	if s, var_, err := k.SonAdim(adimUygula + geri[0]); len(p.Urunler) == 1 && err == nil && var_ {
		return gunluk.SonucKaldi, s.Kanit
	}
	return gunluk.SonucKaldi, urunGeriAlindi + ": " + strings.Join(geri, ", ")
}

// sonAn hazırlığın ve planın geçerliliğinin bittiği andır; ondan sonra yeni bir yazım başlamaz.
func (a *Ajan) sonAn(k *gunluk.Kayit, p *plan.Plan) time.Time {
	son := p.SonGecerlilik
	if h, var_, err := k.SonAdim(adimHazirlik); err == nil && var_ && h.Zaman.Add(politika.HazirlikOmru).Before(son) {
		son = h.Zaman.Add(politika.HazirlikOmru)
	}
	return son
}

// canliAdimlari: hazırlık (kilit altında) → "hazırlık tamam" → toplu yayının "terfi tamam"ı (kilit tutulmadan) → ürün
// ürün uygulama (her biri kilit altında; doğrulama ve gerekirse geri dönüş dahil) → sonra denetimleri.
func (a *Ajan) canliAdimlari(k *gunluk.Kayit, b gunluk.Bilgi, p *plan.Plan) []adim.Adim {
	adimlar := []adim.Adim{
		{Ad: adimHazirlik, Kos: func(ctx context.Context) (kanit string, err error) {
			err = a.evre(ctx, k, b, adimHazirlik, func(ctx context.Context) error { return a.canliHazirlik(ctx, k, b, p) })
			return "hazırlık geçti", err
		}},
		{Ad: adimHazir, Yazar: true,
			Kos: func(ctx context.Context) (string, error) { return github.HazirlikTamam, a.hazirBildir(ctx, k, p) },
			// Yazılmış bir dağıtım durumu GitHub'da geri alınamaz; yeniden okumak gerekmez.
			Kanit: func(context.Context) (bool, error) { return a.gecti(k, adimHazir) }},
		{Ad: adimTerfi, Kos: func(ctx context.Context) (string, error) { return github.TerfiTamam, a.terfiBekle(ctx, k, p) }},
	}
	for _, pu := range p.Urunler {
		u, _ := politika.UrunBul(pu.Ad) // plan ayrıştırılırken katalogdan geçti
		adimlar = append(adimlar, adim.Adim{Ad: adimUygula + u.Ad, Yazar: true,
			Kos: func(ctx context.Context) (string, error) { return a.urunuUygula(ctx, k, b, p, u, pu) },
			Kanit: func(ctx context.Context) (bool, error) {
				// Yarıda kalan uygulama, koşan özet hedefte olsa bile doğrulanmamıştır: adım yeniden koşar ve eksiği tamamlar.
				if g, err := a.gecti(k, adimUygula+u.Ad); err != nil || !g {
					return false, err
				}
				ozet, err := pu.HedefOzet, error(nil)
				if urunSonucu(k, u.Ad) == urunGeriAlindi {
					ozet, err = kosanOzet(k, pu)
				}
				baska := false
				if err == nil {
					baska, err = a.Denetci.BaskaOzette(ctx, u, ozet)
				}
				if err != nil {
					a.tam("[%d] koşan özet: %v", k.ID, err)
					return false, &adim.Bekle{Neden: "koşan özet okunamadı; yeniden denenecek"}
				}
				return !baska, nil
			}})
	}
	return append(adimlar, adim.Adim{Ad: "sonra", Kos: func(context.Context) (string, error) {
		var t []gunluk.SonraTanim
		for _, s := range p.Sonra {
			if urunSonucu(k, s.Urun) == urunYayinda {
				t = append(t, gunluk.SonraTanim{Urun: s.Urun, Denetim: s.Denetim, Saat: s.Saat})
			}
		}
		return fmt.Sprintf("%d sonra denetimi zamanlandı", len(t)), k.SonraEkle(a.simdi(), t)
	}})
}

// kosanOzet hazırlıkta koştuğu görülen özettir: yayın tutmazsa ürün buna döner. Plandaki yayın öncesi özetten yalnız
// önceki bir yayın terfi edip sunucuda kalmadıysa ayrılır.
func kosanOzet(k *gunluk.Kayit, pu plan.Urun) (string, error) {
	h, var_, err := k.SonAdim(adimKosan + pu.Ad)
	if err == nil && (!var_ || h.Kanit == "") {
		err = errors.New("hazırlıkta koşan özet günlükte yok")
	}
	return h.Kanit, err
}

func (a *Ajan) gecti(k *gunluk.Kayit, ad string) (bool, error) {
	s, var_, err := k.SonAdim(ad)
	return var_ && s.Sonuc == gunluk.SonucGecti, err
}

// evre işi ortak yayın kilidi altında koşar. Kilit her alındığında çakışma kapıları ve kurtarma işareti yeniden okunur:
// ajan beklerken kurtarma sihirbazı işi bitirmiş olabilir. Bekleme dağıtım durumuna da yazılır (kuyrukBildir).
func (a *Ajan) evre(ctx context.Context, k *gunluk.Kayit, b gunluk.Bilgi, ad string, is func(context.Context) error) error {
	bk := a.Canli.Bekleme
	bk.Bildir = func(neden string) {
		s := rapor.Yeni("kilit", "", rapor.Bekle, neden)
		a.yaz(k.ID, s)
		if strings.Contains(neden, "bekleniyor") {
			a.kuyrukBildir(ctx, k.ID, s)
		}
	}
	kostu, isHatasi := false, error(nil)
	err := kilit.Evre(ctx, a.OrtakKilit, a.Canli.SahipDosyasi, a.Kapilar, bk, kilit.AjanAdi(b.Ortam, b.ID, ad), func(ctx context.Context) error {
		kostu = true
		switch sonuc, var_, err := k.KurtarmaIsareti(); {
		case err != nil:
			a.tam("[%d] kurtarma işareti: %v", k.ID, err)
			isHatasi = &durma{"kurtarma işareti okunamadı"}
		case var_:
			isHatasi = &adim.ElleKurtarildi{Sonuc: sonuc}
		default:
			isHatasi = is(ctx)
		}
		return nil
	})
	switch {
	case kostu:
		if err != nil {
			a.tam("[%d] ortak kilit bırakılırken: %v", k.ID, err)
		}
		return isHatasi
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, kilit.ErrBosalmadi):
		return &durma{"ortak kilit boşalmadı"}
	}
	a.tam("[%d] ortak kilit: %v", k.ID, err)
	return &durma{"ortak kilit alınamadı"}
}

// kuyrukBildir beklemeyi dağıtım durumuna yazar: hazırlıkta en çok bir kez, terfiden sonra en çok bir kez. Toplu yayın
// iki evrede de tek bir "queued" kabul eder. Yazılamazsa iş sürer (yalnız bilgi).
func (a *Ajan) kuyrukBildir(ctx context.Context, id int64, s rapor.Satir) {
	l, err := a.Canli.GitHub.DagitimDurumlari(ctx, id)
	if t := github.TeslimOku(l); err == nil && !t.Bekliyor && t.Hazir == t.Terfi && !t.Durdu && !t.Kapandi {
		err = a.Canli.GitHub.DurumYaz(ctx, id, "queued", s)
	}
	if err != nil {
		a.tam("[%d] bekleme bildirilemedi: %v", id, err)
	}
}

func (a *Ajan) canliHazirlik(ctx context.Context, k *gunluk.Kayit, b gunluk.Bilgi, p *plan.Plan) error {
	if !a.simdi().Before(p.SonGecerlilik) {
		return &durma{"planın süresi doldu"}
	}
	// O an okunamayan bir kaynak ya da ajanın hâlâ sürdüğü bir yayın hazırlığı bir saat bekletebilir, sonra düşürür.
	okunamadi := func(neden string) error {
		if a.simdi().Before(b.Alindi.Add(time.Hour)) {
			return &adim.Bekle{Neden: neden + "; yeniden denenecek"}
		}
		return &durma{neden}
	}
	yarim, err := a.Gunluk.YarimKalanlar()
	suren, err2 := a.Gunluk.Suren()
	if err := errors.Join(err, err2); err != nil {
		a.tam("[%d] yarım kayıtlar: %v", k.ID, err)
		return &durma{"günlük okunamadı"}
	}
	for _, id := range yarim {
		a.tam("[%d] %d yarım kalmış", k.ID, id)
		if !slices.Contains(suren, id) {
			return &durma{"önceki bir yayın yarım kalmış; önce o kurtarılmalı"}
		}
	}
	if len(yarim) > 0 {
		return okunamadi("önceki yayın sürüyor")
	}
	if err := a.Dokploy.Ulasilabilir(ctx); err != nil {
		a.tam("[%d] Dokploy: %v", k.ID, err)
		return okunamadi("Dokploy API'sine ulaşılamadı")
	}
	for _, pu := range p.Urunler {
		u, _ := politika.UrunBul(pu.Ad)
		s := a.Denetci.Hazirlik(ctx, u, pu, false)
		if s.Gecici {
			return okunamadi("hazırlık denetimi tamamlanamadı: " + s.Bekleten())
		}
		a.yaz(k.ID, s.Satirlar...)
		if !s.Gecti {
			return &durma{"hazırlık denetimi tutmadı: " + u.Ad}
		}
		if err := k.AdimYaz(adimKosan+u.Ad, gunluk.SonucGecti, s.Kosan); err != nil {
			a.tam("[%d] koşan özet günlüğe yazılamadı: %v", k.ID, err)
			return &durma{"günlük yazılamadı"}
		}
	}
	// Döküm en sonda: başlamayacak bir yayın için alınmaz.
	for _, pu := range p.Urunler {
		if u, _ := politika.UrunBul(pu.Ad); pu.Gocler.Var() {
			if err := a.dokumHazirla(ctx, k, u); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *Ajan) hazirBildir(ctx context.Context, k *gunluk.Kayit, p *plan.Plan) error {
	if !a.simdi().Before(a.sonAn(k, p)) {
		return &durma{"hazırlık GitHub'a süresinde bildirilemedi"}
	}
	l, err := a.Canli.GitHub.DagitimDurumlari(ctx, k.ID)
	if err == nil {
		switch t := github.TeslimOku(l); {
		case t.Durdu || t.Kapandi:
			return &durma{"toplu yayın durdu"}
		case t.Hazir: // önceki denemenin yanıtı gelmemiş ama durum yazılmış
			return nil
		}
		err = a.Canli.GitHub.HazirlikTamamYaz(ctx, k.ID)
	}
	if err != nil {
		a.tam("[%d] hazırlık bildirimi: %v", k.ID, err)
		return &adim.Bekle{Neden: "hazırlık GitHub'a bildirilemedi; yeniden denenecek"}
	}
	return nil
}

// terfiBekle toplu yayının imajı terfi ettirdiğini bildirmesini bekler. Ortak kilit bu sırada tutulmaz.
func (a *Ajan) terfiBekle(ctx context.Context, k *gunluk.Kayit, p *plan.Plan) error {
	l, err := a.Canli.GitHub.DagitimDurumlari(ctx, k.ID)
	if err != nil {
		a.tam("[%d] dağıtım durumları: %v", k.ID, err)
	} else if t := github.TeslimOku(l); t.Terfi {
		return nil
	} else if t.Durdu || t.Kapandi {
		return &durma{"toplu yayın durdu"}
	}
	if !a.simdi().Before(a.sonAn(k, p)) {
		return &durma{"terfi süresinde gelmedi"}
	}
	return &adim.Bekle{Neden: "terfi bekleniyor"}
}

// kayitIsareti yarım yayın işaretini silmeden önce ürünün sonucunu günlüğe yazar. Ajan ikisinin arasında ölürse sonuç
// günlüktedir: geri alınmış bir yayın yeniden denenmez.
type kayitIsareti struct {
	*gunluk.Kayit
	urun string
}

func (i kayitIsareti) YarimSil() error {
	y, var_, err := i.YarimOku()
	if err != nil {
		return err
	}
	if var_ {
		ad, sonuc, kanit := adimUrunSonuc, gunluk.SonucGecti, urunYayinda
		switch y.Yon {
		case gunluk.YonGeri:
			sonuc, kanit = gunluk.SonucKaldi, urunGeriAlindi
		case gunluk.YonIptal: // ürünün sonucu değil; yalnız denemeler sayılır
			ad, sonuc, kanit = adimIptal, gunluk.SonucAtlandi, "Dokploy dağıtımı başlatmadı; koşan görevler değişmedi"
			if y.Goc == gunluk.GocBasladi {
				kanit = "göç işi tamamlanmadı; dağıtım istenmedi, koşan görevler değişmedi"
			}
		}
		if err := i.AdimYaz(ad+i.urun, sonuc, kanit); err != nil {
			return err
		}
	}
	return i.Kayit.YarimSil()
}

// urunuUygula ürünü ortak kilit altında uygular. Kilit doğrulama ya da geri dönüş bitene dek tutulur. Geri alınan ürün
// adımı durdurmaz: ürünler bağımsızdır, sonuç en sonda birlikte verilir.
func (a *Ajan) urunuUygula(ctx context.Context, k *gunluk.Kayit, b gunluk.Bilgi, p *plan.Plan, u politika.Urun, pu plan.Urun) (string, error) {
	isaret := kayitIsareti{k, u.Ad}
	if s := urunSonucu(k, u.Ad); s != "" {
		return s, isaret.Kayit.YarimSil()
	}
	var err error
	if pu.OncekiOzet, err = kosanOzet(k, pu); err != nil {
		a.tam("[%d] %s: %v", k.ID, u.Ad, err)
		return "", &durma{"günlük okunamadı"}
	}
	var s uygula.Sonuc
	onceden := ""
	err = a.evre(ctx, k, b, u.Ad, func(ctx context.Context) error {
		// Kilit beklenirken sonuç yazılmış olabilir.
		if onceden = urunSonucu(k, u.Ad); onceden != "" {
			return isaret.Kayit.YarimSil()
		}
		// Döküm ve süre yalnız ilk yazım için sorulur; başlamış bir yazım süresi dolsa da sonuna götürülür.
		if _, basladi, err := k.YarimOku(); err == nil && !basladi {
			if pu.Gocler.Var() {
				if err := a.dokumHazirla(ctx, k, u); err != nil {
					return err
				}
			}
			if !a.simdi().Before(a.sonAn(k, p)) {
				return &durma{"hazırlığın ya da planın süresi doldu"}
			}
		}
		var geriAlma []rapor.Satir
		y := &uygula.Uygulayici{Dokploy: a.Canli.Dokploy, Denetci: a.Denetci, Sureler: a.Canli.Sureler(u), Uyu: a.Canli.Uyu, Saat: a.simdi,
			Yaz: func(x ...rapor.Satir) {
				a.yaz(k.ID, x...)
				for _, s := range x {
					if s.Adim == "geri-alma" {
						geriAlma = append(geriAlma, s)
					}
				}
			},
			Ayrinti: func(f string, x ...any) { a.tam("[%d] %s: %s", k.ID, u.Ad, fmt.Sprintf(f, x...)) }}
		if a.Canli.GocIsi != nil {
			y.GocIsi = gocIsi{a, a.Canli.GocIsi}
		}
		var err error
		if s, err = y.Kos(ctx, isaret, u, pu, p.Kosu); err == nil && s.Tur == uygula.Yarim {
			a.geriAlmaYaz(ctx, k, u, pu, s, geriAlma)
		}
		return err
	})
	if err != nil || onceden != "" {
		return onceden, err
	}
	switch s.Tur {
	case uygula.Yayinda, uygula.GeriAlindi:
		if urunSonucu(k, u.Ad) == "" {
			// İşaretin silinmesiyle birlikte yazılırdı; yazılamadıysa disk bozuk demektir.
			return s.Neden, &durma{"ürünün sonucu günlüğe yazılamadı"}
		}
		return s.Neden, nil
	case uygula.Baslamadi:
		if n, err := denemeler(k, adimIptal+u.Ad); err != nil || n >= baslamaDenemesi {
			if u.Veritabani.Duzen == politika.GocAyriIs {
				return "", &durma{fmt.Sprintf("yayın %d denemede başlamadı: %s", n, s.Neden)}
			}
			return "", &durma{fmt.Sprintf("Dokploy istenen dağıtımı %d denemede başlatmadı", n)}
		}
		return "", &adim.Bekle{Neden: s.Neden + "; yeniden denenecek"}
	case uygula.Bekle:
		if a.sagliksizKaldi(k.ID, u.Ad, s.Sagliksiz) {
			return "", &durma{fmt.Sprintf("site yayından önce sağlıklı değil (%d dakikadır)", int(sagliksizSuresi.Minutes()))}
		}
		return "", &adim.Bekle{Neden: s.Neden + "; yeniden denenecek"}
	}
	return s.Neden, &durma{s.Neden}
}

// sagliksizKaldi sitenin sagliksizSuresi boyunca aralıksız sağlıksız yanıt verdiğini söyler. Başlangıç bellektedir: ajan
// yeniden başlarsa süre de yeniden başlar.
func (a *Ajan) sagliksizKaldi(id int64, urun string, satirlar []rapor.Satir) bool {
	ad := fmt.Sprintf("%d/%s", id, urun)
	bas, var_ := a.sagliksiz[ad]
	if len(satirlar) == 0 {
		delete(a.sagliksiz, ad)
		return false
	}
	if !var_ {
		if a.sagliksiz == nil {
			a.sagliksiz = map[string]time.Time{}
		}
		bas = a.simdi()
		a.sagliksiz[ad] = bas
	}
	kaldi := a.simdi().Sub(bas) >= sagliksizSuresi
	if !var_ || kaldi {
		a.yaz(id, satirlar...)
	}
	return kaldi
}

func denemeler(k *gunluk.Kayit, ad string) (n int, err error) {
	l, err := k.Adimlar()
	for _, s := range l {
		if s.Adim == ad {
			n++
		}
	}
	return n, err
}

// kapat sonucu bildirir ve kaydı kapatır: dağıtım durumu (bir kez), check run, durduysa platform sorumlusuna posta. Her
// bildirim günlüğe geçer; ulaştırılamayan sonraki yoklamada yeniden denenir ve kayıt o zamana dek "sürüyor" kalır.
func (a *Ajan) kapat(ctx context.Context, k *gunluk.Kayit, b gunluk.Bilgi) {
	s, _, err := k.SonAdim(adimSonuc)
	if err != nil {
		a.tam("[%d] günlük okunamadı: %v", k.ID, err)
		return
	}
	durum, basarili, neden := gunluk.DurumKaldi, s.Sonuc == gunluk.SonucGecti, s.Kanit
	if basarili {
		durum = gunluk.DurumBitti
	}
	elle, elleMi, err := k.KurtarmaIsareti()
	if err != nil {
		a.tam("[%d] kurtarma işareti: %v", k.ID, err)
	}
	if elleMi {
		// Kurtarma sihirbazı işi bitirdi: tek bir durum yazılır, başka bildirim yok.
		durum, basarili, neden = gunluk.DurumElleKurtarildi, elle == gunluk.KurtarmaTamamlandi, elleMetni(elle)
	}
	metin := turMetni(b.Tur)
	satir := rapor.Yeni(metin.adim, "", rapor.Kaldi, neden)
	ghDurum := "failure"
	if basarili {
		satir.Sonuc, ghDurum = rapor.Gecti, "success"
	}
	tamam := a.birKez(ctx, k, "bildirim-durum", s.Zaman.Add(durumDenemesi), func() error {
		l, err := a.Canli.GitHub.DagitimDurumlari(ctx, k.ID)
		if err != nil || github.TeslimOku(l).Kapandi {
			return err
		}
		if b.Tur == politika.Plan && basarili && !elleMi {
			return a.planOzetiYaz(ctx, k.ID, b)
		}
		return a.Canli.GitHub.DurumYaz(ctx, k.ID, ghDurum, satir)
	})
	if tamam && !elleMi {
		ozet := gunlukOzeti(k)
		if b.Tur == politika.Ayar {
			ozet = a.motorOzeti(k, b)
		}
		tamam = a.birKez(ctx, k, adimKontrol, s.Zaman.Add(bildirimDenemes), func() error {
			return a.Canli.GitHub.KontrolYaz(ctx, b.SHA, metin.kontrol, basarili, satir, ozet)
		})
		if !basarili && a.Canli.Uyari != nil {
			posta := a.birKez(ctx, k, "bildirim-posta", s.Zaman.Add(bildirimDenemes), func() error {
				c, iptal := context.WithTimeout(ctx, 2*time.Minute)
				defer iptal()
				return a.Canli.Uyari.Gonder(c, fmt.Sprintf("%s, kayıt %d", metin.posta, k.ID), append([]rapor.Satir{satir}, ozet...))
			})
			tamam = tamam && posta
		}
	}
	if !tamam || ctx.Err() != nil {
		return
	}
	if elleMi {
		if err := k.YarimSil(); err != nil {
			a.tam("[%d] yarım yayın işareti silinemedi: %v", k.ID, err)
		}
	}
	if err := k.DurumYaz(durum, neden); err != nil {
		a.tam("[%d] kayıt kapatılamadı: %v", k.ID, err)
		return
	}
	a.yaz(k.ID, satir)
}

// birKez bir bildirimi günlükte geçmediyse dener. son'a dek ulaşmayan bildirimden vazgeçilir. Dönen değer: artık
// yapılacak bir şey yok.
func (a *Ajan) birKez(ctx context.Context, k *gunluk.Kayit, ad string, son time.Time, is func() error) bool {
	if s, var_, err := k.SonAdim(ad); err != nil {
		a.tam("[%d] günlük okunamadı: %v", k.ID, err)
		return false
	} else if var_ && (s.Sonuc == gunluk.SonucGecti || s.Sonuc == gunluk.SonucKaldi) {
		return true
	}
	err := is()
	if ctx.Err() != nil {
		return false
	}
	sonuc, kanit := gunluk.SonucGecti, ""
	if err != nil {
		a.tam("[%d] %s: %v", k.ID, ad, err)
		if a.simdi().Before(son) {
			return false
		}
		sonuc, kanit = gunluk.SonucKaldi, "süresinde ulaştırılamadı"
		a.yaz(k.ID, rapor.Yeni(ad, "", rapor.Kaldi, kanit))
	}
	if err := k.AdimYaz(ad, sonuc, kanit); err != nil {
		a.tam("[%d] günlüğe yazılamadı: %v", k.ID, err)
		return false
	}
	return true
}

// gunlukOzeti günlükteki her adımın son halidir (check run ve posta için).
func gunlukOzeti(k *gunluk.Kayit) []rapor.Satir {
	l, _ := k.Adimlar()
	sira := []string{}
	son := map[string]gunluk.AdimKaydi{}
	for _, s := range l {
		if s.Adim == adimSonuc || slices.ContainsFunc([]string{adimUrunSonuc, adimKosan, adimYazim, "bildirim-"}, func(o string) bool { return strings.HasPrefix(s.Adim, o) }) {
			continue
		}
		if _, var_ := son[s.Adim]; !var_ {
			sira = append(sira, s.Adim)
		}
		son[s.Adim] = s
	}
	adlar := map[string]rapor.Sonuc{gunluk.SonucGecti: rapor.Gecti, gunluk.SonucKaldi: rapor.Kaldi, gunluk.SonucBekle: rapor.Bekle, gunluk.SonucAtlandi: rapor.Atlandi}
	var satirlar []rapor.Satir
	for _, ad := range sira {
		r, var_ := adlar[son[ad].Sonuc]
		if !var_ {
			r = rapor.Bilgi
		}
		kanit := son[ad].Kanit
		if urun, geri := strings.CutPrefix(ad, adimGeriAlma); geri {
			satirlar = append(satirlar, geriAlmaSatirlari(urun, kanit)...)
			continue
		}
		if cikti, var_ := strings.CutPrefix(ad, adimCikti); var_ {
			satirlar = append(satirlar, rapor.Yeni("cikti", cikti, rapor.Bilgi, kanit))
			continue
		}
		if strings.HasPrefix(ad, adimDokum) { // dökümün yeri yalnız sunucuda kalır
			kanit = ""
		}
		satirlar = append(satirlar, rapor.Yeni(ad, "", r, kanit))
	}
	return satirlar
}
