package veritabani

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// kaynak agent dizinindeki, test olmayan bütün Go dosyalarını verir (yol → dosya).
func kaynak(t *testing.T) map[string]*ast.File {
	t.Helper()
	l := map[string]*ast.File{}
	err := filepath.WalkDir("..", func(yol string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(yol, ".go") || strings.HasSuffix(yol, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), yol, nil, parser.ParseComments)
		l[yol] = f
		return err
	})
	if err != nil || len(l) < 20 {
		t.Fatal(err, len(l))
	}
	return l
}

// Veritabanına giden bütün yollar sayılır: salt okur sorgu (oku), döküm (akit) ve sahip girişini açıp kapatan sahipYaz.
// Yeni bir yol, yeni bir yazan metin ya da sahipYaz'ın yeni bir çağıranı bu testi düşürür. Gömülü denetim.sql salt okur
// işlemde koşar ve özeti sabittir (TestRolDenetimiOzeti).
func TestYazmaSiniri(t *testing.T) {
	yazan := regexp.MustCompile(`(?i)\b(?:insert\s+into|update\s+\S+\s+set|delete\s+from|merge\s+into|alter|create|drop|grant|revoke|truncate|commit|copy|call|vacuum|reindex|cluster|refresh|reassign|security\s+label|comment\s+on|read\s+write)\b`)
	program := regexp.MustCompile(`\b(?:psql|pg_dump|pg_dumpall|pg_restore|PGOPTIONS|PGPASSWORD)\b`)
	cagiran := map[string][]string{} // çağrılan → içinde bulunduğu işlevler
	metinler := map[string]string{}  // sabit ya da değişken adı → metni
	for yol, f := range kaynak(t) {
		bizim := filepath.Dir(yol) == "../veritabani"
		for _, g := range f.Comments {
			for _, c := range g.List {
				if strings.HasPrefix(c.Text, "//go:embed") && bizim && c.Text != "//go:embed rol/denetim.sql" {
					t.Errorf("%s: %s", yol, c.Text)
				}
			}
		}
		for _, d := range f.Decls {
			ad := "" // bildirimin adı; işlevde işlevin adı
			if x, islev := d.(*ast.FuncDecl); islev {
				ad = x.Name.Name
			}
			ast.Inspect(d, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.ValueSpec:
					if _, islev := d.(*ast.FuncDecl); !islev {
						ad = x.Names[0].Name
					}
				case *ast.SelectorExpr:
					if bizim && slices.Contains([]string{"sahipYaz", "sahipAc", "sahipKapat", "komut", "Komut"}, x.Sel.Name) {
						cagiran[x.Sel.Name] = append(cagiran[x.Sel.Name], ad)
					}
				case *ast.Ident:
					if bizim && slices.Contains([]string{"kos", "psql", "pgDump", "yazanOturum", "oturum", "sahipAcSQL", "sahipKapatSQL", "rolDenetimi"}, x.Name) {
						cagiran[x.Name] = append(cagiran[x.Name], ad)
					}
				case *ast.BasicLit:
					if x.Kind != token.STRING {
						break
					}
					m, err := strconv.Unquote(x.Value)
					if err != nil {
						t.Fatal(err)
					}
					if bizim {
						metinler[ad] += m
					} else if program.MatchString(m) && !strings.Contains(m, " ") {
						t.Errorf("%s: Postgres programı bu paketin dışında: %q", yol, m)
					}
				}
				return true
			})
		}
	}
	for ad, bek := range map[string][]string{
		"sahipYaz":      {"sahipAc", "sahipKapat"},
		"sahipAc":       {"SahipGirisiyle"},
		"sahipKapat":    {"SahipGirisiniKapat", "SahipGirisiyle"},
		"komut":         {"akit", "akit", "oku", "sahipYaz"},
		"Komut":         {"komut", "komut"},
		"kos":           {"komut"},
		"psql":          {"oku", "sahipYaz"},
		"oturum":        {"oku"},
		"yazanOturum":   {"sahipYaz"},
		"sahipAcSQL":    {"sahipAc"},
		"sahipKapatSQL": {"sahipKapat"},
		"rolDenetimi":   {"RolDenetimi"},
	} {
		// Bildirimin kendisi sayılmaz.
		g := slices.DeleteFunc(slices.Clone(cagiran[ad]), func(x string) bool { return x == ad })
		if slices.Sort(g); !slices.Equal(g, bek) {
			t.Errorf("%s: %q, beklenen %q", ad, g, bek)
		}
	}
	for ad, m := range metinler {
		n := len(yazan.FindAllString(m, -1))
		if bek := map[string]int{"sahipAcSQL": 1, "sahipKapatSQL": 1}[ad]; n != bek {
			t.Errorf("%s içinde %d yazan deyim, beklenen %d: %q", ad, n, bek, yazan.FindAllString(m, -1))
		}
	}
	if !strings.Contains(metinler["sahipAcSQL"], "ALTER ROLE %I LOGIN PASSWORD %L VALID UNTIL %L") || !strings.Contains(metinler["sahipKapatSQL"], "ALTER ROLE %I NOLOGIN PASSWORD NULL") {
		t.Error("iki sabit metin beklenen biçimde değil")
	}
	if !strings.Contains(metinler["oku"], "BEGIN TRANSACTION READ ONLY;\n") || !strings.Contains(oturum, "default_transaction_read_only=on") {
		t.Error("okuma salt okur işlemde koşmuyor")
	}
}
