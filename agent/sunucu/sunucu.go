// Package sunucu, yayın ajanının bir ürün için sunucuda baktığı denetimlerdir; hepsi yalnız okur.
//
// Hazırlık (yayından önce; sihirbazdaki --server-hazirlik): GHCR'daki :production özeti onaylanan plandaki yayın
// öncesi özetle aynı (arada başka bir yayın girmemiş); Dokploy uygulaması var, kaynağı docker, kayıt defteri kimliği
// boş (GHCR anonim çekilir); koşan görevler tek bir özette ve sağlıklı; imaj alanı :production ya da o özet; canlı kipte
// site dışarıdan zaten sağlıklı.
//
// Doğrulama (dağıtımdan sonra; sihirbazdaki --server): GHCR :production = plandaki test edilmiş özet; Dokploy imaj
// alanı o özet; son Dokploy dağıtımı bitmiş; Swarm güncellemesi tamam; bütün koşan görevler o özette ve sağlıklı; dış
// sağlık adresi üç kez art arda beklenen kodu veriyor; ön yüzün sayfasındaki derleme işareti plandaki kaynak commit; ürünün production dalının
// başı bu toplu yayının izini taşıyor.
//
// Veritabanı olan üründe ikisine de göç kapıları eklenir (goc.go).
//
// Her denetim rapora bir satır yazar; satırlar yalnız sabit metin, sayı ve kısaltılmış özet taşır.
package sunucu

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/docker"
	"github.com/skylab-kulubu/skylab-infra/agent/dokploy"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

// Dokploy, Docker, GHCR, Saglik ve Iz denetimlerin okuduğu kaynaklardır (testte sahte).
type (
	Dokploy interface {
		UygulamaBul(ctx context.Context, appName string) (dokploy.Uygulama, error)
		SonDagitim(ctx context.Context, id string) (dokploy.Dagitim, bool, error)
	}
	Docker interface {
		Servis(ctx context.Context, ad string) (docker.Servis, error)
		KosanGorevler(ctx context.Context, servis, imaj string) ([]docker.Gorev, error)
	}
	GHCR interface {
		Ozet(ctx context.Context, imaj, etiket string) (string, error)
	}
	Saglik interface {
		Kod(ctx context.Context, adres string) (int, error)
	}
	Isaret interface {
		// Derleme sayfadaki derleme işaretidir (dpl=…); sayfa açılıp işaret bulunamazsa boş.
		// Sayfa başka bir kodla yanıt verirse hata *YanitHatasi'dır, bağlantıdan sonra yanıt gelmezse ErrYanitYok;
		// öbür hatalarda siteye ulaşılamamıştır.
		Derleme(ctx context.Context, adres string) (string, error)
	}
	Iz interface {
		ProductionKonusu(ctx context.Context, urun string) (string, error)
	}
)

// Denetci denetimleri koşar.
type Denetci struct {
	Dokploy Dokploy
	Docker  Docker
	GHCR    GHCR
	Saglik  Saglik
	Isaret  Isaret
	Iz      Iz
	// Goc yalnız veritabanı olan üründe gerekir.
	Goc *GocKaynaklari
	// SaglikAraligi dış sağlık denemeleri arasındaki bekleme (sihirbazlarda birkaç saniye).
	SaglikAraligi time.Duration
}

// Sonuc bir denetim grubunun sonucudur. Gecici: dağıtım henüz bitmemiş (Swarm güncellemesi sürüyor, yeni görevin
// sağlık denetimi başlıyor, Dokploy dağıtımı koşuyor); çağıran bekleyip yeniden dener, kalıcı düşüş saymaz.
type Sonuc struct {
	Satirlar []rapor.Satir
	Gecti    bool
	Gecici   bool
	// DisariYok: geçici sonucun tek nedeni siteye dışarıdan bağlanılamaması; sunucudaki her şey yerinde ve sağlıklı.
	DisariYok bool
	// Kosan yalnız hazırlıkta doludur: yayından önce koşan özet. Yayın tutmazsa geri dönülecek yer budur.
	Kosan string
}

// Bekleten geçici sonucun nedenidir: bekleten ilk satır, varsa kaç tane daha olduğu.
func (s Sonuc) Bekleten() string {
	ilk, n := "", 0
	for _, x := range s.Satirlar {
		if x.Sonuc != rapor.Bekle {
			continue
		}
		if n++; n == 1 {
			ilk = x.Ileti
		}
	}
	if n > 1 {
		return fmt.Sprintf("%s (ve %d neden daha)", ilk, n-1)
	}
	return ilk
}

type toplayici struct {
	adim, urun string
	// canli: ajanın kararı bu denetime bağlı. Bir kaynağın o an okunamaması düşüş değil geçicidir: tek bir ağ
	// kesintisi iyi bir yayını geri aldırmamalı. Çağıran süresi dolana dek yeniden dener.
	canli bool
	// bozukGorev: düzeltme yayınında bilgi olarak yazılan eksik ya da sağlıksız bir görev görüldü.
	bozukGorev bool
	s          Sonuc
}

func (t *toplayici) iyi(ileti string, a ...any) {
	t.s.Satirlar = append(t.s.Satirlar, rapor.Yeni(t.adim, t.urun, rapor.Gecti, fmt.Sprintf(ileti, a...)))
}

func (t *toplayici) kotu(ileti string, a ...any) {
	t.s.Gecti, t.s.DisariYok = false, false
	t.s.Satirlar = append(t.s.Satirlar, rapor.Yeni(t.adim, t.urun, rapor.Kaldi, fmt.Sprintf(ileti, a...)))
}

func (t *toplayici) gecici(ileti string, a ...any) {
	t.s.Gecti, t.s.Gecici = false, true
	t.s.Satirlar = append(t.s.Satirlar, rapor.Yeni(t.adim, t.urun, rapor.Bekle, fmt.Sprintf(ileti, a...)))
}

// ekle başka bir toplayıcının sonucunu katar. yalnizBilgi ise satırları bilgiye çevirir, sonucu değiştirmez.
func (t *toplayici) ekle(s Sonuc, yalnizBilgi bool) {
	for _, x := range s.Satirlar {
		if yalnizBilgi && (x.Sonuc == rapor.Kaldi || x.Sonuc == rapor.Bekle) {
			x.Sonuc = rapor.Bilgi
		}
		t.s.Satirlar = append(t.s.Satirlar, x)
	}
	if !yalnizBilgi {
		t.s.Gecti, t.s.Gecici = t.s.Gecti && s.Gecti, t.s.Gecici || s.Gecici
	}
}

func (t *toplayici) okunamadi(ileti string, a ...any) {
	if t.canli {
		t.gecici(ileti, a...)
		return
	}
	t.kotu(ileti, a...)
}

// baglanilamadi siteye dışarıdan bağlanılamadığını yazar: sitenin yanıtı değildir, geçicidir.
func (t *toplayici) baglanilamadi(ileti string) {
	t.s.DisariYok = t.s.Gecti || t.s.DisariYok
	t.gecici("%s", ileti)
}

func (t *toplayici) bilgi(ileti string, a ...any) {
	t.s.Satirlar = append(t.s.Satirlar, rapor.Yeni(t.adim, t.urun, rapor.Bilgi, fmt.Sprintf(ileti, a...)))
}

// hataSinifi bir okuma hatasının rapora giden kısa adıdır (ayrıntı tam günlükte).
func hataSinifi(err error) string {
	switch {
	case err == nil:
		return "yok"
	case strings.HasPrefix(err.Error(), "docker"):
		return "docker okunamadı"
	case strings.HasPrefix(err.Error(), "Dokploy"):
		return "Dokploy okunamadı"
	case strings.HasPrefix(err.Error(), "GHCR"):
		return "GHCR okunamadı"
	case rePostgres.MatchString(err.Error()):
		return "Postgres " + rePostgres.FindStringSubmatch(err.Error())[1]
	case errors.Is(err, veritabani.ErrSorgu):
		return "0 ya da 1 vermedi"
	case strings.HasPrefix(err.Error(), "Postgres"):
		return "Postgres okunamadı"
	}
	return "okunamadı"
}

// rePostgres veritabani paketinin hata metnindeki SQLSTATE kodudur.
var rePostgres = regexp.MustCompile(`(?:^|: )Postgres: ([0-9A-Z]{5})\b`)

func (d *Denetci) uygulama(ctx context.Context, t *toplayici, u politika.Urun) (dokploy.Uygulama, bool) {
	a, err := d.Dokploy.UygulamaBul(ctx, u.Uygulama)
	if err != nil {
		t.okunamadi("Dokploy uygulaması okunamadı (%s)", hataSinifi(err))
		return dokploy.Uygulama{}, false
	}
	if a.Kaynak != "docker" {
		t.kotu("Dokploy kaynak türü docker değil")
	} else if a.KimlikVar {
		t.kotu("Dokploy kayıt defteri kimliği dolu; GHCR anonim çekilmeli")
	} else {
		t.iyi("Dokploy kaynak docker, kayıt defteri kimliği boş")
	}
	return a, true
}

// acilisDenemesi düzeltme yayınında yeniden başlayan görevin kaç kez daha okunacağıdır (beş saniye arayla bir dakika).
const acilisDenemesi = 12

// aciliyor hiçbir görev sağlıksız değilken en az birinin daha açılmakta olduğunu söyler.
func aciliyor(g []docker.Gorev) bool {
	var acilan bool
	for _, x := range g {
		switch x.Saglik {
		case "healthy", "yok":
		case "starting", docker.KapYok:
			acilan = true
		default:
			return false
		}
	}
	return acilan
}

// gorevler koşan görevlerin tek bir özette ve sağlıklı olduğunu denetler ve o özeti verir. beklenen boşsa özetin hangisi
// olduğuna çağıran bakar. sagliksizOlabilir ise görevlerin eksik ya da sağlıksız olması yalnız bilgidir. Canlı kipte o
// zaman yeniden başlayan görev hemen bozuk sayılmaz, kısa süre yeniden okunur. Dış adresi olmayan üründe tek sağlık kanıtı
// budur: kabın sağlık denetimi de yoksa sağlıklı sayılmaz.
func (d *Denetci) gorevler(ctx context.Context, t *toplayici, u politika.Urun, beklenen string, sagliksizOlabilir bool) string {
	kotu, gecici, okunamadi := t.kotu, t.gecici, t.okunamadi
	if sagliksizOlabilir {
		bozuk := func(ileti string, a ...any) { t.bozukGorev = true; t.bilgi(ileti, a...) }
		kotu, gecici, okunamadi = bozuk, bozuk, bozuk
	}
	g, err := d.Docker.KosanGorevler(ctx, u.Uygulama, u.Imaj)
	for n := 0; n < acilisDenemesi && sagliksizOlabilir && t.canli && err == nil && aciliyor(g); n++ {
		select {
		case <-ctx.Done():
			err = ctx.Err()
		case <-time.After(d.SaglikAraligi):
			g, err = d.Docker.KosanGorevler(ctx, u.Uygulama, u.Imaj)
		}
	}
	if err != nil {
		t.okunamadi("koşan görevler okunamadı (%s)", hataSinifi(err))
		return ""
	}
	// Kabı o an olmayan görev yeniden başlıyordur; özeti farklı ya da okunamayan bir kap ise başka bir imajdır.
	acilan := slices.DeleteFunc(slices.Clone(g), func(x docker.Gorev) bool { return x.Saglik == docker.KapYok })
	oz := docker.Ozetler(acilan)
	tek := ""
	if len(oz) == 1 && oz[0] == acilan[0].Ozet && (beklenen == "" || oz[0] == beklenen) {
		tek = oz[0]
	}
	switch {
	case len(g) == 0:
		kotu("koşan görev yok")
		return ""
	case tek == "" && len(acilan) > 0:
		t.kotu("koşan görevler beklenen özette değil (%d görev, %d farklı özet)", len(g), len(oz))
	case len(acilan) < len(g):
		okunamadi("%d/%d görevin kabı açık değil", len(g)-len(acilan), len(g))
	default:
		t.iyi("%d görev %s özetinde", len(g), rapor.KisaOzet(tek))
	}
	saglikli, basliyor, denetimsiz := 0, 0, 0
	for _, x := range g {
		switch x.Saglik {
		case "yok":
			if u.Saglik == "" {
				denetimsiz++
				continue
			}
			saglikli++
		case "healthy":
			saglikli++
		case "starting":
			basliyor++
		}
	}
	switch {
	case denetimsiz > 0:
		kotu("%d/%d görevin sağlık denetimi yok; ürünün dış adresi de olmadığı için sağlığı bilinmiyor", denetimsiz, len(g))
	case saglikli == len(g):
		t.iyi("%d/%d görev sağlıklı", saglikli, len(g))
	case saglikli+basliyor == len(g):
		gecici("%d/%d görev sağlıklı, %d görevin sağlık denetimi başlıyor", saglikli, len(g), basliyor)
	case saglikli+basliyor == len(acilan):
		// Kapsız görev yukarıda yazıldı.
	default:
		kotu("%d/%d görev sağlıklı", saglikli, len(g))
	}
	return tek
}

// Hazirlik yayından önceki denetimlerdir. golge doğruysa ve terfi zaten olmuşsa (GHCR :production plandaki hedef
// özet: sihirbaz ajandan önce davrandı), yayın öncesi durum artık okunamaz; hazırlık atlanır ve bu bilgi olarak yazılır.
// Canlı kipte (golge yanlış) okunamayan bir kaynak geçicidir (Gecici).
//
// Koşan özet GHCR'daki :production'dan farklı olabilir: önceki yayın terfi etmiş ama sunucuya hiç yazılmamış ya da geri
// alınmıştır. O durumda da yayın çıkabilir (düzeltme ya da geri alma yayını); geri dönülecek yer plandaki değil koşan
// özettir. Yeter ki sunucu kendi içinde tutarlı olsun: bütün görevler tek özette, imaj alanı :production ya da o özet.
//
// Plan düzeltme yayınıysa görevlerin ve sitenin sağlığı yalnız bilgi olarak yazılır. İkisi de sağlıklıysa işaret yanlıştır
// ve hazırlık düşer: otomatik geri dönüşü olmayan bir yayın sağlam bir sitede çıkmamalı.
func (d *Denetci) Hazirlik(ctx context.Context, u politika.Urun, p plan.Urun, golge bool) Sonuc {
	t := &toplayici{adim: "hazirlik", urun: u.Ad, canli: !golge, s: Sonuc{Gecti: true}}
	prod, err := d.GHCR.Ozet(ctx, u.Imaj, "production")
	switch {
	case err != nil:
		t.okunamadi("GHCR :production okunamadı")
	case golge && prod == p.HedefOzet:
		t.bilgi("terfi ajanın hazırlığından önce olmuş; yayın öncesi denetimler okunamadı (sihirbaz önde)")
		return t.s
	case prod != p.OncekiOzet:
		t.kotu("GHCR :production planın yayın öncesi özeti değil (%s); araya yayın girmiş olabilir", rapor.KisaOzet(prod))
	default:
		t.iyi("GHCR :production yayın öncesi özetle aynı (%s)", rapor.KisaOzet(prod))
	}
	a, okundu := d.uygulama(ctx, t, u)
	if s, err := d.Docker.Servis(ctx, u.Uygulama); err != nil {
		t.okunamadi("Swarm servisi okunamadı (%s)", hataSinifi(err))
	} else if !strings.HasPrefix(s.Imaj, u.Imaj+":production") && !strings.HasPrefix(s.Imaj, u.Imaj+"@sha256:") {
		t.kotu("Swarm servisinin imajı bu ürünün değil")
	}
	t.s.Kosan = d.gorevler(ctx, t, u, "", p.Duzeltme)
	if ozet, var_ := strings.CutPrefix(a.Imaj, u.Imaj+"@"); p.Duzeltme && t.s.Gecti && t.s.Kosan == "" {
		// Hiç görev koşmuyor. Yayından önceki özet, Dokploy'un dağıtacağı imajdır.
		if t.s.Kosan = p.OncekiOzet; var_ {
			t.s.Kosan = ozet
		}
	}
	if okundu && t.s.Kosan != "" {
		switch a.Imaj {
		case u.Imaj + ":production", u.Imaj + "@" + t.s.Kosan:
			t.iyi("Dokploy imaj alanı :production ya da koşan özet")
		default:
			t.kotu("Dokploy imaj alanı beklenen değil (ne :production ne koşan özet)")
		}
	}
	switch t.s.Kosan {
	case "", p.OncekiOzet:
	case p.HedefOzet:
		t.bilgi("yayının özeti zaten koşuyor; bu yayında otomatik geri dönüş yok")
	default:
		t.bilgi("koşan özet :production değil: önceki yayın geri alınmış ya da sunucuya yazılmamış; geri dönüş %s özetine", rapor.KisaOzet(t.s.Kosan))
	}
	if p.Duzeltme {
		t.bilgi("düzeltme yayını; otomatik geri dönüş yok")
	}
	if t.canli && t.s.Gecti {
		dis := d.disOnce(ctx, t, u, p)
		switch {
		case !p.Duzeltme || t.bozukGorev:
		case dis.Gecti && u.Saglik == "":
			t.kotu("düzeltme işareti var ama görevler sağlıklı; yayın işaretsiz başlatılmalı")
		case dis.Gecti:
			t.kotu("düzeltme işareti var ama görevler ve site sağlıklı; yayın işaretsiz başlatılmalı")
		case dis.Gecici:
			t.gecici("site sağlığı ölçülemedi; düzeltme yayını yalnız sağlıksız sitede çıkar")
		}
	}
	if u.Goc {
		t.ekle(d.GocOncesi(ctx, u, p, t.adim, golge), false)
	}
	return t.s
}

// YazimOncesi ilk yazımdan hemen önce sitenin dışarıdan sağlıklı olduğunu ve sayfasındaki derleme işaretinin
// okunabildiğini doğrular. Şimdiden tutmuyorsa yayından sonraki aynı denetim de tutmaz ve sağlam bir yayın geri alınırdı.
// Düzeltme yayınında yalnız bilgi yazar. Dış adresi olmayan üründe görevlerin sağlığına yeniden bakılır.
func (d *Denetci) YazimOncesi(ctx context.Context, u politika.Urun, p plan.Urun) Sonuc {
	t := &toplayici{adim: "yazim-oncesi", urun: u.Ad, canli: true, s: Sonuc{Gecti: true}}
	if u.Saglik == "" {
		d.gorevler(ctx, t, u, "", p.Duzeltme)
	}
	d.disOnce(ctx, t, u, p)
	return t.s
}

func (d *Denetci) disOnce(ctx context.Context, t *toplayici, u politika.Urun, p plan.Urun) Sonuc {
	dis := &toplayici{adim: t.adim, urun: t.urun, canli: true, s: Sonuc{Gecti: true}}
	d.disSaglik(ctx, dis, u)
	if dis.s.Gecti {
		d.derlemeIsareti(ctx, dis, u, "")
	}
	t.ekle(dis.s, p.Duzeltme)
	return dis.s
}

// HedefteMi koşan görevlerin hepsinin plandaki hedef özette olup olmadığını ucuzca söyler (gölge kipte sihirbazın
// dağıtımını beklemek için).
func (d *Denetci) HedefteMi(ctx context.Context, u politika.Urun, p plan.Urun) (bool, error) {
	g, err := d.Docker.KosanGorevler(ctx, u.Uygulama, u.Imaj)
	if err != nil {
		return false, err
	}
	return docker.HepsiOzette(g, p.HedefOzet), nil
}

// BaskaOzette koşan görevlerden biri başka bir imajdaysa doğrudur. Kabı o an olmayan görev (yeniden başlıyor) kanıt
// sayılmaz.
func (d *Denetci) BaskaOzette(ctx context.Context, u politika.Urun, ozet string) (bool, error) {
	g, err := d.Docker.KosanGorevler(ctx, u.Uygulama, u.Imaj)
	return slices.ContainsFunc(g, func(x docker.Gorev) bool { return x.Ozet != ozet && x.Saglik != docker.KapYok }), err
}

// Dogrulama dağıtımdan sonraki denetimlerdir. Swarm güncellemesi sürüyorsa, yeni görevin sağlık denetimi başlıyorsa ya
// da Dokploy dağıtımı koşuyorsa sonuç geçicidir (Gecici); o zaman dış sağlığa bakılmaz, çağıran bekler.
//
// Canlı kipte (golge yanlış) sunucuda okunamayan bir kaynak da geçicidir. GHCR ya da GitHub o an okunamazsa yalnız bilgi
// yazılır: ajan ikisini ilk yazımdan önce doğrulamıştır (uygula paketi) ve dışarıdaki bir kesinti sağlıklı bir yayını geri
// aldırmamalı. Okunup farklı çıkarsa düşüştür.
//
// Gölge kipte (yayını sihirbaz yaptı) iki fark var: ürünün production dalındaki iz yalnız bilgidir ve düşmüş bir son
// Dokploy dağıtımı yalnız bilgidir (sihirbaz, koşan özet zaten hedefteyse dağıtım istemez; son Dokploy kaydı eski
// olabilir).
func (d *Denetci) Dogrulama(ctx context.Context, u politika.Urun, p plan.Urun, kosu int64, golge bool) Sonuc {
	t := &toplayici{adim: "dogrulama", urun: u.Ad, canli: !golge, s: Sonuc{Gecti: true}}
	prod, err := d.GHCR.Ozet(ctx, u.Imaj, "production")
	switch {
	case err != nil && golge:
		t.kotu("GHCR :production okunamadı")
	case err != nil:
		t.bilgi("GHCR :production okunamadı; yazımdan önce doğrulanmıştı")
	case prod != p.HedefOzet:
		t.kotu("GHCR :production test edilmiş özet değil (%s)", rapor.KisaOzet(prod))
	default:
		t.iyi("GHCR :production test edilmiş özet (%s)", rapor.KisaOzet(prod))
	}
	d.dagitim(ctx, t, u, p.HedefOzet, "test edilmiş özet", golge, false)
	if u.Goc && !t.s.Gecici {
		t.ekle(d.GocSonrasi(ctx, u, p, golge), false)
	}
	if t.s.Gecici {
		return t.s
	}
	// Canlı kipte sağlığı düşen sitenin sayfasına bakılmaz: asılı site geri dönüşü bir denetim daha bekletirdi.
	if dustu := d.disSaglik(ctx, t, u); golge || !dustu {
		d.derlemeIsareti(ctx, t, u, p.KaynakSHA)
	}
	// En sonda, canlı kipte yalnız gerisi geçtiyse: çağıran yinelerken GitHub'ın kimliksiz okuma sınırı dolmasın.
	iz := fmt.Sprintf("(toplu %d)", kosu)
	if d.Iz != nil && (golge || t.s.Gecti) {
		konu, err := d.Iz.ProductionKonusu(ctx, u.Ad)
		switch {
		case err == nil && strings.Contains(konu, iz):
			t.iyi("production dalının başı bu toplu yayının izini taşıyor")
		case golge:
			t.bilgi("production dalının başı bu toplu yayının izini taşımıyor (yayını sihirbaz yaptı)")
		case err != nil:
			t.bilgi("production dalının başı okunamadı; iz yazımdan önce doğrulanmıştı")
		default:
			t.kotu("production dalının başı bu toplu yayının izini taşımıyor; araya başka yayın girmiş olabilir")
		}
	}
	return t.s
}

// GeriDonusDogrulama, ajan ürünü yayın öncesi özete döndürdükten sonraki denetimlerdir: Dokploy imaj alanı, son
// dağıtım, Swarm güncellemesi, görevlerin özeti ve sağlığı, dış sağlık. GHCR :production'a ve production dalına
// bakılmaz: ikisi de düşen yayını gösterir, onları geri almak ayrı onaylı bir yayındır. Görevler eski özetteyse yeniden
// dağıtım istenmemiştir; o zaman son Dokploy dağıtımı düşen yayınındır ve Swarm kendisi geri dönmüş olabilir.
func (d *Denetci) GeriDonusDogrulama(ctx context.Context, u politika.Urun, p plan.Urun) Sonuc {
	t := &toplayici{adim: "geri-alma", urun: u.Ad, canli: true, s: Sonuc{Gecti: true}}
	d.dagitim(ctx, t, u, p.OncekiOzet, "yayın öncesi özet", false, true)
	if !t.s.Gecici {
		d.disSaglik(ctx, t, u)
	}
	return t.s
}

// dagitim bir dağıtımın sunucudaki sonucudur: imaj alanı, son Dokploy dağıtımı, Swarm güncellemesi, koşan görevler.
func (d *Denetci) dagitim(ctx context.Context, t *toplayici, u politika.Urun, ozet, ozetAdi string, golge, geri bool) {
	if a, ok := d.uygulama(ctx, t, u); ok {
		if a.Imaj == u.Imaj+"@"+ozet {
			t.iyi("Dokploy imaj alanı %s", ozetAdi)
		} else {
			t.kotu("Dokploy imaj alanı %s değil", ozetAdi)
		}
		son, var_, err := d.Dokploy.SonDagitim(ctx, a.ID)
		switch {
		case err != nil:
			t.okunamadi("Dokploy dağıtım kaydı okunamadı (%s)", hataSinifi(err))
		case var_ && son.Durum == "running":
			t.gecici("son Dokploy dağıtımı sürüyor")
		case var_ && son.Durum == "done":
			t.iyi("son Dokploy dağıtımı bitti")
		case golge && !var_:
			t.bilgi("Dokploy'da dağıtım kaydı yok; görevler hedefte (yayını sihirbaz yaptı)")
		case golge:
			t.bilgi("son Dokploy dağıtımı düşmüş; görevler hedefte (yayını sihirbaz yaptı)")
		case geri:
			t.bilgi("son Dokploy dağıtımı düşen yayının; koşan görevlere bakılır")
		case !var_:
			t.kotu("Dokploy'da dağıtım kaydı yok")
		default:
			t.kotu("son Dokploy dağıtımı düşmüş")
		}
	}
	if s, err := d.Docker.Servis(ctx, u.Uygulama); err != nil {
		t.okunamadi("Swarm servisi okunamadı (%s)", hataSinifi(err))
	} else if s.Guncelleme == "updating" {
		t.gecici("Swarm güncellemesi sürüyor")
	} else if s.Guncelleme != "" && s.Guncelleme != "completed" && (!geri || s.Guncelleme != "rollback_completed") {
		t.kotu("Swarm güncellemesi tamam değil (%s)", swarmDurumu(s.Guncelleme))
	} else {
		t.iyi("Swarm güncellemesi tamam")
	}
	d.gorevler(ctx, t, u, ozet, false)
}

// swarmDurumu Swarm güncelleme durumunu bilinen adlarla sınırlar.
func swarmDurumu(s string) string {
	switch s {
	case "updating", "paused", "rollback_started", "rollback_paused", "rollback_completed":
		return s
	}
	return "bilinmeyen"
}

// disSaglik dış sağlık adresini üç kez art arda dener (bir düşüş sayacı sıfırlar; en çok dokuz deneme). Canlı kipte
// bağlantının kurulamaması sitenin yanıtı değildir: sonuç geçicidir, çağıran süresi dolana dek yineler. Bağlantı kurulup
// yanıt gelmemesi ise yanlış bir kod gibi sitenin arızasıdır. Denetim düştüyse dustu doğrudur, bağlanılamaması düşüş
// değildir. Ürünün dış adresi yoksa bakılmadığı yazılır; sağlığın kanıtı görevlerdir, çağıran onlara ayrıca bakar.
func (d *Denetci) disSaglik(ctx context.Context, t *toplayici, u politika.Urun) (dustu bool) {
	if u.Saglik == "" {
		t.bilgi("ürünün dış adresi yok: dış sağlık denetlenmedi, görevlerin kendi sağlık denetimine bakılır")
		return false
	}
	if d.Saglik == nil {
		t.kotu("dış sağlık denetçisi yok")
		return true
	}
	ardisik, son := 0, ""
	for deneme := 0; deneme < 9 && ardisik < 3; deneme++ {
		if deneme > 0 && d.SaglikAraligi > 0 {
			select {
			case <-ctx.Done():
				t.kotu("dış sağlık yarıda kaldı")
				return true
			case <-time.After(d.SaglikAraligi):
			}
		}
		kod, err := d.Saglik.Kod(ctx, u.Saglik)
		if son = strconv.Itoa(kod); err != nil {
			son = "yanıt yok"
		}
		switch {
		case err == nil && kod == u.SaglikKod:
			ardisik++
		case err != nil && t.canli && !errors.Is(err, ErrYanitYok):
			t.baglanilamadi("dış sağlık adresine bağlanılamadı")
			return false
		default:
			ardisik = 0
		}
	}
	if ardisik < 3 {
		t.kotu("dış sağlık art arda 3 kez %d vermedi (son: %s)", u.SaglikKod, son)
		return true
	}
	t.iyi("dış sağlık 3/3 (%d)", u.SaglikKod)
	return false
}

// derlemeIsareti ön yüzün dışarıya plandaki kaynak commit'ten derlenmiş sayfayı verdiğini doğrular: iki kez art arda,
// en çok dokuz deneme (start-first dağıtımda eski görev birkaç saniye daha yanıt verebilir). Yayın öncesi derlemenin
// commit'i planda olmadığı için geri dönüşte bakılmaz. kaynak boşsa (yayından önce) herhangi bir işaret yeter. Canlı kipte
// siteye bağlanılamaması geçicidir, yanlış yanıt ya da bağlantıdan sonra gelmeyen yanıt düşüştür.
func (d *Denetci) derlemeIsareti(ctx context.Context, t *toplayici, u politika.Urun, kaynak string) {
	if u.Isaretli == "" {
		return
	}
	if d.Isaret == nil {
		t.kotu("derleme işareti denetçisi yok")
		return
	}
	ardisik, neden := 0, ""
	for deneme := 0; deneme < 9 && ardisik < 2; deneme++ {
		if deneme > 0 && d.SaglikAraligi > 0 {
			select {
			case <-ctx.Done():
				t.kotu("derleme işareti denetimi yarıda kaldı")
				return
			case <-time.After(d.SaglikAraligi):
			}
		}
		isaret, err := d.Isaret.Derleme(ctx, u.Isaretli)
		if err == nil && isaret != "" && (kaynak == "" || isaret == kaynak) {
			ardisik++
			continue
		}
		ardisik = 0
		var yanit *YanitHatasi
		if err != nil && !errors.As(err, &yanit) && !errors.Is(err, ErrYanitYok) && t.canli {
			t.baglanilamadi("sayfaya bağlanılamadı")
			return
		}
		switch {
		case err != nil:
			neden = "sayfa açılmadı"
		case isaret == "":
			neden = "sayfada işaret yok"
		default:
			neden = "sayfa başka bir derlemenin"
		}
	}
	if ardisik >= 2 && kaynak == "" {
		t.iyi("sayfadaki derleme işareti okunuyor")
	} else if ardisik >= 2 {
		t.iyi("sayfadaki derleme işareti yayının kaynağı (%s)", rapor.KisaOzet(kaynak))
	} else {
		t.kotu("sayfadaki derleme işareti beklenen değil: %s", neden)
	}
}

// HTTPSaglik dış sağlık adresini ve ön yüzün sayfasını GET ile dener; yönlendirme izlenmez.
type HTTPSaglik struct{ HTTP *http.Client }

// ErrYanitYok siteye bağlanıldığını ama yanıtın gelmediğini (ya da yarıda kaldığını) söyler.
var ErrYanitYok = errors.New("bağlantı kuruldu, yanıt gelmedi")

// Kod adresin HTTP kodudur.
func (h HTTPSaglik) Kod(ctx context.Context, adres string) (int, error) {
	res, err := h.al(ctx, adres)
	if err != nil {
		return 0, err
	}
	res.Body.Close()
	return res.StatusCode, nil
}

// YanitHatasi sayfanın beklenmeyen bir HTTP koduyla yanıt vermesidir.
type YanitHatasi struct{ Kod int }

func (h *YanitHatasi) Error() string { return fmt.Sprintf("sayfa HTTP %d", h.Kod) }

var reDerleme = regexp.MustCompile(`dpl=([0-9a-zA-Z_-]+)`)

// Derleme sayfadaki ilk derleme işaretidir. Yalnız ilk 1 MiB okunur.
func (h HTTPSaglik) Derleme(ctx context.Context, adres string) (string, error) {
	res, err := h.al(ctx, adres)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", &YanitHatasi{res.StatusCode}
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return "", cmp.Or(ctx.Err(), ErrYanitYok)
	}
	if m := reDerleme.FindSubmatch(b); m != nil {
		return string(m[1]), nil
	}
	return "", nil
}

func (h HTTPSaglik) al(ctx context.Context, adres string) (*http.Response, error) {
	c := h.HTTP
	if c == nil {
		c = &http.Client{Timeout: 15 * time.Second}
	}
	k := *c
	k.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var baglandi atomic.Bool
	izle := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { baglandi.Store(true) }}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, izle), http.MethodGet, adres, nil)
	if err != nil {
		return nil, err
	}
	req.Close = true // Her deneme yeni bağlantı kurar. Eski bir bağlantı ağ kesintisini yanıtsız site gibi gösterirdi.
	res, err := k.Do(req)
	if err != nil && baglandi.Load() {
		return nil, cmp.Or(ctx.Err(), ErrYanitYok)
	}
	return res, err
}

// Donus yayın tutmadığında önceki imaj için verilen karardır. Rapor satırları (GeriAlma) ve sunucudaki geri-alma.txt
// (GeriAlmaKomutlari) aynı karardan yazılır.
type Donus int

const (
	// DonusBelirsiz: ajan yarım yayın işaretini okuyamadı, yayını nerede bıraktığını bilmiyor.
	DonusBelirsiz Donus = iota
	// DonusVar: önceki imaja dönülür.
	DonusVar
	// DonusAyniOzet, DonusDuzeltme ve DonusUlasilmaz: önceki imaja dönülmez.
	DonusAyniOzet
	DonusDuzeltme
	DonusUlasilmaz
	// DonusGoc: göç işi tutmadı, yeni imaj hiç dağıtılmadı; önceki imaj zaten koşuyor.
	DonusGoc
	// DonusAraya: göç işinden sonra ürün ajanın bıraktığı gibi değildi ya da okunamadı. Ajan yeni imajı dağıtmadı.
	DonusAraya
	// DonusBaskaAlan: yazım sürerken imaj alanını başkası değiştirdi. Ajan ne ileri ne geri gitti.
	DonusBaskaAlan
)

func (d Donus) String() string {
	switch d {
	case DonusVar:
		return "önceki imaja dönülür"
	case DonusAyniOzet:
		return "yayından önce de aynı özet koşuyordu; dönülecek başka bir özet yok"
	case DonusDuzeltme:
		return "düzeltme yayını; site yayından önce de sağlıksızdı, eski imaja dönmek onu düzeltmez"
	case DonusUlasilmaz:
		return "görevler sağlıklı ama siteye dışarıdan bağlanılamıyor; eski imaj da aynı kesintinin arkasında kalırdı"
	case DonusGoc:
		return "göç işi tamamlanmadı; yeni imaj dağıtılmadı, önceki imaj koşuyor"
	case DonusAraya:
		return "göç işi sürerken araya başka bir yayın girmiş, önceki imaj sağlığını yitirmiş ya da ürün okunamadı; ajan dağıtmadı"
	case DonusBaskaAlan:
		return "imaj alanını başka bir yayın değiştirmiş; ajan üstüne yazmadı"
	}
	return "ajan yayını nerede bıraktığını okuyamadı"
}

// DonusKarari yeni imaj tutmadığında planın izin verdiği dönüştür.
func DonusKarari(p plan.Urun) Donus {
	switch {
	case p.OncekiOzet == p.HedefOzet:
		return DonusAyniOzet
	case p.Duzeltme:
		return DonusDuzeltme
	}
	return DonusVar
}

// GeriAlma, doğrulama düşerse ne yapılacağıdır. Şema yayından önceki haldeyse ajan kendisi önceki özete döner (imaj alanı +
// dağıtım + doğrulama). Göç taşıyan yayında durur ve adımları yazar: göç yarıda kalmışsa önceki imaj da açılmaz, hangi
// adımın gerektiğine veritabanına bakan bir kişi karar verir. Göçler hiçbir durumda geri alınmaz: her göç bir önceki imajı
// çalışır bırakmak zorundadır ve önceki imaj kendisinden yeni şemayla açılır.
//
// Göçü ayrı işte uygulanan üründe göçler dağıtımdan önce bitmiş ve doğrulanmıştır, uygulama şemaya dokunamaz: kayıt hâlâ
// temiz ve hedefteyse, yayının göçleri yalnız genişletiyorsa (hiçbiri kilit kurallarından muaf değil) ve önceki imajın yeni
// şemayla açıldığı doğrulanmışsa ajan o yayında da kendisi döner.
//
// kayit, veritabanı olan üründe dönüşten hemen önce okunan göç kaydıdır; nil okunmadı demektir. Planda göç olmaması yetmez:
// önceki bir yayının yarıda kalmış göçünü de yeni imaj başlatmış olabilir.
func GeriAlma(u politika.Urun, p plan.Urun, kayit *veritabani.GocKaydi) (otomatik bool, satirlar []rapor.Satir) {
	satir := func(ileti string, a ...any) {
		satirlar = append(satirlar, rapor.Yeni("geri-alma", u.Ad, rapor.Bilgi, fmt.Sprintf(ileti, a...)))
	}
	semaAyni := !u.Goc || p.Gocler != nil && !p.Gocler.Var() && kayit != nil && kayit.Temiz() && p.Gocler.Tamam(kayit.Surum, kayit.Uygulanan)
	donus := DonusKarari(p)
	switch {
	case donus != DonusVar:
		satir("elle: %s", donus)
	case genisledi(u, p, kayit):
		satir("otomatik: göçler uygulanmış kalır; imaj alanı yayın öncesi özete (%s), dağıtım, doğrulama", rapor.KisaOzet(p.OncekiOzet))
		return true, satirlar
	case semaAyni:
		satir("otomatik: imaj alanı yayın öncesi özete (%s), dağıtım, doğrulama", rapor.KisaOzet(p.OncekiOzet))
		return true, satirlar
	case p.Gocler.Var():
		satir("elle: yayın veritabanı göçü taşıyor, ajan kendiliğinden geri dönmez; adımlar sırayla:")
	default:
		satir("elle: yayın göç taşımıyor ama göç kaydı okunamadı ya da beklenen sürümde ve temiz değil; adımlar sırayla:")
	}
	if !semaAyni {
		satir("göç kaydı (%s) son okumada: %s", kayitTablosu(u), gocOzeti(kayit))
		if u.Veritabani.Kayit.SatirBasina() {
			satir("önce göç kaydına bakılır: düşen göç kayda yazılmaz, onarım istemez; yarım kalan indeks önceki imaja dönülmeden düşürülmez")
			if u.Veritabani.Duzen != politika.GocAyriIs {
				satir("adımlar aynı gün, gece sır yenilemesinden önce biter: yenileme servisi yeniden başlatır, düşen göç yeniden denenir")
			}
		} else {
			satir("önce göç kaydına bakılır; dirty ise hiçbir imaj açılmaz, kayıt ürün deposundaki göç belgesine göre onarılır")
			satir("onarım aynı gün, gece sır yenilemesinden önce biter: yenileme servisi yeniden başlatır, dirty kayıtla açılmaz")
		}
	}
	if donus == DonusVar {
		satir("sonra Dokploy'da %s imaj alanı yayın öncesi özete (%s) yazılır, kaydedilir ve dağıtılır", u.Ad, rapor.KisaOzet(p.OncekiOzet))
		satir("imaj alanına production etiketi yazılmaz: o etiket artık yeni imajı gösterir")
		satir("göçler geri alınmaz, down koşulmaz, yedekten dönülmez")
		if p.Gocler != nil && p.Gocler.OncekiAcilir {
			satir("önceki imaj yeni şemayla açılır (yayından önce kaynağından doğrulandı)")
		} else {
			satir("önceki imajın yeni şemayla açılıp açılmadığı doğrulanmadı: dönmeden önce ürün deposundaki göç belgesine bakılır")
		}
		satir("ürün düzelince production dalı için toplu yayın geri_al ile çalıştırılır")
	}
	return false, satirlar
}

// genisledi göçü ayrı işte uygulanan üründe veritabanının önceki imajı da taşıdığını söyler.
func genisledi(u politika.Urun, p plan.Urun, kayit *veritabani.GocKaydi) bool {
	return u.Veritabani.Duzen == politika.GocAyriIs && p.Gocler.Var() && p.Gocler.OncekiAcilir &&
		kayit != nil && kayit.Temiz() && p.Gocler.Tamam(kayit.Surum, kayit.Uygulanan) &&
		!slices.ContainsFunc(p.Gocler.Liste(), func(x plan.Goc) bool { return x.Agir })
}

// GocDurdu göç işi tutmayan yayının raporundaki adımlardır: dağıtım yapılmadığı için dönülecek bir şey yoktur.
func GocDurdu(u politika.Urun, kayit *veritabani.GocKaydi) (satirlar []rapor.Satir) {
	satir := func(ileti string, a ...any) {
		satirlar = append(satirlar, rapor.Yeni("geri-alma", u.Ad, rapor.Bilgi, fmt.Sprintf(ileti, a...)))
	}
	satir("elle: %s", DonusGoc)
	satir("göç kaydı (%s) son okumada: %s", kayitTablosu(u), gocOzeti(kayit))
	if u.Veritabani.Kayit.SatirBasina() {
		satir("düşen göç kayda yazılmaz, onarım istemez; yarım kalan indeks varsa nedeni anlaşılmadan düşürülmez")
	} else {
		satir("dirty ise kayıt ürün deposundaki göç belgesine göre onarılır; onarım aynı gün, gece sır yenilemesinden önce biter")
	}
	satir("Dokploy imaj alanı yayın öncesi özette kalır, dağıtım istenmez; göçler geri alınmaz, down koşulmaz")
	return satirlar
}

// kayitTablosu göç kayıt tablosunun rapora girebilen adıdır: uzun ad, rapora yazılmayan bir değerle karışabilir.
func kayitTablosu(u politika.Urun) string {
	if ad := u.Veritabani.GocTablosu; rapor.Temiz(ad) == nil {
		return ad
	}
	return "ürünün kendi tablosu"
}

// ArayaGirdi araya başka bir yayının girdiği (ya da göç işinden sonra ajanın ürünü okuyamadığı) yayının raporundaki
// adımlardır: neyin koştuğunu o yayını yapan bilir.
func ArayaGirdi(u politika.Urun, d Donus) (satirlar []rapor.Satir) {
	satir := func(ileti string) {
		satirlar = append(satirlar, rapor.Yeni("geri-alma", u.Ad, rapor.Bilgi, ileti))
	}
	satir(fmt.Sprintf("elle: %s", d))
	satir("ajan başkasının yazdığı imaj alanının üstüne yazmadı; o yayını yapan bitirir ya da alanı yayın öncesi özete döndürür")
	if u.Goc {
		satir("göçler geri alınmaz, down koşulmaz")
	}
	satir("toplu yayın gerekiyorsa sonra baştan çalıştırılır")
	return satirlar
}

// GitHubIz ürün deposunun production dalının başındaki commit'in konusunu GitHub'dan kimliksiz okur (ürün depoları
// herkese açık; ajanın App'i ürün depolarını göremez). GitHub kimliksiz okumayı adres başına saatte 60 istekle sınırlar ve
// sunucunun adresi başka işlerle ortaktır. Bu yüzden öbür denetimler geçmeden okunmaz. Sınır dolduysa ilk yazımdan önce
// beklenir, yazım başladıktan sonra yalnız bilgi yazılır.
type GitHubIz struct {
	Taban string
	HTTP  *http.Client
}

// ProductionKonusu commit iletisinin ilk satırıdır.
func (g GitHubIz) ProductionKonusu(ctx context.Context, urun string) (string, error) {
	taban := g.Taban
	if taban == "" {
		taban = "https://api.github.com"
	}
	c := g.HTTP
	if c == nil {
		c = &http.Client{Timeout: 15 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, taban+"/repos/"+politika.Sahip+"/"+urun+"/commits/production", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "skylab-deployer")
	res, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub production commit'i: HTTP %d", res.StatusCode)
	}
	var v struct {
		Commit struct {
			Message string `json:"message"`
		} `json:"commit"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&v); err != nil {
		return "", errors.New("GitHub production commit'i çözülemedi")
	}
	konu, _, _ := strings.Cut(v.Commit.Message, "\n")
	return konu, nil
}

// SaglikDenetimi sonra denetimi için sağlığı tek başına koşar: dış adres, o yoksa koşan görevler. Görevler o an okunamıyorsa
// ya da yeniden başlıyorsa sonuç geçicidir. Hangi özetin koştuğuna "kosan-ozet" denetimi bakar.
func (d *Denetci) SaglikDenetimi(ctx context.Context, u politika.Urun) Sonuc {
	t := &toplayici{adim: "sonra", urun: u.Ad, s: Sonuc{Gecti: true}}
	if u.Saglik == "" {
		t.canli = true
		d.gorevler(ctx, t, u, "", false)
	}
	d.disSaglik(ctx, t, u)
	return t.s
}
