package gorev

import (
	"fmt"
	"slices"
	"strings"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

// Teşhis sorgusunun sınırı koştuğu rolün yetkisidir (veritabani/teshis-rolu.sql). Buradaki denetim ikinci kapıdır ve onaydan
// önce de koşar: sorgu ürünün kendi tabloları dışında yalnız aşağıda sayılan adları kullanabilir.
var (
	// sistemAdlari sorgunun kullanabileceği sistem tabloları, istatistik görünümleri ve boyut işlevleridir. "pg_" ile başlayan
	// başka her ad reddedilir.
	sistemAdlari = []string{
		"pg_class", "pg_namespace", "pg_index", "pg_stat_user_tables", "pg_stat_user_indexes",
		"pg_total_relation_size", "pg_relation_size", "pg_indexes_size", "pg_database_size",
	}
	// parantezOncesi ayraçtan önce gelebilen adlardır: SQL'in kendi sözcükleri ve çağrılabilen işlevler.
	parantezOncesi = append([]string{
		"all", "and", "any", "as", "by", "case", "distinct", "else", "except", "exists", "filter", "from", "having", "in",
		"intersect", "join", "lateral", "not", "on", "or", "over", "select", "some", "then", "union", "using", "values", "when", "where",

		"abs", "avg", "bool_and", "bool_or", "cast", "ceil", "coalesce", "count", "current_database", "date_trunc", "extract",
		"floor", "greatest", "least", "length", "lower", "max", "min", "now", "nullif", "round", "sum", "trunc", "upper",
	}, sistemAdlari...)
)

// urunVeritabani adın katalogdaki bir ürünün veritabanı olduğunu söyler.
func urunVeritabani(ad string) bool {
	return slices.ContainsFunc(politika.Urunler(), func(u politika.Urun) bool { return u.Goc && u.Veritabani.Ad == ad })
}

// sorguDenetle sorgunun tek deyim olduğunu, SELECT ya da WITH ile başladığını, izinli olmayan bir sistem adı kullanmadığını
// ve izinli olmayan bir işlevi ayraçla çağırmadığını denetler. Postgres'in başka türlü okuyabileceği her yazım (/* */
// açıklaması, tırnaklı ad, kaçışlı ya da dolarlı dize, ASCII dışı ad) reddedilir.
//
// Göremedikleri: ayraçsız işlev çağrısı (Postgres "x.ad"ı, x'in öyle bir sütunu yoksa ad(x) diye okur) ve WITH içinde yazan
// deyim. Onları rolün yetkisi ve salt okur işlem durdurur.
func sorguDenetle(metin string) error {
	l, err := parcala(metin)
	if err != nil {
		return err
	}
	if len(l) == 0 || l[0] != "select" && l[0] != "with" {
		return fmt.Errorf("teşhis sorgusu SELECT ya da WITH ile başlamalı")
	}
	l = append(l, "")
	for i, x := range l[:len(l)-1] {
		once := ""
		if i > 0 {
			once = l[i-1]
		}
		switch {
		case (once == ")" || once == "]") && x == ".": // (değer).işlev bir çağrıdır
			return fmt.Errorf("teşhis sorgusunda ayraçtan sonra nokta olmaz")
		case !harf(x[0]):
		case x == "information_schema" || strings.HasPrefix(x, "pg_") && !slices.Contains(sistemAdlari, x):
			return fmt.Errorf("teşhis sorgusu izinli olmayan bir sistem adı kullanıyor: %.40s", x)
		case l[i+1] == "(" && (once == "." || !slices.Contains(parantezOncesi, x)):
			return fmt.Errorf("teşhis sorgusu izinli olmayan bir işlev çağırıyor: %.40s", x)
		}
	}
	return nil
}

func harf(c byte) bool  { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' }
func rakam(c byte) bool { return c >= '0' && c <= '9' }

// parcala sorguyu parçalarına ayırır: küçük harfe çevrilmiş adlar, sayılar ve tek tek işaretler. Açıklamalar ve boşluklar
// atılır, dizenin içeriği "'" olur.
func parcala(s string) (l []string, err error) {
	yasak := func(n int) ([]string, error) {
		return nil, fmt.Errorf("teşhis sorgusunun %d. satırında izinli olmayan bir yazım var", 1+strings.Count(s[:n], "\n"))
	}
	for i := 0; i < len(s); {
		bas, c := i, s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n':
			i++
			continue
		case strings.HasPrefix(s[i:], "--"):
			for i < len(s) && s[i] != '\n' {
				i++
			}
			continue
		case strings.HasPrefix(s[i:], "/*"): // Postgres iç içe açıklamayı sayar; bittiği yeri yanlış bulmaktansa hiç almayız
			return yasak(i)
		case c == '\'':
			for i++; ; i++ {
				if i >= len(s) || s[i] == '\\' {
					return yasak(bas)
				}
				if s[i] == '\'' {
					if i+1 < len(s) && s[i+1] == '\'' {
						i++
						continue
					}
					break
				}
			}
			i++
			l = append(l, "'")
			continue
		case harf(c):
			for i < len(s) && (harf(s[i]) || rakam(s[i])) {
				i++
			}
			if i < len(s) && s[i] == '\'' { // E'', B'', N''
				return yasak(bas)
			}
		case rakam(c):
			for i < len(s) && (rakam(s[i]) || s[i] == '.') {
				i++
			}
			if i < len(s) && harf(s[i]) {
				return yasak(bas)
			}
		case strings.IndexByte("()[],.:+-*/%<>=!|", c) >= 0:
			i++
		default: // tırnaklı ad, $ ile dize, noktalı virgül, ASCII dışı
			return yasak(i)
		}
		l = append(l, strings.ToLower(s[bas:i]))
	}
	return l, nil
}
