// Package sir bir ortam metnindeki satırların düz sır taşıyıp taşımadığını söyler. Değeri hiçbir zaman döndürmez ya da
// yazmaz: sonuç yalnız bir sınıftır, çağıran da yalnız sınıfı ve (AdYazilir izin verirse) değişkenin adını yazar.
//
// Sınıflama izin listesiyle yapılır: bir değer ancak biçimi tanınıyorsa (sayı, kip, sözcük, düz adres …) temiz sayılır.
// Sır biçimlerinden birine uymayan ama tanınmayan da bir değer "tanınmadı"dır; böylece listede olmayan bir biçim
// sessizce geçmez. Biçime bakılarak bilinemeyen tek durum, sıradan bir ada verilmiş sözcük gibi bir paroladır.
package sir

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Sinif bir satırın sınıfıdır.
type Sinif int

const (
	// Temiz: değer boş ya da biçimi tanınıyor ve sır değil.
	Temiz Sinif = iota
	// Basvuru: değer yalnız OpenBao başvurusudur. Sır değildir; yolu da hiçbir yere yazılmaz.
	Basvuru
	// Ayar: ad sır gibi, ama adın eki ve değerin biçimi birlikte bilinen bir ayara uyuyor.
	Ayar
	// Taninmadi: değer bilinen bir sır biçiminde değil, tanınan bir ayar biçiminde de değil.
	Taninmadi
	// Duz: adı ya da biçimi düz sırra uyuyor.
	Duz
)

// isaret başvurunun yerine konur: başvurunun çevresinde kalan metin böylece ayrıca denetlenir. Özel kullanım
// alanından bir karakterdir; gelen metindeki kopyası tanınmayan bir karaktere çevrilir.
const isaret = "\uE000"

var reBasvuru = regexp.MustCompile(`\$\{\{\s*vault\.[^{}\n]+\}\}`)

// Ad kuralları normalAd'ın çıktısına (büyük harf, "_" ile ayrılmış) uygulanır.
var (
	reSirAdi = regexp.MustCompile(`PASSWORD|PASSWD|PASSPHRASE|PASSCODE|PASS$|PAROLA|SIFRE|SECRET|TOKEN|CREDENTIAL|` +
		`(API|ACCESS|PRIVATE|ENCRYPTION|ENCRYPT|SIGNING|SIGN|MASTER|ACCOUNT|SHARED|AUTH|SERVICE|DEPLOY|LICENSE|SSH|HMAC|AES|RSA|JWT|COOKIE)KEY|` +
		`(^|_)(PASS|PWD|PW|PSK|PAT|KEYS?|SALT|PEPPER|HMAC|SIG|SIGNATURE|SAS|CREDS?|OTP|TOTP)[0-9]*(_|$)|(^|_)(AUTH|AUTHORIZATION)$`)

	// Bilinen ayarlar: adın eki ve değerin biçimi birlikte aranır.
	reKipAdi    = regexp.MustCompile(`_(MODE|ENABLED|DISABLED|REQUIRED|AUTH)$`)
	reKipDegeri = regexp.MustCompile(`(?i)^(true|false|on|off|yes|no|0|1|log|enforce)$`)
	reDosyaAdi  = regexp.MustCompile(`_FILE$`)
	// Yalnız bilinen kökler: base64 bir değer de "/" ile başlayabilir.
	reDosyaYolu = regexp.MustCompile(`^/(run|etc)/[A-Za-z0-9._/-]+$`)
	// Yalnız token ucu, yolu da "/token" ile biter: başka adreslerin yolu sır taşıyabilir (ör. web kancası).
	reAdresAdi  = regexp.MustCompile(`(^|_)TOKEN_(URL|URI|ENDPOINT)$`)
	reDuzAdres  = regexp.MustCompile(`^https?://[^\s@?#;]+/token$`)
	reSayiAdi   = regexp.MustCompile(`_(TTL|LIFETIME|EXPIRY|EXPIRES_IN|MAX_AGE|SECONDS|MINUTES|HOURS|LENGTH|SIZE|LIMIT)$|^MAX_[A-Z_]*TOKENS$`)
	reSayiDegri = regexp.MustCompile(`^[0-9]{1,9}(ms|s|m|h|d)?$`)
)

// Değer kuralları.
var (
	// Şemalı adresin kullanıcı bölümü (ilk "/", "?" ya da "#"a kadar). Yalnız kullanıcı adı taşıyan adres de bakılır:
	// https://<token>@… biçiminde kullanıcı adı sırrın kendisidir.
	reKullaniciBolumu = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*)://([^/\s?#"']*)@`)
	// Parolada "/" bulunabilir; kullanıcı adı boş olabilir (redis://:parola@…).
	reParolaliAdres = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^/\s:@]*:([^\s@]+)@`)
	// Şemasız "kullanıcı:parola@sunucu" (ör. kullanıcı:parola@tcp(db:3306)/x).
	reSemasizParola = regexp.MustCompile(`(?:^|[\s,;"'=(])([^\s:@/,;"'=(]+):([^\s@]+)@`)
	// Yaygın kullanıcı adı: yalnız küçük harf. http dışı adreslerde parolasız bırakılabilir.
	reKullaniciAdi = regexp.MustCompile(`^[a-z][a-z_-]{0,31}$`)

	// Değerin içindeki "ad=değer" ve "ad: değer" çiftleri: sorgu (?token=…), bağlantı metni (;Password=…), JSON, YAML.
	reCift = regexp.MustCompile(`(?i)(?:^|[^a-z0-9_.\-])([a-z][a-z0-9_.\- ]{0,63}?)["']?\s*[=:]+\s*(?:"([^"]*)"|'([^']*)'|([^\s"';&,})\]]+))`)

	reKapi = regexp.MustCompile(`^[0-9]{2,5}(/|$)`)

	// Bilinen token, anahtar ve parola özeti biçimleri.
	reBilinenSir = regexp.MustCompile(`(?i)(^|[^a-z0-9])(gh[pousr]_[a-z0-9]|github_pat_|glpat-|hv[sbr]\.|eyj[a-z0-9_-]{6}|(akia|asia)[a-z0-9]{12}|` +
		`xox[a-z]-|[srp]k_(live|test)_|sk-[a-z0-9]|aiza[a-z0-9_-]{20}|sg\.[a-z0-9_-]{10}|age-secret-key-|npm_[a-z0-9]{20}|dckr_pat_|whsec_)|` +
		`-----begin [a-z ]*private|(bearer|basic)\s+[a-z0-9+/_.=-]{8}|\$(2[abxy]|argon2[a-z]*|apr1|1|5|6)\$|scram-sha-256\$`)
)

// Tanınan biçim kuralları.
var (
	reImajOzeti = regexp.MustCompile(`sha256:[0-9a-f]{64}`)
	// Dokploy'un ortak ortam metnine iç başvuru: asıl değer ortak metnin kendi satırında sınıflanır.
	reIcBasvuru = regexp.MustCompile(`\$\{\{\s*(?:project|environment)\.[A-Za-z0-9_]+\s*\}\}`)
	// Dokploy uygulama adının rastgele son eki.
	reUygulamaAdi = regexp.MustCompile(`sky-lab-(?:production|sandbox)-[a-z0-9-]+-[a-z0-9]{6}(?:[^a-z0-9]|$)`)
	// Bir sözcük, kısaltma ya da camelCase ad (sonunda en çok dört rakam) veya birimli bir sayı.
	reTaninanParca = regexp.MustCompile(`^(?:(?:\p{Lu}?\p{Ll}{1,20}|\p{Lu}{1,20}|(?:\p{Lu}?\p{Ll}{2,20}){2,5}|[a-zA-Z]{1,3})[0-9]{0,4}|[0-9]{1,12}[A-Za-z]{0,3})$`)
	reSorguAdi     = regexp.MustCompile(`[?&]([^=&\s]*)`)
)

const taninanIsaretler = " \t\n\r-_.,:;/+@<>()[]{}\"'=?&*|"

// taninanSorgu adres sorgusunda değeri sır olmayan adlardır.
var taninanSorgu = []string{"", "sslmode", "ssl", "tls", "schema", "search_path", "timezone", "charset", "encoding",
	"connect_timeout", "statement_timeout", "pool_max_conns", "pool_min_conns", "application_name", "heartbeat",
	"client_id", "redirect_uri", "response_type", "grant_type", "scope", "lang", "locale", "version", "page", "limit"}

// Sinifla bir değişkenin sınıfını verir. ad boş olabilir (adı bilinmeyen metin).
func Sinifla(ad, deger string) Sinif {
	deger = strings.TrimSpace(deger)
	if deger == "" {
		return Temiz
	}
	kalan := reBasvuru.ReplaceAllString(strings.ReplaceAll(deger, isaret, "\uFFFD"), isaret)
	if kalan == isaret {
		return Basvuru
	}
	if gomuluSir(kalan, 0) {
		return Duz
	}
	if sirAdi(ad) {
		switch {
		case !strings.Contains(kalan, isaret) && bilinenAyar(ad, kalan):
			return Ayar
		case strings.Contains(kalan, isaret) && !harfYaDaRakam(kalan):
			return Basvuru // yalnız başvurular ve aralarındaki işaretler
		}
		return Duz
	}
	if !taninan(kalan) {
		return Taninmadi
	}
	return Temiz
}

// normalAd bir adı büyük harfe ve "_" ayracına çevirir: encryptionKey, encryption-key → ENCRYPTION_KEY.
func normalAd(ad string) string {
	var b strings.Builder
	onceki := rune(0)
	for _, r := range strings.TrimSpace(ad) {
		kucuk := onceki >= 'a' && onceki <= 'z' || onceki >= '0' && onceki <= '9'
		switch {
		case r >= 'A' && r <= 'Z':
			if kucuk {
				b.WriteByte('_')
			}
			b.WriteRune(r)
		case r >= 'a' && r <= 'z':
			b.WriteRune(r - 'a' + 'A')
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
		onceki = r
	}
	return b.String()
}

func sirAdi(ad string) bool { return reSirAdi.MatchString(normalAd(ad)) }

// bilinenAyar, adı sır gibi görünen bir satırın bilinen bir ayar olup olmadığını söyler. İkisi birden aranır: adın eki
// ve değerin o eke uyan biçimi. Yalnız ada ya da yalnız değere bakmak gerçek bir sırrı gözden kaçırabilirdi.
func bilinenAyar(ad, deger string) bool {
	ad = normalAd(ad)
	return reKipAdi.MatchString(ad) && reKipDegeri.MatchString(deger) ||
		reDosyaAdi.MatchString(ad) && reDosyaYolu.MatchString(deger) ||
		reAdresAdi.MatchString(ad) && reDuzAdres.MatchString(deger) ||
		reSayiAdi.MatchString(ad) && reSayiDegri.MatchString(deger)
}

// duz bir parçanın başvuru dışında bir şey taşıyıp taşımadığını söyler.
func duz(s string) bool { return strings.Trim(s, isaret) != "" }

// gomuluSir değerin içinde, değişkenin adından bağımsız olarak bir sır biçimi arar. Kaçışlı tırnaklar ve yüzde
// kodlaması açılmış biçimlere de bakılır.
func gomuluSir(s string, derinlik int) bool {
	bicimler := []string{s}
	if strings.Contains(s, `\`) {
		bicimler = append(bicimler, strings.NewReplacer(`\"`, `"`, `\'`, `'`, `\n`, "\n", `\\`, `\`).Replace(s))
	}
	if strings.Contains(s, "%") {
		if a, err := url.PathUnescape(s); err == nil {
			bicimler = append(bicimler, a)
		}
	}
	return slices.ContainsFunc(bicimler, func(x string) bool {
		return reBilinenSir.MatchString(x) || kimlikliAdres(x) || sirCifti(x, derinlik)
	})
}

func kimlikliAdres(s string) bool {
	for _, m := range reParolaliAdres.FindAllStringSubmatch(s, -1) {
		if duz(m[1]) {
			return true
		}
	}
	for _, m := range reKullaniciBolumu.FindAllStringSubmatch(s, -1) {
		kullanici, parola, _ := strings.Cut(m[2], ":")
		if duz(parola) {
			return true
		}
		web := strings.EqualFold(m[1], "http") || strings.EqualFold(m[1], "https")
		if parola == "" && duz(kullanici) && (web || !reKullaniciAdi.MatchString(kullanici)) {
			return true
		}
	}
	for _, m := range reSemasizParola.FindAllStringSubmatchIndex(s, -1) {
		// İmaj özeti (ad:sürüm@sha256:…), mailto: adresi ve şemalı adres ("//" ile sürer; yukarıda bakıldı) parola değildir.
		if duz(s[m[4]:m[5]]) && !strings.HasPrefix(s[m[4]:], "//") && !strings.HasPrefix(s[m[1]:], "sha256:") && !strings.EqualFold(s[m[2]:m[3]], "mailto") {
			return true
		}
	}
	return false
}

// sirCifti değerin içindeki, adı sır gibi olan "ad=değer" çiftlerini arar. Arama her çiftte adın sonundan sürer:
// bir çiftin değeri başka bir çift taşıyabilir (url=https://…?token=…).
func sirCifti(s string, derinlik int) bool {
	for bas := 0; bas < len(s); {
		m := reCift.FindStringSubmatchIndex(s[bas:])
		if m == nil {
			return false
		}
		deger, tirnakli := "", false
		for _, i := range []int{4, 6, 8} {
			if m[i] >= 0 {
				deger, tirnakli = s[bas+m[i]:bas+m[i+1]], i < 8
			}
		}
		ad := s[bas+m[2] : bas+m[3]]
		// "//token-servisi:8080" bir ad ve değer değil, sunucu ve kapıdır.
		sunucu := strings.HasSuffix(s[:bas+m[2]], "//") && reKapi.MatchString(deger)
		if !sunucu && duz(deger) && deger != "null" && sirAdi(ad) && !bilinenAyar(ad, deger) {
			return true
		}
		if tirnakli && derinlik < 4 && gomuluSir(deger, derinlik+1) {
			return true
		}
		bas += m[3]
	}
	return false
}

func harfYaDaRakam(s string) bool {
	return strings.ContainsFunc(strings.ReplaceAll(s, isaret, ""), func(r rune) bool { return !strings.ContainsRune(taninanIsaretler, r) })
}

// taninan değerin bütünüyle bilinen parçalardan oluştuğunu söyler: sözcükler, kısa sayılar ve olağan işaretler. Uzun
// ya da harfi rakamı karışık bir parça, olağan dışı bir işaret ya da bilinmeyen bir sorgu adı değeri tanınmaz yapar.
func taninan(s string) bool {
	for _, m := range reSorguAdi.FindAllStringSubmatch(s, -1) {
		if !slices.Contains(taninanSorgu, strings.ToLower(m[1])) {
			return false
		}
	}
	s = reIcBasvuru.ReplaceAllString(s, " ")
	s = reImajOzeti.ReplaceAllString(s, " ")
	s = reUygulamaAdi.ReplaceAllString(s, " ")
	s = strings.ReplaceAll(s, isaret, " ")
	return !slices.ContainsFunc(strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(taninanIsaretler, r) }),
		func(p string) bool { return !reTaninanParca.MatchString(p) })
}

var (
	reDegiskenAdi = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	reAdParcasi   = regexp.MustCompile(`^([A-Z]{1,20}[0-9]{0,3}|[0-9]{1,4})?$`)
	reAtama       = regexp.MustCompile(`^\s*(export\s+)?[A-Z][A-Z0-9_]*=`)
)

// AdYazilir bir adın rapora yazılabileceğini söyler. Çok satırlı bir değerin "=" içeren parçası ad sanılabilir; bu
// yüzden yalnız sözcüklerden oluşan adlar yazılır, "_" taşımayan tek parçalı ad da ancak sır adıysa.
func AdYazilir(ad string) bool {
	if !reDegiskenAdi.MatchString(ad) || !strings.Contains(ad, "_") && !sirAdi(ad) {
		return false
	}
	return !slices.ContainsFunc(strings.Split(ad, "_"), func(p string) bool { return !reAdParcasi.MatchString(p) })
}

// Satir ortam metnindeki bir değişkendir. Ad boşsa satırlarda "=" yoktu (tırnaksız çok satırlı bir değerin devamı
// olabilir).
type Satir struct{ Ad, Deger string }

// Sinif satırın sınıfıdır.
func (s Satir) Sinif() Sinif {
	c := Sinifla(s.Ad, s.Deger)
	if c == Temiz && (s.Ad == "" || !taninan(s.Ad)) {
		// Adı olmayan ya da ada benzemeyen satır: bir değerin parçası olabilir.
		return Taninmadi
	}
	return c
}

// Satirlar ortam metnini değişkenlere ayırır. Boş satır ve yorum atlanır; tırnaklı değer birden çok satıra yayılabilir.
// Tırnağı kapanmayan değer tek satır sayılır, sonraki değişkenleri yutamaz.
func Satirlar(metin string) []Satir {
	var l []Satir
	satirlar := strings.Split(strings.ReplaceAll(metin, "\r\n", "\n"), "\n")
	devam := false
	for i := 0; i < len(satirlar); i++ {
		s := strings.TrimSpace(satirlar[i])
		if s == "" || strings.HasPrefix(s, "#") {
			devam = false
			continue
		}
		ad, deger, ok := strings.Cut(s, "=")
		if !ok {
			if devam {
				l[len(l)-1].Deger += "\n" + s
			} else {
				l = append(l, Satir{Deger: s})
			}
			devam = true
			continue
		}
		devam = false
		ad = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ad), "export "))
		deger = strings.TrimSpace(deger)
		if deger != "" && strings.ContainsRune("\"'`", rune(deger[0])) {
			tirnak, govde := deger[0], deger[1:]
			son := kapanis(govde, tirnak)
			for j := i + 1; son < 0 && j < len(satirlar) && !reAtama.MatchString(satirlar[j]); j++ {
				govde += "\n" + satirlar[j]
				if son = kapanis(govde, tirnak); son >= 0 {
					i = j
				}
			}
			if son >= 0 {
				deger = govde[:son]
				if ek := strings.TrimSpace(govde[son+1:]); ek != "" {
					deger += " " + ek // tırnaktan sonra kalan metin de denetlenir
				}
			}
		}
		l = append(l, Satir{Ad: ad, Deger: strings.TrimSpace(strings.Trim(deger, "\"'`"))})
	}
	return l
}

// kapanis kaçışsız ilk kapanış tırnağının yeridir; yoksa -1.
func kapanis(s string, tirnak byte) int {
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\' && tirnak == '"':
			i++
		case s[i] == tirnak:
			return i
		}
	}
	return -1
}
