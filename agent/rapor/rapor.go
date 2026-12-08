// Package rapor, yayın ajanının sonucu nasıl bildirdiğidir. Platform deposu herkese açık olduğu için GitHub'a (dağıtım
// durumu, check run özeti) yalnız izinli biçimdeki kısa satırlar gider: adım, ürün, sonuç ve sabit bir ileti; sayılar
// ve kısaltılmış özetler. Değer, IP adresi, e-posta, adres ya da kişi adı gitmez. Bir satır bu kurala uymazsa iletisi
// "[ayrıntı sunucu günlüğünde]" olur. Tam ayrıntı sunucuda yalnız root'un okuyabildiği (0600) tam günlüğe yazılır.
// Hata postası yalnız Yusuf'a, bugünkü uyarı yolundan (openbao-rotate --send-alert) gider.
package rapor

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Sonuc bir adımın sonucudur.
type Sonuc string

// Sonuçlar.
const (
	Gecti   Sonuc = "GEÇTİ"
	Kaldi   Sonuc = "KALDI"
	Bekle   Sonuc = "BEKLE"
	Atlandi Sonuc = "ATLANDI"
	Bilgi   Sonuc = "BİLGİ"
)

// Satir raporun bir satırıdır.
type Satir struct {
	Adim  string
	Urun  string
	Sonuc Sonuc
	Ileti string
}

// GizliIleti, kurala uymayan bir iletinin yerine yazılan metindir.
const GizliIleti = "[ayrıntı sunucu günlüğünde]"

// enUzunSatir bir satırın en çok rune sayısıdır.
const enUzunSatir = 200

// Yeni bir satır kurar. Adım ve ürün adları yalnız küçük harf, rakam ve "-" olabilir; ileti Temiz'den geçmezse
// GizliIleti olur.
func Yeni(adim, urun string, sonuc Sonuc, ileti string) Satir {
	s := Satir{Adim: ad(adim), Urun: ad(urun), Sonuc: sonuc, Ileti: ileti}
	if Temiz(ileti) != nil {
		s.Ileti = GizliIleti
	}
	return s
}

var reAd = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

func ad(s string) string {
	if s == "" || reAd.MatchString(s) {
		return s
	}
	return "?"
}

// Metin satırın yazılı biçimidir: "adım ürün: SONUÇ — ileti".
func (s Satir) Metin() string {
	var b strings.Builder
	b.WriteString(s.Adim)
	if s.Urun != "" {
		b.WriteString(" " + s.Urun)
	}
	b.WriteString(": " + string(s.Sonuc))
	if s.Ileti != "" {
		b.WriteString(" — " + s.Ileti)
	}
	return b.String()
}

var (
	reIPv4    = regexp.MustCompile(`(^|[^0-9.])[0-9]{1,3}(\.[0-9]{1,3}){3}([^0-9]|$)`)
	reUzunSoz = regexp.MustCompile(`[A-Za-z0-9_+/-]{41,}`)
)

// izinliIsaret: harf, rakam ve boşluk dışında iletide geçebilecek işaretler. "@", "=", "?", "&", "%", tırnaklar,
// ters bölü, köşeli olmayan ayraçlar ve "<>" yoktur: e-posta, ayar değeri, adres sorgusu ve kod parçası taşınmasın.
const izinliIsaret = " .,:;()[]/_+-—→#'"

// Temiz iletinin public bir özete yazılabileceğini denetler: izinli karakterler, en çok 200 karakter; IPv4, IPv6
// (iki ya da daha çok ":" taşıyan sözcük), adres ("://"), e-posta ("@"), anahtar=değer ("=") ve 40 karakterden uzun
// tek parça (token, base64, imza) yok.
func Temiz(ileti string) error {
	if !utf8.ValidString(ileti) || utf8.RuneCountInString(ileti) > enUzunSatir {
		return fmt.Errorf("ileti geçersiz ya da uzun")
	}
	for _, r := range ileti {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(izinliIsaret, r) {
			continue
		}
		return fmt.Errorf("izinsiz karakter")
	}
	if reIPv4.MatchString(ileti) {
		return fmt.Errorf("IPv4 adresi")
	}
	if strings.Contains(ileti, "://") {
		return fmt.Errorf("adres")
	}
	for _, soz := range strings.Fields(ileti) {
		if strings.Count(soz, ":") >= 2 {
			return fmt.Errorf("IPv6 adresi ya da saat")
		}
	}
	if reUzunSoz.MatchString(ileti) {
		return fmt.Errorf("uzun tek parça")
	}
	return nil
}

// KisaOzet bir imaj özetinin ya da commit'in rapora giden kısaltmasıdır (ilk 12 onaltılık).
func KisaOzet(s string) string {
	s = strings.TrimPrefix(s, "sha256:")
	if len(s) > 12 {
		s = s[:12]
	}
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return "?"
		}
	}
	return s
}

// DurumAciklamasi dağıtım durumunun açıklamasıdır (GitHub en çok 140 karakter alır).
func DurumAciklamasi(s Satir) string {
	m := s.Metin()
	if utf8.RuneCountInString(m) > 140 {
		r := []rune(m)
		m = string(r[:139]) + "…"
	}
	return m
}

// Ozet check run özetinin gövdesidir: her satır bir madde.
func Ozet(satirlar []Satir) string {
	var b strings.Builder
	for _, s := range satirlar {
		b.WriteString("- " + s.Metin() + "\n")
	}
	return b.String()
}
