package ajan

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/adim"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

// Ayar değişikliğinin canlı kipi iki kayıtla yürür.
//
// Plan kaydında ajan bütün motorların planını hesaplar, satırlarını check run'a, tam özetini dağıtım durumuna yazar.
// Onaylayıcı bunları görerek onay verir.
//
// Ayar kaydında (onaydan sonra) planı yeniden hesaplar: onaylananla aynı değilse hiçbir şey yazılmaz. Sonra motorları
// verilen sırayla tek tek, her birini ortak kilit altında uygular: planla, özeti onaylananla karşılaştır, uygula. Boş
// planda da uygular, çünkü motor başarısını orada kaydeder (RabbitMQ'nun production motoru sandbox'ın kaydını arar,
// OpenTofu state'ini yazar). Motor düşerse sonrakilere geçilmez. Yazmadan duran motor (Durdu, ErrDurdu) atlanır; öbürleri
// uygulanır, iş yine de KALDI ile biter. Ajanda kapalı olan motor da atlanır; iş ancak commit onun tanımlarını
// değiştiriyorsa KALDI ile biter.
//
// Yarıda kalan uygulama kendiliğinden sürdürülmez: kalan iş artık onaylanan plan değildir, yeni koşu ve yeni onay ister.

// Günlükteki adım adları. Motorun sonucu adimUrunSonuc ile yazılır.
const (
	adimKontrol = "bildirim-kontrol"
	adimYazim   = "yazim-" // motor yazmaya başladı
)

const (
	planFarkli  = "plan onaylanandan farklı; canlı arada değişti, yeni onay gerekir"
	ayarDegisti = "ajanın motor ayarı onaydan sonra değişti; yeni koşu ve yeni onay gerekir"
	motorDurdu  = "motor durdu, hiçbir şey yazmadı"
	motorKapali = "motor kapalı, değişiklikleri uygulanmaz"
	yeniKosu    = "yeni koşu ve yeni onay gerekir"
	// enBuyukOzet: GitHub check run özetinin sınırı 65535 karakterdir. Kesilmiş bir plan onaya sunulmaz.
	enBuyukOzet = 60000
)

// turMetni kaydın türüne göre bildirim metinleridir: rapor satırının adımı, check run'ın adı, postanın konusu.
func turMetni(t politika.Tur) (m struct{ adim, kontrol, posta string }) {
	m.adim, m.kontrol, m.posta = "yayin", "skylab-deployer", "Production yayını durdu"
	switch t {
	case politika.Plan:
		m.adim, m.kontrol, m.posta = "plan", "skylab-deployer-plan", "Ayar planı hesaplanamadı"
	case politika.Ayar:
		m.adim, m.kontrol, m.posta = "ayar", "skylab-deployer-ayar", "Ayar uygulaması durdu"
	case politika.Gorev:
		m.adim, m.kontrol, m.posta = "gorev", "skylab-deployer-gorev", "Tek seferlik görev durdu"
	}
	return m
}

// turAcik ürün yayını dışındaki bir kaydın türünün anahtarının açık olduğunu söyler.
func (c *Canli) turAcik(t politika.Tur) bool {
	switch {
	case c == nil:
		return false
	case t == politika.Gorev:
		return c.Gorev != nil
	}
	return c.Ayar && (t == politika.Plan || t == politika.Ayar)
}

// surAyar canlı kipte alınmış bir plan, ayar ya da görev kaydını kaldığı yerden sürer.
func (a *Ajan) surAyar(ctx context.Context, k *gunluk.Kayit, b gunluk.Bilgi) {
	if !a.Canli.turAcik(b.Tur) {
		a.dokunma(k.ID)
		return
	}
	_, bitti, err := k.SonAdim(adimSonuc)
	if err != nil {
		a.tam("[%d] günlük okunamadı: %v", k.ID, err)
		return
	}
	if !bitti {
		adimlar := []adim.Adim{a.planAdimi(k.ID, b), a.planBildirAdimi(k, b)}
		switch b.Tur {
		case politika.Ayar:
			adimlar = a.ayarAdimlari(k, b)
		case politika.Gorev:
			adimlar = []adim.Adim{a.gorevAdimi(k, b)}
		}
		var bekle *adim.Bekle
		var elle *adim.ElleKurtarildi
		var d *durma
		sonuc, neden := gunluk.SonucKaldi, "beklenmeyen hata; ayrıntı sunucu günlüğünde"
		err := (&adim.Yurutucu{Kayit: k}).Yurut(ctx, adimlar)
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
			if errors.As(err, &d) {
				neden = d.neden
			}
		case b.Tur == politika.Plan:
			sonuc, neden = gunluk.SonucGecti, "plan hazır"
		case b.Tur == politika.Gorev:
			sonuc, neden = gunluk.SonucGecti, "görev tamamlandı"
		default:
			sonuc, neden = a.motorlarinSonucu(k, b)
		}
		if err := k.AdimYaz(adimSonuc, sonuc, neden); err != nil {
			a.tam("[%d] sonuç günlüğe yazılamadı: %v", k.ID, err)
			return
		}
	}
	a.kapat(ctx, k, b)
}

// planBildirAdimi planın satırlarını check run'a yazar. Tam özet ancak ondan sonra yazılır (kapat): onay ekranı özet
// gelince açılır, onaylayıcının göreceği satırlar o anda yerinde olmalı.
func (a *Ajan) planBildirAdimi(k *gunluk.Kayit, b gunluk.Bilgi) adim.Adim {
	return adim.Adim{Ad: adimKontrol, Yazar: true,
		Kos: func(ctx context.Context) (string, error) {
			p, err := a.onaylananPlan(k.ID, b)
			if err != nil {
				return "", err
			}
			m := turMetni(b.Tur)
			var duran []string
			for _, x := range p.Motorlar {
				if x.Durdu {
					duran = append(duran, x.Motor)
				}
			}
			metin := "plan özeti " + rapor.KisaOzet(p.Ozet)
			if len(duran) > 0 {
				metin += "; uygulanmayacak: " + strings.Join(duran, ", ")
			}
			baslik := rapor.Yeni(m.adim, "", rapor.Gecti, metin)
			if err := a.Canli.GitHub.KontrolYaz(ctx, b.SHA, m.kontrol, true, baslik, p.Satirlar); err != nil {
				a.tam("[%d] plan check run'a yazılamadı: %v", k.ID, err)
				if a.simdi().Before(b.Alindi.Add(bildirimDenemes)) {
					return "", &adim.Bekle{Neden: "plan GitHub'a yazılamadı; yeniden denenecek"}
				}
				return "", &durma{"plan GitHub'a yazılamadı"}
			}
			return "", nil
		},
		// Yazılmış bir check run geri alınamaz; yeniden okumak gerekmez.
		Kanit: func(context.Context) (bool, error) { return a.gecti(k, adimKontrol) }}
}

func (a *Ajan) planOzetiYaz(ctx context.Context, id int64, b gunluk.Bilgi) error {
	p, err := a.onaylananPlan(id, b)
	if err != nil {
		return err
	}
	return a.Canli.GitHub.PlanOzetiYaz(ctx, id, p.Ozet)
}

// onaylananPlan ajanın bu koşu için günlüğe yazdığı plandır; onaylayıcıya bu gösterildi.
func (a *Ajan) onaylananPlan(id int64, b gunluk.Bilgi) (gunluk.AyarPlanKaydi, error) {
	p, var_, err := a.Gunluk.AyarPlaniOku(b.Kosu, b.Deneme)
	if err != nil || !var_ {
		a.tam("[%d] plan kaydı: %v", id, err)
		return p, &durma{"planın günlükteki kaydı okunamadı"}
	}
	return p, nil
}

// motorOnayi motorun onaylanan plandaki halini ve şimdiki planının ona uymama nedenini (uyuyorsa boş) döner. Onayda ya
// da şimdi durmuş motor uyar sayılır ama uygulanmaz.
func motorOnayi(onayli gunluk.AyarPlanKaydi, p motor.Plan) (o gunluk.MotorPlani, neden string) {
	i := slices.IndexFunc(onayli.Motorlar, func(o gunluk.MotorPlani) bool { return o.Motor == p.Motor })
	if i < 0 {
		return o, ayarDegisti
	}
	switch o = onayli.Motorlar[i]; {
	case o.Durdu || p.Durdu || o.Ozet == p.Ozet():
		return o, ""
	case o.Kapali != p.Kapali:
		return o, ayarDegisti
	}
	return o, planFarkli
}

// onaylananDurmalar onaydan sonra, onaylanan plandaki motorların durmuş olup olmadığıdır. Plan kaydında nil'dir.
func (a *Ajan) onaylananDurmalar(b gunluk.Bilgi) map[string]bool {
	if b.Tur != politika.Ayar {
		return nil
	}
	l := map[string]bool{}
	p, _, _ := a.Gunluk.AyarPlaniOku(b.Kosu, b.Deneme) // okunamayan kayıt karşılaştırmada zaten durdurur
	for _, m := range p.Motorlar {
		l[m.Motor] = m.Durdu
	}
	return l
}

// ayarAdimlari: plan yeniden hesaplanır (yarım kalmış bir ürün yayını varken beklenir), sonra motorlar sırayla uygulanır.
func (a *Ajan) ayarAdimlari(k *gunluk.Kayit, b gunluk.Bilgi) []adim.Adim {
	yeniden := a.yenidenPlanAdimi(k.ID, b)
	planla := yeniden.Kos
	yeniden.Kos = func(ctx context.Context) (kanit string, err error) {
		err = a.evre(ctx, k, b, yeniden.Ad, func(ctx context.Context) (err error) {
			if err = a.yarimYayinYok(k.ID, b); err == nil {
				kanit, err = planla(ctx)
			}
			return err
		})
		return kanit, err
	}
	adimlar := []adim.Adim{yeniden}
	for _, m := range a.Motorlar {
		ad := adimUygula + m.Ad()
		adimlar = append(adimlar, adim.Adim{Ad: ad, Yazar: true,
			Kos: func(ctx context.Context) (string, error) {
				return "", a.evre(ctx, k, b, m.Ad(), func(ctx context.Context) error { return a.motoruUygula(ctx, k, b, m) })
			},
			// Yalnız tamamlanmış adım kanıttır. Planın boş olması değildir: işi ajan bitirmemiş olabilir.
			Kanit: func(context.Context) (bool, error) { return a.gecti(k, ad) }})
	}
	return adimlar
}

func (a *Ajan) yarimYayinYok(id int64, b gunluk.Bilgi) error {
	yarim, err := a.Gunluk.YarimKalanlar()
	switch {
	case err != nil:
		a.tam("[%d] yarım kayıtlar: %v", id, err)
		return &durma{"günlük okunamadı"}
	case len(yarim) == 0:
		return nil
	case a.simdi().Before(b.Alindi.Add(time.Hour)):
		return &adim.Bekle{Neden: "önceki yayın sürüyor; yeniden denenecek"}
	}
	return &durma{"önceki bir yayın yarım kalmış; önce o kurtarılmalı"}
}

// motoruUygula bir motoru ortak kilit altında uygular ve sonucunu günlüğe yazar.
func (a *Ajan) motoruUygula(ctx context.Context, k *gunluk.Kayit, b gunluk.Bilgi, m motor.Motor) error {
	dur := func(neden string) error { return &durma{m.Ad() + ": " + neden} }
	yaz := func(ad, sonuc, kanit string) error {
		if err := k.AdimYaz(ad+m.Ad(), sonuc, kanit); err != nil {
			a.tam("[%d] %s günlüğe yazılamadı: %v", k.ID, m.Ad(), err)
			return dur("günlük yazılamadı")
		}
		return nil
	}
	_, bitti, err := k.SonAdim(adimUrunSonuc + m.Ad())
	_, basladi, err2 := k.SonAdim(adimYazim + m.Ad())
	switch {
	case err != nil || err2 != nil:
		a.tam("[%d] günlük okunamadı: %v", k.ID, errors.Join(err, err2))
		return dur("günlük okunamadı")
	case bitti: // ajan sonucu yazdıktan sonra, adımı kapatmadan öldü
		return nil
	case basladi:
		return dur("uygulama yarıda kaldı; " + yeniKosu)
	}
	onayli, err := a.onaylananPlan(k.ID, b)
	if err != nil {
		return err
	}
	if a.simdi().Sub(onayli.Zaman) > politika.EnUzunPlanOmru {
		return dur("onaylanan planın süresi doldu")
	}
	// Ajan iki motorun arasında ölmüş ve o sırada bir ürün yayını yarım kalmış olabilir.
	if err := a.yarimYayinYok(k.ID, b); err != nil {
		return err
	}
	g, err := a.girdi(ctx, k.ID, b, adimUygula+m.Ad())
	if err != nil {
		return err
	}
	p, err := m.Planla(ctx, g)
	if err != nil {
		a.tam("[%d] %s: %v", k.ID, m.Ad(), err)
		return dur("planlanamadı")
	}
	p.Motor = m.Ad()
	switch o, neden := motorOnayi(onayli, p); {
	case neden != "":
		return dur(neden)
	case p.Kapali && p.Durdu:
		return yaz(adimUrunSonuc, gunluk.SonucKaldi, motorKapali)
	case p.Kapali:
		return yaz(adimUrunSonuc, gunluk.SonucAtlandi, motorKapali)
	case p.Durdu:
		return yaz(adimUrunSonuc, gunluk.SonucKaldi, motorDurdu)
	case o.Durdu && o.Kapali:
		return yaz(adimUrunSonuc, gunluk.SonucKaldi, "motor onaylanan planda kapalıydı, sonra açıldı; "+yeniKosu)
	case o.Durdu:
		return yaz(adimUrunSonuc, gunluk.SonucKaldi, "onaylanan planda durmuştu; "+yeniKosu)
	}
	if err := yaz(adimYazim, gunluk.SonucBasladi, ""); err != nil {
		return err
	}
	switch err := m.Uygula(ctx, g, p); {
	case errors.Is(err, motor.ErrDurdu):
		a.tam("[%d] %s durdu: %v", k.ID, m.Ad(), err)
		return yaz(adimUrunSonuc, gunluk.SonucKaldi, motorDurdu)
	case err == nil && p.Bos:
		return yaz(adimUrunSonuc, gunluk.SonucGecti, "değişiklik yoktu")
	case err == nil:
		return yaz(adimUrunSonuc, gunluk.SonucGecti, "uygulandı")
	case ctx.Err() != nil:
		return ctx.Err()
	default: // hata metni broker'daki adları taşıyabilir: yalnız sunucu günlüğüne
		a.tam("[%d] %s: %v", k.ID, m.Ad(), err)
		return dur("uygulama tamamlanmadı, bir kısmı yazılmış olabilir; " + yeniKosu)
	}
}

// motorlarinSonucu bütün adımları tamamlanmış ayar kaydının sonucudur.
func (a *Ajan) motorlarinSonucu(k *gunluk.Kayit, b gunluk.Bilgi) (sonuc, neden string) {
	uygulanan := 0
	var kapali, kalan []string
	for _, s := range a.motorOzeti(k, b) {
		switch {
		case s.Sonuc == rapor.Gecti:
			uygulanan++
		case s.Sonuc == rapor.Atlandi && s.Ileti == motorKapali:
			kapali = append(kapali, s.Urun)
		default:
			kalan = append(kalan, s.Urun)
		}
	}
	sonuc, neden = gunluk.SonucGecti, fmt.Sprintf("%d motor uygulandı", uygulanan)
	if len(kapali) > 0 {
		neden += "; kapalı: " + strings.Join(kapali, ", ")
	}
	if uygulanan == 0 || len(kalan) > 0 {
		sonuc, neden = gunluk.SonucKaldi, neden+"; uygulanmayan: "+strings.Join(kalan, ", ")
	}
	return sonuc, neden
}

// motorOzeti ayar kaydının motor motor sonucudur (check run ve posta için).
func (a *Ajan) motorOzeti(k *gunluk.Kayit, b gunluk.Bilgi) []rapor.Satir {
	p, _ := a.onaylananPlan(k.ID, b)
	var l []rapor.Satir
	for _, m := range p.Motorlar {
		sonuc, ileti := rapor.Atlandi, "hiç başlamadı"
		if s, var_, _ := k.SonAdim(adimUrunSonuc + m.Motor); var_ {
			ileti = s.Kanit
			switch s.Sonuc {
			case gunluk.SonucGecti:
				sonuc = rapor.Gecti
			case gunluk.SonucKaldi:
				sonuc = rapor.Kaldi
			}
		} else if _, var_, _ := k.SonAdim(adimYazim + m.Motor); var_ {
			sonuc, ileti = rapor.Kaldi, "yarıda kaldı"
		}
		l = append(l, rapor.Yeni("uygula", m.Motor, sonuc, ileti))
	}
	return l
}

// yedekleyen motorun durumunun sunucu dışında bir kopyası vardır. YedekTazele kopyanın art arda kaçıncı kez
// alınamadığını döner; alındıysa ya da daha sırası gelmediyse 0.
type yedekleyen interface{ YedekTazele(ctx context.Context) int }

// yedekleriTazele düşen bir yedeği sonraki ayar değişikliğini beklemeden yeniden dener. Döngü de yedeği beklemez: asılı
// kalan bir yükleme ürün yayınını geciktirmemeli.
func (a *Ajan) yedekleriTazele(ctx context.Context) {
	for _, m := range a.Motorlar {
		if y, var_ := m.(yedekleyen); var_ {
			go a.yedekTazele(ctx, m.Ad(), y)
		}
	}
}

// yedekTazele üçüncü düşüşte posta gönderir, düşmeye devam ederse günde bir yineler (motor saatte bir dener).
func (a *Ajan) yedekTazele(ctx context.Context, ad string, y yedekleyen) {
	n := y.YedekTazele(ctx)
	if n < 3 || (n-3)%24 != 0 || a.Canli == nil || a.Canli.Uyari == nil {
		return
	}
	c, iptal := context.WithTimeout(ctx, 2*time.Minute)
	defer iptal()
	s := rapor.Yeni("yedek", ad, rapor.Kaldi, fmt.Sprintf("uzak yedek art arda %d kez alınamadı; son state yalnız sunucuda", n))
	if err := a.Canli.Uyari.Gonder(c, "Ayar state'inin yedeği alınamıyor", []rapor.Satir{s}); err != nil {
		a.tam("%s: yedek uyarısı gönderilemedi: %v", ad, err)
	}
}
