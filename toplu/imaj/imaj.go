// Package imaj, bir ürünün test edilen imajının dizin özetini ve terfi kanıtını
// okur. İş akışı başlatmaz, etiket yazmaz.
package imaj

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/skylab-kulubu/skylab-infra/toplu/kapi"
	"github.com/skylab-kulubu/skylab-infra/toplu/urun"
)

const (
	checksYolu = ".github/workflows/checks.yml"
	ghcrYolu   = ".github/workflows/ghcr.yml"
	gocYolu    = ".github/workflows/goc.yml"
)

var (
	tamSHA     = regexp.MustCompile("^[0-9a-f]{40}$")
	dizinOzeti = regexp.MustCompile("^sha256:[0-9a-f]{64}$")

	// ErrCI yalnız henüz yeşil olmayan main koşusu için döner. Okuma ya
	// da kanıt hatasında sessizce daha eski bir commit seçilmemeli.
	ErrCI = errors.New("main denetimleri henüz başarılı değil")
	// ErrKosuYok yalnız okunabilen listede terfi koşusu bulunamadığında döner.
	ErrKosuYok = errors.New("production için GHCR koşusu yok")
	// ErrHenuz terfinin daha bitmediğini ya da o an okunamadığını söyler. Çağıran bekleyip yeniden sorabilir.
	ErrHenuz = errors.New("terfi henüz doğrulanamadı")
)

// DisKaynak, GitHub Actions dışındaki salt okur denetimlerdir.
type DisKaynak interface {
	Ozet(ctx context.Context, imaj, etiket string) (string, error)
	Dogrula(ctx context.Context, kaynakSHA, ozet string) error
	Saglik(ctx context.Context, adres string) (int, error)
	// Derleme sayfanın hangi commit'ten derlendiğidir. Next.js bunu dosya adreslerine yazar (dpl=<commit>).
	Derleme(ctx context.Context, adres string) (string, error)
}

// Okuyucu, ürün deposunun tam SHA ile aranan push koşularını getirir.
// İşler aynı koşuda o adın son çalışmasıdır. Yalnız kanıt işi tekrar
// çalıştırıldığında sandbox sonucunu önceki deneme sağlayabilir.
type Okuyucu interface {
	DisKaynak
	Kosular(ctx context.Context, sha string) ([]Kosu, error)
}

type Kosu struct {
	ID     int64  `json:"id"`
	Numara int64  `json:"run_number"`
	Deneme int64  `json:"run_attempt"`
	Ad     string `json:"name"`
	Yol    string `json:"path"`
	Olay   string `json:"event"`
	Dal    string `json:"head_branch"`
	SHA    string `json:"head_sha"`
	Durum  string `json:"status"`
	Sonuc  string `json:"conclusion"`
	Isler  []Is   `json:"-"`
}

type Is struct {
	Ad      string `json:"name"`
	Sonuc   string `json:"conclusion"`
	Adimlar []Adim `json:"steps"`
}

type Adim struct {
	Ad    string `json:"name"`
	Sonuc string `json:"conclusion"`
}

type Sonuc struct {
	HedefOzet, OncekiOzet string
	SandboxSorunu         string // Yalnız geri almada dolabilir.
	GocKosusu             int64  // Göçlü ürünün kaynağının göç denetimi koşusu, geri almada 0.
}

// GecerliDurum bilinmeyen bir sonucu bekleyen ya da başarısız koşudan
// ayırır. Böylece bozuk kayıt yüzünden önceki bir aday seçilmez.
func (k Kosu) GecerliDurum() bool {
	if k.Durum == "completed" {
		return slices.Contains([]string{"action_required", "cancelled", "failure", "neutral", "skipped",
			"stale", "startup_failure", "success", "timed_out"}, k.Sonuc)
	}
	return k.Sonuc == "" && slices.Contains([]string{"requested", "waiting", "queued", "pending", "in_progress"}, k.Durum)
}

// GerekliIsler u ürününün main koşusunda ayrı ayrı doğrulanacak işlerdir.
func (k Kosu) GerekliIsler(u urun.Urun) []string {
	switch {
	case k.Dal == "main" && k.Ad == "Checks" && k.Yol == checksYolu:
		return []string{u.Gate}
	case k.Dal == "main" && k.Ad == "GHCR" && k.Yol == ghcrYolu:
		return []string{"imaj / kanit", "imaj / sandbox"}
	case u.Goc != nil && k.Dal == "main" && k.Ad == "Migrations" && k.Yol == gocYolu:
		return []string{u.Goc.Is}
	default:
		return nil
	}
}

func isKapisi(ad string) kapi.Kapi {
	switch ad {
	case "imaj / kanit":
		return kapi.Imza
	case "imaj / sandbox":
		return kapi.Sandbox
	default:
		return kapi.Test
	}
}

func gecerliSHA(s string) bool {
	return tamSHA.MatchString(s) && s != "0000000000000000000000000000000000000000"
}

// Denetle önce kaynağın main denetimlerini okur. Ortak terfi akışı
// checks.yml içindeki checks işini main push'unda arar. Aynı ağaca ait
// yeşil bir PR tek başına yeterli değildir. Yeni test tetiklenmez.
//
// ileri, main'e kaynaktan sonra giren commit'lerdir. Sandbox kaynağı ya da
// bunlardan birini çalıştırmalı. Eski kopya da sağlıklı yanıt verebilir.
//
// geriAl ise sandbox'ın şu anki hali yalnız bilgidir. Main'deki bozuk bir
// commit sandbox'ı düşürdüğünde eski kaynağa dönmek kapanmamalı.
func Denetle(ctx context.Context, o Okuyucu, u urun.Urun, kaynakSHA string, geriAl bool, ileri ...string) (Sonuc, error) {
	if !gecerliSHA(kaynakSHA) {
		return Sonuc{}, errors.New("kaynak tam SHA olmalı")
	}
	kosular, err := o.Kosular(ctx, kaynakSHA)
	if err != nil {
		k := kapi.Bul(err)
		if k == 0 {
			k = kapi.Test
		}
		return Sonuc{}, k.Hata(errors.New("main koşuları okunamadı"))
	}
	checks, err := sonKosu(kosular, kaynakSHA, "main", "Checks", checksYolu)
	if err != nil {
		return Sonuc{}, kapi.Test.Hata(err)
	}
	ghcr, err := sonKosu(kosular, kaynakSHA, "main", "GHCR", ghcrYolu)
	if err != nil {
		return Sonuc{}, kapi.Imaj.Hata(err)
	}
	for _, k := range []Kosu{checks, ghcr} {
		for _, ad := range k.GerekliIsler(u) {
			if !basariliIs(k, ad) {
				return Sonuc{}, isKapisi(ad).Hata(fmt.Errorf("main koşusunda %s işi doğrulanamadı", ad))
			}
		}
	}
	var gocKosusu int64
	if u.Goc != nil && !geriAl { // Geri alma göç uygulamaz. Eski kaynağın raporu silinmiş olabilir.
		if gocKosusu, err = GocKosusu(kosular, u, kaynakSHA); err != nil {
			return Sonuc{}, kapi.Goc.Hata(err)
		}
	}
	hedef, err := ozetOku(ctx, o, u, "sha-"+kaynakSHA[:7])
	if err != nil {
		return Sonuc{}, kapi.Imaj.Hata(err)
	}
	if err := o.Dogrula(ctx, kaynakSHA, hedef); err != nil {
		return Sonuc{}, kapi.Imza.Hata(errors.New("aday imajın imzası veya kaynağı doğrulanamadı"))
	}
	sorun := sandboxSorunu(ctx, o, u, kaynakSHA, ileri)
	if sorun != "" && !geriAl {
		return Sonuc{}, kapi.Sandbox.Hata(errors.New(u.Ad + " sandbox " + sorun))
	}
	onceki, err := ozetOku(ctx, o, u, "production")
	if err != nil {
		return Sonuc{}, kapi.Imaj.Hata(err)
	}
	return Sonuc{HedefOzet: hedef, OncekiOzet: onceki, SandboxSorunu: sorun, GocKosusu: gocKosusu}, nil
}

// GocKosusu main commit'inin başarılı göç denetimi koşusunu bulur.
func GocKosusu(kosular []Kosu, u urun.Urun, sha string) (int64, error) {
	k, err := sonKosu(kosular, sha, "main", "Migrations", gocYolu)
	if err == nil && (u.Goc == nil || !basariliIs(k, u.Goc.Is)) {
		err = errors.New("main koşusunda göç denetimi doğrulanamadı")
	}
	if err != nil {
		return 0, kapi.Acik("Kaynağın göç denetimi (Migrations koşusu) yeşil değil. Sürüyorsa bitmesi beklenir, kırmızıysa koşunun özetindeki hata düzeltilir.", err)
	}
	return k.ID, nil
}

func sandboxSorunu(ctx context.Context, o Okuyucu, u urun.Urun, kaynakSHA string, ileri []string) string {
	if kod, err := o.Saglik(ctx, u.SandboxSaglik); err != nil || kod != u.SandboxKod {
		return "sağlık denetimi geçmedi"
	}
	if u.SandboxSayfa == "" {
		return ""
	}
	if kosan, err := o.Derleme(ctx, u.SandboxSayfa); err != nil || kosan != kaynakSHA && !slices.Contains(ileri, kosan) {
		return "kaynağı ya da main'de ondan sonrasını çalıştırmıyor"
	}
	return ""
}

// sonKosu aynı iş akışının en son koşusunu ve o koşunun son denemesini
// seçer. Son deneme kırmızıysa eski yeşil sonuç kabul edilmez.
func sonKosu(kosular []Kosu, sha, dal, ad, yol string) (Kosu, error) {
	var son Kosu
	for _, k := range kosular {
		if k.Ad == "" || k.Yol == "" || k.SHA != sha || k.Olay != "push" || k.ID <= 0 || k.Numara <= 0 || k.Deneme <= 0 {
			return Kosu{}, errors.New("koşu listesinde eksik veya uyuşmayan kayıt var")
		}
		if !k.GecerliDurum() {
			return Kosu{}, errors.New("koşunun durumu veya sonucu geçersiz")
		}
		if k.Ad != ad && k.Yol != yol {
			continue
		}
		if k.Ad != ad || k.Yol != yol || k.Dal != dal {
			return Kosu{}, fmt.Errorf("%s koşusunun kimliği uyuşmuyor", ad)
		}
		if k.Numara == son.Numara && (k.ID != son.ID || k.Deneme == son.Deneme) {
			return Kosu{}, fmt.Errorf("%s koşusu birden fazla kayıtta görünüyor", ad)
		}
		if k.Numara > son.Numara || (k.Numara == son.Numara && k.Deneme > son.Deneme) {
			son = k
		}
	}
	if son.ID == 0 && dal == "production" {
		return Kosu{}, ErrKosuYok
	}
	if son.Durum != "completed" || son.Sonuc != "success" {
		if dal == "main" {
			return Kosu{}, fmt.Errorf("%w (%s)", ErrCI, ad)
		}
		if son.Durum != "completed" {
			return Kosu{}, fmt.Errorf("%w: production imaj koşusu sürüyor", ErrHenuz)
		}
		return Kosu{}, errors.New("production imaj koşusu başarıyla tamamlanmadı")
	}
	return son, nil
}

func basariliIs(k Kosu, ad string) bool {
	bulundu := false
	for _, is := range k.Isler {
		if is.Ad == ad {
			if bulundu || is.Sonuc != "success" {
				return false
			}
			bulundu = true
		}
	}
	return bulundu
}

func ozetOku(ctx context.Context, o Okuyucu, u urun.Urun, etiket string) (string, error) {
	ozet, err := o.Ozet(ctx, u.Imaj(), etiket)
	if err != nil || !dizinOzeti.MatchString(ozet) {
		return "", fmt.Errorf("GHCR %s etiketinin dizin özeti okunamadı", etiket)
	}
	return ozet, nil
}

func adayiKarsilastir(ctx context.Context, o Okuyucu, u urun.Urun, kaynakSHA, hedefOzet string) error {
	if !gecerliSHA(kaynakSHA) || !dizinOzeti.MatchString(hedefOzet) {
		return errors.New("adayın kaynak SHA veya özet biçimi geçersiz")
	}
	ozet, err := ozetOku(ctx, o, u, "sha-"+kaynakSHA[:7])
	if err != nil {
		return fmt.Errorf("%w: %w", ErrHenuz, err)
	}
	if ozet != hedefOzet {
		return errors.New("adayın özeti onaylanan plandan farklı")
	}
	return nil
}

// TerfiOncesi onaylı özeti kaynak etiketiyle karşılaştırır, imzayı ve
// imajın tam kaynak commit'ini terfiden hemen önce yeniden doğrular.
func TerfiOncesi(ctx context.Context, o Okuyucu, u urun.Urun, kaynakSHA, hedefOzet string) error {
	if err := adayiKarsilastir(ctx, o, u, kaynakSHA, hedefOzet); err != nil {
		return err
	}
	if err := o.Dogrula(ctx, kaynakSHA, hedefOzet); err != nil {
		return errors.New("terfi öncesi imaj kanıtı doğrulanamadı")
	}
	return nil
}

// Terfi yalnız tamamlanmış bir terfinin kanıtını okur. Koşu yoksa ya
// da yeniden derleme yapıldıysa etiketi doğru görünse de kabul etmez.
// ErrKosuYok ve ErrHenuz dışındaki hatalar kesindir, beklemek sonucu değiştirmez.
func Terfi(ctx context.Context, o Okuyucu, u urun.Urun, kaynakSHA, productionSHA, hedefOzet string) error {
	if !gecerliSHA(productionSHA) {
		return errors.New("production tam SHA olmalı")
	}
	if err := adayiKarsilastir(ctx, o, u, kaynakSHA, hedefOzet); err != nil {
		return err
	}
	kosular, err := o.Kosular(ctx, productionSHA)
	if err != nil {
		return fmt.Errorf("%w: production imaj koşusu okunamadı", ErrHenuz)
	}
	k, err := sonKosu(kosular, productionSHA, "production", "GHCR", ghcrYolu)
	if err != nil {
		return err
	}
	if !terfiEdildi(k) {
		return errors.New("kanıt doğrulaması, terfi veya derlemenin atlandığı doğrulanamadı")
	}
	ozet, err := ozetOku(ctx, o, u, "production")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrHenuz, err)
	}
	if ozet != hedefOzet {
		return fmt.Errorf("%w: production etiketi onaylı imajı göstermiyor", ErrHenuz)
	}
	return nil
}

func terfiEdildi(k Kosu) bool {
	const terfi = "imaj / terfi"
	if !basariliIs(k, terfi) {
		return false
	}
	var atlandi, kanit, yayin bool
	for _, is := range k.Isler {
		if strings.Contains(strings.ToLower(is.Ad), "derle") {
			// Matris açılmadan atlanırsa platform eki olmayabilir.
			derleme := is.Ad == "imaj / derle" || strings.HasPrefix(is.Ad, "imaj / derle (")
			if !derleme || is.Sonuc != "skipped" {
				return false
			}
			atlandi = true
		}
		for _, a := range is.Adimlar {
			switch a.Ad {
			case "Derle":
				if a.Sonuc != "skipped" {
					return false
				}
			case "Test edilmiş imajın kanıtını doğrula (attestation)":
				if is.Ad != terfi || kanit || a.Sonuc != "success" {
					return false
				}
				kanit = true
			case "Test edilmiş imajı terfi ettir (yeniden derleme yok)":
				if is.Ad != terfi || !kanit || yayin || a.Sonuc != "success" {
					return false
				}
				yayin = true
			}
		}
	}
	return atlandi && yayin
}
