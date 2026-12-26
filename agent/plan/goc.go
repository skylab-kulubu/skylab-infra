package plan

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Gocler bir yayının veritabanı göçleridir. Onaylayıcı onları onay ekranında görür; ajan yalnız bunları bekler.
type Gocler struct {
	// ProductionSon ürünün production dalındaki son göçün sürümü.
	ProductionSon string `json:"production_son"`
	// Yeni: kaynakta olup production dalında olmayan ileri göçler, sürüm sırasıyla. Boşsa yayın göç taşımaz.
	Yeni []Goc `json:"yeni"`
	// Yasak: bu yayında gitmemesi gereken göçler; yayından önce de sonra da veritabanında olmamalı.
	Yasak []YasakGoc `json:"yasak,omitempty"`
}

// Goc bir ileri göçtür.
type Goc struct {
	Surum string `json:"surum"`
	// SHA256 göç dosyasınındır.
	SHA256 string `json:"sha256"`
	// Kilit göçün dokunduğu var olan tablolar (dosyanın "-- kilit:" başlığı). Boşsa ajan veritabanının tamamına bakar.
	Kilit []string `json:"kilit,omitempty"`
	// Agir: göç, kilit kurallarından gerekçeyle muaf tutulmuş ya da o denetimden geçmemiş; tablosunu uzun süre kilitleyebilir.
	Agir bool `json:"agir,omitempty"`
	// Dogrulama <sürüm>.verify.sql dosyasının metni: göç uygulanmadan önce 0, uygulandıktan sonra 1 döner.
	Dogrulama string `json:"dogrulama"`
}

// YasakGoc bu yayında gitmemesi gereken bir göçtür.
type YasakGoc struct {
	Surum     string `json:"surum"`
	Dogrulama string `json:"dogrulama"`
}

// Var yayının göç taşıdığını söyler. Göç bilgisi okunamayan (nil) göçlü ürün için çağıran ayrıca karar verir.
func (g *Gocler) Var() bool { return g != nil && len(g.Yeni) > 0 }

// Son yayından sonra veritabanında beklenen sürümdür.
func (g *Gocler) Son() string {
	if g.Var() {
		return g.Yeni[len(g.Yeni)-1].Surum
	}
	return g.ProductionSon
}

// enCokGoc bir yayındaki göçlerin üst sınırıdır.
const enCokGoc = 50

var (
	reGocSurumu = regexp.MustCompile(`^[0-9]{14}$`)
	reDosyaOzet = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reTablo     = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}(\.[a-z_][a-z0-9_]{0,62})?$`)
)

func (g *Gocler) denetle() error {
	if g == nil {
		return nil
	}
	if !reGocSurumu.MatchString(g.ProductionSon) {
		return errors.New("production'daki son göç 14 haneli sürüm değil")
	}
	if len(g.Yeni) > enCokGoc || len(g.Yasak) > enCokGoc {
		return fmt.Errorf("%d'den çok göç", enCokGoc)
	}
	yeni, son := map[string]bool{}, g.ProductionSon
	for _, x := range g.Yeni {
		// Göç aracı yalnız son sürümü tutar: ondan küçük numaralı göçü sessizce atlar.
		if !reGocSurumu.MatchString(x.Surum) || x.Surum <= son {
			return errors.New("yeni göçler sürüm sırasında ve production'daki son göçten sonra olmalı")
		}
		son, yeni[x.Surum] = x.Surum, true
		if !reDosyaOzet.MatchString(x.SHA256) {
			return errors.New("göç dosyasının özeti 64 onaltılık değil")
		}
		for _, t := range x.Kilit {
			if !reTablo.MatchString(t) {
				return errors.New("göçün kilit başlığında beklenmedik tablo adı")
			}
		}
		if err := DogrulamaDenetle(x.Dogrulama); err != nil {
			return fmt.Errorf("göç %s: %w", x.Surum, err)
		}
	}
	for _, x := range g.Yasak {
		if !reGocSurumu.MatchString(x.Surum) || yeni[x.Surum] {
			return errors.New("yasak göç biçimsiz ya da bu yayının göçlerinden biri")
		}
		if err := DogrulamaDenetle(x.Dogrulama); err != nil {
			return fmt.Errorf("yasak göç %s: %w", x.Surum, err)
		}
	}
	return nil
}

// enUzunDogrulama bir doğrulama sorgusunun en uzun boyudur (bayt).
const enUzunDogrulama = 8 << 10

var (
	// Tek geçişte dizeler, tırnaklı adlar ve yorumlar ayrılır: yorum gibi görünen dize, dize gibi görünen yorum karışmaz.
	reDizeYorum = regexp.MustCompile(`'(?:[^']|'')*'|"(?:[^"]|"")*"|--[^\n]*`)
	reParantez  = regexp.MustCompile(`\([^()]*\)`)
	reDogrulama = regexp.MustCompile(`(?is)^\s*select\s+case\s+when\b.*\bthen\s+1\s+else\s+0\s+end\s*$`)
	reDisSozcuk = regexp.MustCompile(`(?i)\b(from|where|group|having|order|limit|offset|fetch|union|intersect|except|window)\b`)
)

// DogrulamaDenetle doğrulama sorgusunun biçimini denetler: tek deyim,
//
//	SELECT CASE WHEN <koşul> THEN 1 ELSE 0 END
//
// parantez dışında FROM ya da WHERE yok (tam bir satır); ters bölü, dolar tırnağı, tırnaklı ad, blok yorum ve satır sonu ile
// sekme dışında denetim karakteri yok. Postgres satır yorumunu satır başı karakterinde de bitirir ve blok yorumları iç içe
// sayar; ikisi de burada farklı okunacak bir metne yer açardı. Bu bir biçim denetimidir, güvence değildir: sorguyu tek deyim
// ve salt okur tutan, koşulduğu yoldur (veritabani.Dogrula). Yazma ve kilit sözcükleri ürün deposunun CI'ında aranır.
func DogrulamaDenetle(sql string) error {
	if strings.TrimSpace(sql) == "" {
		return errors.New("doğrulama sorgusu yok (<sürüm>.verify.sql)")
	}
	if len(sql) > enUzunDogrulama || !utf8.ValidString(sql) || strings.Contains(sql, `\`) || strings.Contains(sql, "/*") ||
		strings.ContainsFunc(sql, func(r rune) bool { return r < ' ' && r != '\n' && r != '\t' }) {
		return errors.New("doğrulama sorgusu çok uzun ya da izinsiz karakter taşıyor")
	}
	govde := reDizeYorum.ReplaceAllStringFunc(sql, func(p string) string {
		if p[0] == '"' {
			return p
		}
		return " "
	})
	govde = strings.TrimSuffix(strings.TrimSpace(govde), ";")
	// Kapanmayan dize de burada kalır: sorgudan sonraki satırları yutardı.
	if strings.ContainsAny(govde, `;$"'`) {
		return errors.New("doğrulama sorgusu tek deyim değil ya da dolar tırnağı veya tırnaklı ad taşıyor")
	}
	for reParantez.MatchString(govde) {
		govde = reParantez.ReplaceAllString(govde, " ")
	}
	if !reDogrulama.MatchString(govde) || reDisSozcuk.MatchString(govde) || strings.ContainsAny(govde, "()") {
		return errors.New("doğrulama sorgusu SELECT CASE WHEN … THEN 1 ELSE 0 END biçiminde değil")
	}
	return nil
}
