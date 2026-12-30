// Package ajan, yayın ajanının ana döngüsüdür: GitHub'daki dağıtım kayıtlarını yoklar, doğrular, günlüğe alır ve
// işi adım adım koşturur; ajan yeniden başlarsa yarım kalan işleri günlükten sürer; zamanı gelen sonra denetimlerini
// koşar.
//
// Varsayılan gölge kiptir: ajan sunucuya, Dokploy'a ya da GitHub'a hiçbir şey yazmaz. Sihirbaz yayını yaparken ajan aynı
// yayını izler; hazırlık ve doğrulama denetimlerini koşar ve sonucunu sunucuda basar, böylece sihirbazın çıktısıyla
// karşılaştırılabilir. Yazan adımlar ("uygula") günlüğe "gölge kip: yazılmadı" diye geçer. Canlı kip (canli.go) iki
// anahtarla açılır ve toplu yayını uygular; ayar değişikliğinin planı ve uygulanması ayrı bir anahtar ister (ayar.go).
// Görev kayıtları her durumda gölgededir.
package ajan

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/adim"
	"github.com/skylab-kulubu/skylab-infra/agent/fark"
	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/icerik"
	"github.com/skylab-kulubu/skylab-infra/agent/kayit"
	"github.com/skylab-kulubu/skylab-infra/agent/kilit"
	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/sunucu"
)

// GitHub ajanın GitHub'dan okuduklarıdır.
type GitHub interface {
	Dagitimlar(ctx context.Context, ortam string) ([]github.Dagitim, error)
}

// Icerik onaylı bir commit'in ayar dosyalarını sunucuda salt okur bir dizine açar (icerik paketi).
type Icerik interface {
	Hazirla(ctx context.Context, sha string) (string, error)
}

// Ulasim Dokploy API'sine ulaşılıp anahtarın kabul edildiğini söyler.
type Ulasim interface {
	Ulasilabilir(ctx context.Context) error
}

// Ajan ana döngüdür.
type Ajan struct {
	GitHub      GitHub
	Dogrulayici *kayit.Dogrulayici
	Gunluk      *gunluk.Gunluk
	Kapilar     kilit.Kapilar
	// OrtakKilit ve ProcLocks: gölge kipte ortak kilit alınmaz, yalnız durumu okunur.
	OrtakKilit string
	ProcLocks  string
	Dokploy    Ulasim
	Denetci    *sunucu.Denetci
	// Sahip ve GocKabi göçü ayrı işte uygulanan ürünler içindir: veritabanı sahibinin girişi ve adı verilen göç kabının
	// yaşayıp yaşamadığı.
	Sahip   SahipGirisi
	GocKabi func(ctx context.Context, ad string) (bool, error)
	// Canli nil ise ajan gölge kiptedir.
	Canli    *Canli
	Motorlar []motor.Motor
	// Icerik ayar motorlarına onaylı commit'in içeriğini verir.
	Icerik Icerik
	// GorevIcerik onaylı commit'in görev tanımlarını verir.
	GorevIcerik Icerik
	// Fark gece farkı toplayıcısıdır; nil ise kapalıdır.
	Fark *fark.Toplayici
	Tam  *rapor.TamGunluk
	// Cikti özet satırlarının yazıldığı yer (servis olarak systemd günlüğü).
	Cikti io.Writer
	Saat  func() time.Time
	// YenidenDenetle geçmiş salt okur adımları yeniden koşturur (açık istek).
	YenidenDenetle bool

	bizimDegil, susturulan map[int64]bool
	// sagliksiz: ilk yazımı bekletirken sitenin ilk sağlıksız yanıtının zamanı ("kayıt/ürün").
	sagliksiz map[string]time.Time
	// sahipIzleri ürün → sahip girişinin izi. urunler testte değişir; nil ise gömülü ürün listesi.
	sahipIzleri map[string]*sahipIzi
	urunler     func() []politika.Urun
}

func (a *Ajan) simdi() time.Time {
	if a.Saat != nil {
		return a.Saat()
	}
	return time.Now()
}

// yaz özet satırlarını çıktıya ve tam günlüğe yazar. Satırlar rapor.Yeni'den geçmiştir (izinli biçim).
func (a *Ajan) yaz(id int64, satirlar ...rapor.Satir) {
	for _, s := range satirlar {
		if a.Cikti != nil {
			fmt.Fprintf(a.Cikti, "[%d] %s\n", id, s.Metin())
		}
		a.tam("[%d] %s", id, s.Metin())
	}
}

func (a *Ajan) tam(format string, x ...any) {
	if a.Tam != nil {
		_ = a.Tam.Yaz(format, x...)
	}
}

// Yokla izlenen ortamların son kayıtlarını okur; yeni ve ajanın olan her kaydı doğrular, günlüğe alır ve işler.
// Dönen kimlikler bu turda işlenen kayıtlardır.
func (a *Ajan) Yokla(ctx context.Context) []int64 {
	if a.bizimDegil == nil {
		a.bizimDegil = map[int64]bool{}
	}
	var islenen []int64
	for _, ortam := range politika.IzlenenOrtamlar() {
		ds, err := a.GitHub.Dagitimlar(ctx, ortam)
		if err != nil {
			a.tam("yoklama %s: %v", ortam, err)
			continue
		}
		slices.SortFunc(ds, func(x, y github.Dagitim) int { return x.Olusturma.Compare(y.Olusturma) })
		for _, d := range ds {
			if a.simdi().Sub(d.Olusturma) > politika.KayitPenceresi || a.bizimDegil[d.ID] {
				continue
			}
			if b, err := a.Gunluk.DagitimIslendi(d.ID); err != nil || b {
				continue
			}
			if a.al(ctx, d) {
				islenen = append(islenen, d.ID)
			}
		}
	}
	return islenen
}

// al bir kaydı doğrular; geçerse günlüğe alır ve işler.
func (a *Ajan) al(ctx context.Context, d github.Dagitim) bool {
	v, err := a.Dogrulayici.Dogrula(ctx, d)
	b := gunluk.Bilgi{ID: d.ID, Tur: v.Kural.Tur, Ortam: d.Ortam, Kosu: v.Yuk.Kosu, Deneme: v.Yuk.Deneme, SHA: d.SHA,
		PlanSHA256: v.Yuk.PlanSHA256, Kip: gunluk.KipGolge}
	if err == nil && (v.Kural.Tur == politika.Toplu && a.Canli.acik(v.Plan) || a.Canli.turAcik(v.Kural.Tur)) {
		b.Kip = gunluk.KipCanli
	}
	switch n, red := kayit.RetNedeni(err); {
	case errors.Is(err, kayit.ErrBizimDegil):
		a.bizimDegil[d.ID] = true
		return false
	case red:
		if e := a.Gunluk.Reddet(b, string(n)); e == nil {
			a.yaz(d.ID, rapor.Yeni("dogrula", "", rapor.Kaldi, "kayıt reddedildi: "+n.Aciklama()))
		}
		return false
	case err != nil:
		a.tam("[%d] doğrulama geçici hata (%s): %v", d.ID, github.HataSinifi(err), err)
		return false
	}
	k, err := a.Gunluk.Sahiplen(b, v.PlanHam)
	if err != nil {
		if !errors.Is(err, gunluk.ErrIslenmis) {
			a.tam("[%d] günlüğe alınamadı: %v", d.ID, err)
		}
		return false
	}
	a.yaz(d.ID, rapor.Yeni("dogrula", "", rapor.Gecti, fmt.Sprintf("%s kaydı onaylı (koşu %d, deneme %d)", v.Kural.Tur, v.Yuk.Kosu, v.Yuk.Deneme)))
	if b.Kip == gunluk.KipCanli {
		a.yaz(d.ID, rapor.Yeni("dogrula", "", rapor.Bilgi, "canlı kip: bu kaydı ajan uygular"))
	}
	_ = k.AdimYaz("dogrula", gunluk.SonucGecti, "kayıt onaylı")
	a.Sur(ctx, k)
	return true
}

// SurenleriSur günlükte "sürüyor" olan kayıtları (atla dışındakiler) sürer.
func (a *Ajan) SurenleriSur(ctx context.Context, atla []int64) {
	ids, err := a.Gunluk.Suren()
	if err != nil {
		a.tam("süren kayıtlar okunamadı: %v", err)
		return
	}
	for _, id := range ids {
		if slices.Contains(atla, id) {
			continue
		}
		k, err := a.Gunluk.Kayit(id)
		if err != nil {
			a.tam("[%d] günlük kaydı açılamadı: %v", id, err)
			continue
		}
		a.Sur(ctx, k)
	}
}

// Sur bir kaydın adımlarını kaldığı yerden koşturur ve sonucunu günlüğe ve rapora yazar.
func (a *Ajan) Sur(ctx context.Context, k *gunluk.Kayit) {
	b, err := k.Bilgi()
	if err != nil {
		a.tam("[%d] kayıt bilgisi okunamadı: %v", k.ID, err)
		return
	}
	if b.Kip == gunluk.KipCanli {
		if b.Tur == politika.Toplu {
			a.surCanli(ctx, k, b)
		} else {
			a.surAyar(ctx, k, b)
		}
		return
	}
	adimlar, err := a.adimlar(k, b)
	if err != nil {
		_ = k.DurumYaz(gunluk.DurumKaldi, "plan")
		a.yaz(k.ID, rapor.Yeni("sur", "", rapor.Kaldi, "günlükteki plan okunamadı"))
		return
	}
	y := &adim.Yurutucu{Kayit: k, Golge: true, YenidenDenetle: a.YenidenDenetle}
	err = y.Yurut(ctx, adimlar)
	var bekle *adim.Bekle
	var elle *adim.ElleKurtarildi
	switch {
	case ctx.Err() != nil:
		a.tam("[%d] ajan duruyor; iş kaldığı yerden sürecek", k.ID)
	case err == nil:
		_ = k.DurumYaz(gunluk.DurumBitti, "")
		a.yaz(k.ID, rapor.Yeni("sonuc", "", rapor.Gecti, "gölge kip: bütün denetimler geçti, hiçbir şey yazılmadı"))
	case errors.As(err, &bekle):
		if bekle.Yeni {
			a.yaz(k.ID, rapor.Yeni("sonuc", "", rapor.Bekle, bekle.Neden))
		}
	case errors.As(err, &elle):
		_ = k.DurumYaz(gunluk.DurumElleKurtarildi, elle.Sonuc)
		a.yaz(k.ID, rapor.Yeni("sonuc", "", rapor.Bilgi, "elle kurtarıldı ("+elle.Sonuc+"); ajan bu işte hiçbir şey yazmadı"))
	default:
		_ = k.DurumYaz(gunluk.DurumKaldi, "")
		a.tam("[%d] durdu: %v", k.ID, err)
		a.yaz(k.ID, rapor.Yeni("sonuc", "", rapor.Kaldi, "durdu; canlı kipte platform sorumlusuna posta giderdi"))
	}
}

// adimlar kaydın türüne göre adımlarıdır.
func (a *Ajan) adimlar(k *gunluk.Kayit, b gunluk.Bilgi) ([]adim.Adim, error) {
	switch b.Tur {
	case politika.Toplu:
		ham, err := k.Plan()
		if err != nil {
			return nil, err
		}
		p, err := plan.Ayristir(ham)
		if err != nil {
			return nil, err
		}
		return a.topluAdimlari(k, p), nil
	case politika.Plan:
		return []adim.Adim{a.planAdimi(k.ID, b)}, nil
	case politika.Ayar:
		return []adim.Adim{a.kapiAdimi(k.ID, b.Alindi.Add(time.Hour)), a.yenidenPlanAdimi(k.ID, b),
			{Ad: "uygula", Yazar: true, Kos: golgeUygulanmaz, Kanit: func(context.Context) (bool, error) { return false, nil }}}, nil
	case politika.Gorev:
		return []adim.Adim{a.golgeGorevAdimi(k, b)}, nil
	}
	return nil, fmt.Errorf("bilinmeyen tür")
}

func golgeUygulanmaz(context.Context) (string, error) {
	return "", errors.New("gölge kayıt uygulanmaz")
}

// kapiAdimi: ortak kilit, çakışma kapıları ve Dokploy'a ulaşım. Gölge kipte ajan beklemez ve kilidi almaz; canlı kipte
// ne yapacağını yazar.
func (a *Ajan) kapiAdimi(id int64, sonAn time.Time) adim.Adim {
	return adim.Adim{Ad: "kapilar", Kos: func(ctx context.Context) (string, error) {
		var satirlar []rapor.Satir
		if d := kilit.TutuluMu(a.OrtakKilit, a.ProcLocks); d == kilit.Tutuluyor {
			satirlar = append(satirlar, rapor.Yeni("kapilar", "", rapor.Bilgi, "ortak kilit tutuluyor (sihirbaz); canlı kipte beklerdi"))
		} else {
			satirlar = append(satirlar, rapor.Yeni("kapilar", "", rapor.Bilgi, "ortak kilit: "+d.String()))
		}
		if kr := a.Kapilar.Denetle(ctx); kr.Bekle {
			for _, n := range kr.Nedenler {
				satirlar = append(satirlar, rapor.Yeni("kapilar", "", rapor.Bilgi, "canlı kipte beklerdi: "+n))
			}
		} else {
			satirlar = append(satirlar, rapor.Yeni("kapilar", "", rapor.Gecti, "çakışan iş yok"))
		}
		if err := a.Dokploy.Ulasilabilir(ctx); err != nil {
			a.tam("[%d] Dokploy: %v", id, err)
			// Dokploy yeniden başlıyor ya da anahtar o an dönüyor olabilir: süre dolana dek bekle.
			if a.simdi().Before(sonAn) {
				return "", &adim.Bekle{Neden: "Dokploy API'sine ulaşılamıyor; yeniden denenecek"}
			}
			satirlar = append(satirlar, rapor.Yeni("kapilar", "", rapor.Kaldi, "Dokploy API'sine ulaşılamadı ya da anahtar kabul edilmedi"))
			a.yaz(id, satirlar...)
			return "Dokploy ulaşılamadı", errors.New("dokploy")
		}
		satirlar = append(satirlar, rapor.Yeni("kapilar", "", rapor.Gecti, "Dokploy API'si anahtarı kabul etti"))
		a.yaz(id, satirlar...)
		return "kapılar denetlendi", nil
	}}
}

// topluAdimlari gölge kipte alınmış bir toplu yayının adımlarıdır (canlı kipte canliAdimlari).
func (a *Ajan) topluAdimlari(k *gunluk.Kayit, p *plan.Plan) []adim.Adim {
	adimlar := []adim.Adim{a.kapiAdimi(k.ID, p.SonGecerlilik)}
	for _, pu := range p.Urunler {
		u, _ := politika.UrunBul(pu.Ad) // plan ayrıştırılırken katalogdan geçti
		adimlar = append(adimlar,
			adim.Adim{Ad: "hazirlik-" + u.Ad, Kos: func(ctx context.Context) (string, error) {
				s := a.Denetci.Hazirlik(ctx, u, pu, true)
				a.yaz(k.ID, s.Satirlar...)
				if !s.Gecti {
					return "hazırlık denetimi düştü", errors.New("hazırlık")
				}
				return "hazırlık geçti", nil
			}},
			adim.Adim{Ad: "uygula-" + u.Ad, Yazar: true,
				Kos:   golgeUygulanmaz,
				Kanit: func(ctx context.Context) (bool, error) { return a.Denetci.HedefteMi(ctx, u, pu) }},
			adim.Adim{Ad: "dogrulama-" + u.Ad, Kos: func(ctx context.Context) (string, error) {
				// Gölge kipte dağıtımı sihirbaz yapar: koşan görevler hedef özete geçene dek beklenir.
				hedefte, err := a.Denetci.HedefteMi(ctx, u, pu)
				if err != nil {
					a.tam("[%d] koşan özet okunamadı: %v", k.ID, err)
				}
				if !hedefte {
					if !a.simdi().Before(p.SonGecerlilik) {
						a.yaz(k.ID, rapor.Yeni("dogrulama", u.Ad, rapor.Kaldi, "planın süresi içinde koşan görevler hedef özete geçmedi"))
						return "hedef özete geçilmedi", errors.New("hedef")
					}
					return "", &adim.Bekle{Neden: "hedef özet bekleniyor (yayını sihirbaz yapıyor)"}
				}
				s := a.Denetci.Dogrulama(ctx, u, pu, p.Kosu, true)
				if s.Gecici && a.simdi().Before(p.SonGecerlilik) {
					// Swarm güncellemesi, yeni görevin sağlık denetimi ya da Dokploy dağıtımı sürüyor: bitince yeniden.
					return "", &adim.Bekle{Neden: "dağıtım sürüyor (Swarm, sağlık ya da Dokploy)"}
				}
				a.yaz(k.ID, s.Satirlar...)
				if !s.Gecti {
					_, gs := sunucu.GeriAlma(u, pu, nil)
					a.yaz(k.ID, gs...)
					return "doğrulama düştü", errors.New("dogrulama")
				}
				return "doğrulama geçti", nil
			}},
		)
	}
	adimlar = append(adimlar, adim.Adim{Ad: "sonra", Kos: func(context.Context) (string, error) {
		var t []gunluk.SonraTanim
		for _, s := range p.Sonra {
			t = append(t, gunluk.SonraTanim{Urun: s.Urun, Denetim: s.Denetim, Saat: s.Saat})
		}
		if err := k.SonraEkle(a.simdi(), t); err != nil {
			return "", err
		}
		return fmt.Sprintf("%d sonra denetimi zamanlandı", len(t)), nil
	}})
	return adimlar
}

// planAdimi ayar değişikliğinin planını bütün motorlarla hesaplar; özetini, motor motor özetleri ve satırlarını günlüğe
// yazar. Canlı kipte onaylayıcının gördüğü günlükteki bu plandır.
func (a *Ajan) planAdimi(id int64, b gunluk.Bilgi) adim.Adim {
	return adim.Adim{Ad: "plan", Kos: func(ctx context.Context) (string, error) {
		if len(a.Motorlar) == 0 {
			a.yaz(id, rapor.Yeni("plan", "", rapor.Kaldi, "kayıtlı ayar motoru yok; motorlar sonraki biletlerle gelir"))
			return "motor yok", &durma{"kayıtlı ayar motoru yok"}
		}
		g, err := a.girdi(ctx, id, b, "plan")
		if err != nil {
			return "", err
		}
		planlar, err := motor.HepsiniPlanla(ctx, a.Motorlar, g)
		if err != nil {
			return "", a.planlanamadi(id, "plan", err)
		}
		kayit := gunluk.AyarPlanKaydi{Ozet: motor.BirlesikOzet(planlar)}
		kayit.Satirlar = planSatirlari(planlar, kayit.Ozet)
		if b.Kip == gunluk.KipCanli && len(rapor.Ozet(kayit.Satirlar)) > enBuyukOzet {
			return "", &durma{"plan GitHub'da gösterilemeyecek kadar uzun; değişiklik bölünmeli"}
		}
		for _, p := range planlar {
			kayit.Motorlar = append(kayit.Motorlar, gunluk.MotorPlani{Motor: p.Motor, Ozet: p.Ozet(), Durdu: p.Durdu, Kapali: p.Kapali})
		}
		if err := a.Gunluk.AyarPlaniYaz(b.Kosu, b.Deneme, kayit); err != nil && !errors.Is(err, gunluk.ErrIslenmis) {
			return "", err
		}
		a.yaz(id, kayit.Satirlar...)
		return "plan " + rapor.KisaOzet(kayit.Ozet), nil
	}}
}

func (a *Ajan) planlanamadi(id int64, adimAdi string, err error) error {
	const neden = "bir motor planlayamadı"
	a.tam("[%d] %s: %v", id, adimAdi, err)
	a.yaz(id, rapor.Yeni(adimAdi, "", rapor.Kaldi, neden))
	return &durma{neden}
}

// girdi motorların girdisini hazırlar.
func (a *Ajan) girdi(ctx context.Context, id int64, b gunluk.Bilgi, adimAdi string) (motor.Girdi, error) {
	g := motor.Girdi{Commit: b.SHA, Onayli: a.onaylananDurmalar(b)}
	if a.Icerik == nil {
		return g, nil
	}
	var err error
	g.Dizin, err = a.icerikAl(ctx, id, b, a.Icerik, adimAdi)
	return g, err
}

// icerikAl onaylı commit'in içeriğini sunucuya alır ve dizinini verir. GitHub'a o an ulaşılamıyorsa kayıt alındıktan
// sonraki bir saat boyunca beklenir; sonra adım düşer.
func (a *Ajan) icerikAl(ctx context.Context, id int64, b gunluk.Bilgi, ic Icerik, adimAdi string) (string, error) {
	d, err := ic.Hazirla(ctx, b.SHA)
	if err == nil {
		return d, nil
	}
	a.tam("[%d] içerik: %v", id, err)
	if !errors.Is(err, icerik.ErrArsiv) && a.simdi().Before(b.Alindi.Add(time.Hour)) {
		return "", &adim.Bekle{Neden: "onaylı commit'in içeriği alınamadı; yeniden denenecek"}
	}
	const neden = "onaylı commit'in içeriği alınamadı ya da kurallara uymuyor"
	a.yaz(id, rapor.Yeni(adimAdi, "", rapor.Kaldi, neden))
	return "", &durma{neden}
}

func planSatirlari(planlar []motor.Plan, ozet string) []rapor.Satir {
	degisen, durdu := 0, ""
	var satirlar []rapor.Satir
	for _, p := range planlar {
		switch {
		case p.Kapali:
			durdu += p.Motor + " kapalı, uygulanmaz; "
		case p.Durdu:
			durdu += p.Motor + " durdu, uygulanmaz; "
		case !p.Bos:
			degisen++
		}
		satirlar = append(satirlar, p.Satirlar...)
	}
	return append(satirlar, rapor.Yeni("plan", "", rapor.Gecti,
		fmt.Sprintf("%d motor, %d motorda değişiklik; %splan özeti %s", len(planlar), degisen, durdu, rapor.KisaOzet(ozet))))
}

// yenidenPlanAdimi onaydan sonra planı yeniden hesaplar: onaylananla aynı değilse uygulanmaz (canlı arada değişti). Durmuş
// motor zaten uygulanmaz; durma nedeninin değişmesi öbür motorların onayını düşürmez.
func (a *Ajan) yenidenPlanAdimi(id int64, b gunluk.Bilgi) adim.Adim {
	return adim.Adim{Ad: "yeniden-plan", Kos: func(ctx context.Context) (string, error) {
		g, err := a.girdi(ctx, id, b, "yeniden-plan")
		if err != nil {
			return "", err
		}
		planlar, err := motor.HepsiniPlanla(ctx, a.Motorlar, g)
		if err != nil {
			return "", a.planlanamadi(id, "yeniden-plan", err)
		}
		onayli, err := a.onaylananPlan(id, b)
		if err != nil {
			return "", err
		}
		var fark string
		var duran []string
		for _, p := range planlar {
			o, neden := motorOnayi(onayli, p)
			if fark == "" {
				fark = neden
			}
			if o.Durdu || p.Durdu {
				duran = append(duran, p.Motor)
			}
		}
		switch {
		case fark != "":
		case len(onayli.Motorlar) != len(planlar):
			fark = ayarDegisti
		case onayli.Ozet != b.PlanSHA256:
			fark = planFarkli
		}
		if fark != "" {
			a.yaz(id, rapor.Yeni("yeniden-plan", "", rapor.Kaldi, fark))
			return "plan farklı", &durma{fark}
		}
		metin := "plan onaylananla aynı"
		if b.Kip != gunluk.KipCanli {
			metin += "; canlı kipte uygulanırdı"
		}
		if len(duran) > 0 {
			metin += "; durduğu için uygulanmaz: " + strings.Join(duran, ", ")
		}
		a.yaz(id, rapor.Yeni("yeniden-plan", "", rapor.Gecti, metin))
		return "plan aynı", nil
	}}
}

// SonraKos zamanı gelmiş sonra denetimlerini koşar. Denetim okuyamazsa (koşul henüz yok ya da ulaşılamadı) bir gün
// sonra yeniden dener.
func (a *Ajan) SonraKos(ctx context.Context) {
	hazir, err := a.Gunluk.SonraHazir(a.simdi())
	if err != nil {
		a.tam("sonra denetimleri okunamadı: %v", err)
		return
	}
	for _, s := range hazir {
		u, ok := politika.UrunBul(s.Urun)
		k, err := a.Gunluk.Kayit(s.Dagitim)
		if !ok || err != nil {
			_, _ = a.Gunluk.SonraSonuc(s, gunluk.SonraDustu)
			continue
		}
		sonuc := gunluk.SonraDustu
		switch s.Denetim {
		case "dis-saglik":
			r := a.Denetci.SaglikDenetimi(ctx, u)
			a.yaz(s.Dagitim, r.Satirlar...)
			switch {
			case r.Gecti:
				sonuc = gunluk.SonraGecti
			case r.Gecici:
				sonuc = gunluk.SonraKosulYok
			}
		case "kosan-ozet":
			ham, _ := k.Plan()
			p, perr := plan.Ayristir(ham)
			if perr != nil {
				break
			}
			for _, pu := range p.Urunler {
				if pu.Ad != u.Ad {
					continue
				}
				hedefte, err := a.Denetci.HedefteMi(ctx, u, pu)
				switch {
				case err != nil:
					sonuc = gunluk.SonraKosulYok
					a.yaz(s.Dagitim, rapor.Yeni("sonra", u.Ad, rapor.Bekle, "koşan özet okunamadı; yarın yeniden"))
				case hedefte:
					sonuc = gunluk.SonraGecti
					a.yaz(s.Dagitim, rapor.Yeni("sonra", u.Ad, rapor.Gecti, "koşan görevler hâlâ yayının özetinde"))
				default:
					// Arada meşru yeni bir yayın olduysa (GHCR :production artık başka) bu bir düşüş değildir.
					if prod, err := a.Denetci.GHCR.Ozet(ctx, u.Imaj, "production"); err == nil && prod != pu.HedefOzet {
						sonuc = gunluk.SonraGecti
						a.yaz(s.Dagitim, rapor.Yeni("sonra", u.Ad, rapor.Bilgi, "daha yeni bir yayın var; bu yayının özeti artık koşmuyor"))
						break
					}
					a.yaz(s.Dagitim, rapor.Yeni("sonra", u.Ad, rapor.Kaldi, "koşan görevler artık yayının özetinde değil"))
				}
			}
		}
		if _, err := a.Gunluk.SonraSonuc(s, sonuc); err != nil {
			a.tam("[%d] sonra sonucu yazılamadı: %v", s.Dagitim, err)
		}
	}
}

// Calis ajanın servis döngüsüdür: her aralıkta açık kalmış sahip girişlerine bakar, yoklar, süren işleri sürer, sonra
// denetimlerini koşar.
func (a *Ajan) Calis(ctx context.Context, aralik time.Duration) error {
	a.GorevDurdur(ctx)
	for {
		a.SahipDenetle(ctx)
		islenen := a.Yokla(ctx)
		a.SurenleriSur(ctx, islenen)
		a.SonraKos(ctx)
		a.dokumTemizle()
		a.yedekleriTazele(ctx)
		a.farkTopla(ctx, islenen)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(aralik):
		}
	}
}
