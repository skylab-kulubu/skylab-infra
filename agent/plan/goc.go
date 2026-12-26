package plan

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Gocler bir yayının veritabanı göçleridir. Onaylayıcı onları onay ekranında görür; ajan yalnız bunları bekler.
type Gocler struct {
	// ProductionSon ürünün production dalındaki son göçün sürümü.
	ProductionSon string `json:"production_son"`
	// Yeni: kaynakta olup production dalında olmayan ileri göçler, sürüm sırasıyla.
	Yeni []Goc `json:"yeni"`
	// Arada: son doğrulanmış yayından bu yana production dalına ya da bir plana girmiş, Yeni'de olmayan göçler. Veritabanı
	// onları almış da almamış da olabilir: production dalı ilerleyip sunucuya hiç yazılmamış, yarım kalan göç bir öncekine
	// onarılmış ya da dal geri alınmış olabilir (göçler geri alınmaz). Yarım kalmış yayın yoksa boştur.
	Arada []Goc `json:"arada,omitempty"`
	// Taban: Arada doluysa ondan önceki son göç, veritabanının en geride durabileceği sürüm.
	Taban string `json:"taban,omitempty"`
	// OncekiAcilir: production'daki imajın kendisinden yeni şemayla açıldığı kaynağından doğrulandı.
	OncekiAcilir bool `json:"onceki_acilir,omitempty"`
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
	// KaynaktaYok: yalnız Arada'da; göç yayınlanan kaynakta yok, bu yayın onu uygulamaz.
	KaynaktaYok bool `json:"kaynakta_yok,omitempty"`
}

// YasakGoc bu yayında gitmemesi gereken bir göçtür.
type YasakGoc struct {
	Surum     string `json:"surum"`
	Dogrulama string `json:"dogrulama"`
}

// Liste veritabanının almış ya da almamış olabileceği bütün göçlerdir, sürüm sırasıyla.
func (g *Gocler) Liste() []Goc {
	if g == nil {
		return nil
	}
	l := slices.Concat(g.Arada, g.Yeni)
	slices.SortStableFunc(l, func(a, b Goc) int { return strings.Compare(a.Surum, b.Surum) })
	return l
}

// Var yayının göç taşıyabileceğini söyler: kaynakta veritabanının henüz almamış olabileceği bir göç var. Göç bilgisi
// okunamayan (nil) göçlü ürün için çağıran ayrıca karar verir.
func (g *Gocler) Var() bool {
	return slices.ContainsFunc(g.Liste(), func(x Goc) bool { return !x.KaynaktaYok })
}

// EnGeri veritabanının yayından önce en geride durabileceği sürümdür.
func (g *Gocler) EnGeri() string { return cmp.Or(g.Taban, g.ProductionSon) }

// Son kaynağın uygulayacağı son göçtür; hiç yoksa EnGeri.
func (g *Gocler) Son() string {
	son := g.EnGeri()
	for _, x := range g.Liste() {
		if !x.KaynaktaYok {
			son = x.Surum
		}
	}
	return son
}

// Kalan, kaydı surum'de duran veritabanına bu yayının uygulayacağı göçlerdir. Sürüm planda yoksa ya da yeni imaj o sürümde
// açılamayacaksa hata döner.
func (g *Gocler) Kalan(surum string) ([]Goc, error) {
	bilinen, kaynaktaYok := surum == g.EnGeri(), false
	var kalan []Goc
	for _, x := range g.Liste() {
		if x.Surum == surum {
			bilinen, kaynaktaYok = true, x.KaynaktaYok
		} else if x.Surum > surum && !x.KaynaktaYok {
			kalan = append(kalan, x)
		}
	}
	switch {
	case !bilinen:
		return nil, errors.New("bu sürüm planda yok")
	case kaynaktaYok && len(kalan) > 0:
		// Göç aracı kaldığı yeri kaynağın kendi göçlerinde arar.
		return nil, errors.New("kaynakta bu göç yok ama ondan yenisi var; yeni imaj açılmaz")
	}
	return kalan, nil
}

// Tamam, kaydı surum'de duran veritabanında bu yayından geriye uygulanacak göç kalmadığını söyler.
func (g *Gocler) Tamam(surum string) bool {
	kalan, err := g.Kalan(surum)
	return err == nil && len(kalan) == 0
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
	if len(g.Yeni) > enCokGoc || len(g.Arada) > enCokGoc || len(g.Yasak) > enCokGoc {
		return fmt.Errorf("%d'den çok göç", enCokGoc)
	}
	// Göç aracı yalnız son sürümü tutar: ondan küçük numaralı göçü sessizce atlar.
	sirali := func(l []Goc, son string) bool {
		for _, x := range l {
			if !reGocSurumu.MatchString(x.Surum) || x.Surum <= son {
				return false
			}
			son = x.Surum
		}
		return true
	}
	if !sirali(g.Yeni, g.ProductionSon) || slices.ContainsFunc(g.Yeni, func(x Goc) bool { return x.KaynaktaYok }) {
		return errors.New("yeni göçler kaynakta, sürüm sırasında ve production'daki son göçten sonra olmalı")
	}
	if (len(g.Arada) > 0) != (g.Taban != "") {
		return errors.New("aradaki göçler ve onlardan önceki son göç birlikte yazılır")
	}
	liste := map[string]bool{}
	if g.Taban != "" {
		if !reGocSurumu.MatchString(g.Taban) || !sirali(g.Arada, g.Taban) {
			return errors.New("aradaki göçler sürüm sırasında ve taban sürümden sonra olmalı")
		}
		for _, x := range g.Arada {
			if x.Surum > g.ProductionSon && !x.KaynaktaYok {
				return fmt.Errorf("göç %s kaynakta var, production'da yok: yeni göçlerde olmalı", x.Surum)
			}
			liste[x.Surum] = true
		}
		if g.ProductionSon != g.Taban && !liste[g.ProductionSon] {
			return errors.New("production'daki son göç ne taban ne de aradaki göçlerden biri")
		}
	}
	for _, x := range g.Yeni {
		if liste[x.Surum] {
			return fmt.Errorf("göç %s iki kez", x.Surum)
		}
		liste[x.Surum] = true
	}
	for _, x := range g.Liste() {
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
		if !reGocSurumu.MatchString(x.Surum) || liste[x.Surum] || x.Surum == g.EnGeri() {
			return errors.New("yasak göç biçimsiz, bu yayının ya da production'ın göçlerinden biri")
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
