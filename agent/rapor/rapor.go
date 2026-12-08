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

// Metin satırın yazılı biçimidir: "adım ürün: SONUÇ — ileti". Alanlar yazılırken yeniden süzülür: satır Yeni'den
// geçmeden doğrudan kurulmuş olsa bile ad alanlarında yalnız küçük harf, rakam ve "-", iletide yalnız Temiz'den geçen
// metin çıkar.
func (s Satir) Metin() string {
	var b strings.Builder
	b.WriteString(ad(s.Adim))
	if s.Urun != "" {
		b.WriteString(" " + ad(s.Urun))
	}
	b.WriteString(": " + string(sonucAdi(s.Sonuc)))
	if s.Ileti != "" {
		ileti := s.Ileti
		if Temiz(ileti) != nil {
			ileti = GizliIleti
		}
		b.WriteString(" — " + ileti)
	}
	return b.String()
}

func sonucAdi(s Sonuc) Sonuc {
	switch s {
	case Gecti, Kaldi, Bekle, Atlandi, Bilgi:
		return s
	}
	return "?"
}

var (
	reIPv4     = regexp.MustCompile(`(^|[^0-9.])[0-9]{1,3}(\.[0-9]{1,3}){3}([^0-9]|$)`)
	reIPAdlari = regexp.MustCompile(`[0-9]{1,3}[-_][0-9]{1,3}[-_][0-9]{1,3}[-_][0-9]{1,3}`)
	reParca    = regexp.MustCompile(`[A-Za-z0-9_+/.=-]+`)
	reOnaltili = regexp.MustCompile(`^[0-9a-f]{40}$|^[0-9a-f]{64}$`)
	// Bilinen token ve anahtar önekleri (GitHub, OpenBao/Vault, JWT, AWS, Slack); büyük/küçük harf ayrılmaz.
	reTokenOneki = regexp.MustCompile(`(?i)(^|[^a-z0-9])(gh[pousr]_|github_pat_|hv[sbr]\.|eyj|akia|xox[a-z]-)`)
)

// izinliIsaret: harf, rakam ve boşluk dışında iletide geçebilecek işaretler. "@", "=", "?", "&", "%", tırnaklar,
// ters bölü, köşeli olmayan ayraçlar ve "<>" yoktur: e-posta, ayar değeri, adres sorgusu ve kod parçası taşınmasın.
const izinliIsaret = " .,:;()[]/_+-—→#'"

// enUzunParca: harf, rakam ve "_+/.-" işaretlerinden oluşan tek parçanın en uzun boyu. Tek istisna 40 ya da 64
// karakterlik küçük harf onaltılık (commit ya da özet); token ve imzalar genellikle 30–40 karakterdir.
const enUzunParca = 24

// Temiz iletinin public bir özete yazılabileceğini denetler. Bu son süzgeçtir; iletiler zaten koddaki sabit
// metinlerden, sayılardan ve kısaltılmış özetlerden kurulur. Kurallar: en çok 200 karakter; harfler yalnız Latin
// alfabesinden (Türkçe harfler dahil; tam genişlikte biçimler değil), rakamlar yalnız 0–9, işaretler yalnız
// izinliIsaret; IPv4 (makine adı içindeki 10-0-0-5 biçimi dahil), IPv6 (iki ya da daha çok ":" taşıyan sözcük), adres
// ("://"), bilinen token önekleri ve 24 karakterden uzun tek parça (40/64 karakterlik onaltılık hariç) yok.
func Temiz(ileti string) error {
	if !utf8.ValidString(ileti) || utf8.RuneCountInString(ileti) > enUzunSatir {
		return fmt.Errorf("ileti geçersiz ya da uzun")
	}
	for _, r := range ileti {
		switch {
		case r >= '0' && r <= '9':
		case unicode.IsLetter(r) && unicode.Is(unicode.Latin, r) && (r < 0xFF00 || r > 0xFFEF):
		case strings.ContainsRune(izinliIsaret, r):
		default:
			return fmt.Errorf("izinsiz karakter")
		}
	}
	if reIPv4.MatchString(ileti) || reIPAdlari.MatchString(ileti) {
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
	if reTokenOneki.MatchString(ileti) {
		return fmt.Errorf("token öneki")
	}
	for _, p := range reParca.FindAllString(ileti, -1) {
		if len(p) > enUzunParca && !reOnaltili.MatchString(p) {
			return fmt.Errorf("uzun tek parça")
		}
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
