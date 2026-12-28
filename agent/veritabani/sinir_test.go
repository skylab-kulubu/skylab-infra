package veritabani

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// kaynak agent dizinindeki, test olmayan bütün Go dosyalarının metnidir (agent'tan başlayan yol → metin).
func kaynak(t *testing.T) map[string]string {
	t.Helper()
	l := map[string]string{}
	err := filepath.WalkDir("..", func(yol string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(yol, ".go") || strings.HasSuffix(yol, "_test.go") {
			return err
		}
		b, err := os.ReadFile(yol)
		l[strings.TrimPrefix(filepath.ToSlash(yol), "../")] = string(b)
		return err
	})
	if err != nil || len(l) < 20 {
		t.Fatal(err, len(l))
	}
	return l
}

// Süreç başlatabilen dosyalar. Yeni bir dosya, ne koştuğu gözden geçirilerek eklenir.
var surecBaslatan = []string{
	"gocisi/gocisi.go",
	"gorev/birim.go",
	"kilit/cakisma.go",
	"motor/ansible/motor.go", "motor/rabbitmq/broker.go", "motor/tofu/calistir.go", "motor/tofu/systemd.go", "motor/tofu/yedek.go",
	"rapor/tam.go",
	"veritabani/dokum.go", "veritabani/veritabani.go",
}

// Postgres programlarının adı bu paket dışında yalnız burada geçer: insanın koşacağı geri alma komutlarını yazar, süreç
// başlatmaz.
const komutYazan = "sunucu/gerialma.go"

// Ajanın Docker'a bütün çağrıları: docker paketi yalnız GET atar (hepsi al'dan geçer); göç kabını gocisi paketi docker
// komutuyla açar ve yalnız bu alt komutları koşar. Kabın içinde komut koşan "exec" iki yerdedir: bu paketin
// psql ve dökümü, bir de RabbitMQ motorunun rabbitmqctl'i (motor/rabbitmq/broker.go).
var (
	dockerGet  = map[string][]string{"NewRequestWithContext": {"al"}, "MethodGet": {"al"}, "Do": {"al"}}
	gocKomutu  = map[string][]string{"run": {"Kos"}, "pull": {"Hazirla"}, "logs": {"ciktisi"}, "rm": {"sil"}}
	httpYazimi = regexp.MustCompile(`^(?:Post|PostForm|Head|Get|Do|RoundTrip|Request|NewRequest|NewRequestWithContext|Method\w*)$`)
	// gocisi paketinde süreci başlatan tek yol: docker → komut → kos (adsızlar bildirimdeki alan ve tür).
	gocSureci = map[string][]string{"exec.CommandContext": {"kos"}, "kos": {"komut"}, "komut": {"docker"}, "Komut": {"", "", "komut", "komut", "komut"}}
)

// Bütün agent'ta çağıranı sabit olan işlevler: sahip girişini açan ve kapatan iki dışa açık işlev ile ajandaki tek sarmalı.
var disCagiran = map[string][]string{
	"SahipGirisiyle":     {"ajan.sahipGirisiyle"},
	"SahipGirisiniKapat": {"ajan.Topla", "ajan.sahipDenetle"},
	"sahipGirisiyle":     {"ajan.Kos"},
}

// Bu paketin içinde kullananı sabit olan adlar (bildirimin kendisi sayılmaz).
var icKullanan = map[string][]string{
	// Süreç: yalnız kos başlatır; Hazir yalnız age'in yerinde olduğuna bakar.
	"exec.CommandContext": {"kos"},
	"exec.LookPath":       {"Hazir"},
	"kos":                 {"komut"},
	"komut":               {"akit", "akit", "okuRolle", "sahipYaz"},
	".Komut":              {"komut", "komut"},
	"psql":                {"oku", "sahipYaz"},
	"psqlTeshis":          {"Teshis"},
	"pgDump":              {"akit"},
	// Okuma.
	".oku":        {"Dogrula", "GocKaydi", "Indeksler", "Mesgul", "RolDenetimi", "SahipDurumu", "TabloBoylari", "Teshis"},
	".akit":       {"Al"},
	".okuRolle":   {"Teshis", "oku"},
	"oturum":      {"okuRolle"},
	"teshisRolu":  {"Teshis"},
	"rolDenetimi": {"RolDenetimi"},
	// Tablo adını olduğu gibi yazan tek sorgu; adı KayitHatasi denetler ve onu yalnız GocKaydi çağırır.
	"kayitSorgusu": {"GocKaydi"},
	"KayitHatasi":  {"GocKaydi"},
	"GocTablosu":   {"RolDenetimi", "kayitSorgusu", "kayitSorgusu"},
	// Yazma.
	"sahipYaz":       {"sahipAc", "sahipKapat"},
	"sahipAc":        {"SahipGirisiyle"},
	"sahipKapat":     {"SahipGirisiniKapat", "SahipGirisiyle"},
	"yazanOturum":    {"sahipYaz"},
	"sahipAcSQL":     {"sahipAc"},
	"sahipKapatSQL":  {"sahipKapat"},
	"sahipKosulu":    {"sahipAcSQL", "sahipKapatSQL"},
	"sahipKilidiSQL": {"sahipYaz"},
}

// Salt okur işlem yan etkisi olan sunucu işlevlerini engellemez (pg_terminate_backend, pg_reload_conf…): bu paketin
// metinlerinde geçebilenler sayılıdır.
var sunucuIslevi = map[string][]string{
	"Dogrula":        {"set_config"},
	"Mesgul":         {"pg_backend_pid"},
	"TabloBoylari":   {"pg_total_relation_size"},
	"Teshis":         {"set_config"},
	"sahipKosulu":    {"pg_advisory_xact_lock"},
	"sahipKilidiSQL": {"pg_advisory_lock"},
	"sahipKapatSQL":  {"pg_sleep", "pg_stat_clear_snapshot", "pg_terminate_backend"},
}

var (
	yazanDeyim   = regexp.MustCompile(`(?i)\b(?:insert\s+into|update\s+\S+\s+set|delete\s+from|merge\s+into|alter|create|drop|grant|revoke|truncate|commit|copy|call|vacuum|reindex|cluster|refresh|reassign|security\s+label|comment\s+on|read\s+write)\b`)
	pgProgrami   = regexp.MustCompile(`\b(?:psql|pg_dump|pg_dumpall|pg_restore|PGOPTIONS|PGPASSWORD)\b`)
	islevCagrisi = regexp.MustCompile(`(?i)\b((?:pg|lo|dblink|txid)_\w+|dblink|set_config|setval|nextval|query_to_xml|database_to_xml)\s*\(`)
	pgSurucusu   = regexp.MustCompile(`^database/sql|/pgx|/pgconn|/lib/pq|/go-pg|/gorm`)
)

// sinirIhlalleri veritabanına giden, sayılmamış her yolu söyler. Veritabanına üç yoldan gidilir: salt okur sorgu (oku),
// döküm (akit) ve sahip girişini açıp kapatan sahipYaz. Yeni bir süreç başlatan dosya, bu paket dışında bir Postgres programı,
// yeni bir çağıran, yeni bir yazan metin ya da oku'ya metin olarak giren bir değer ihlaldir. Gömülü denetim.sql salt okur
// işlemde koşar ve özeti sabittir (TestRolDenetimiOzeti).
func sinirIhlalleri(dosyalar map[string]string) (ihlal []string) {
	kotu := func(f string, a ...any) { ihlal = append(ihlal, fmt.Sprintf(f, a...)) }
	dis, ic := map[string][]string{}, map[string][]string{} // ad → kullanan bildirimler
	metinler := map[string]string{}                         // bu paketin bildirimi → içindeki metinler
	surec := map[string]bool{}
	get, goc := map[string][]string{}, map[string][]string{} // docker paketinin HTTP'si, göç kabının alt komutları
	gocKos := map[string][]string{}                          // göç kabı paketinde süreç başlatanlar
	for _, yol := range slices.Sorted(maps.Keys(dosyalar)) {
		f, err := parser.ParseFile(token.NewFileSet(), yol, dosyalar[yol], parser.ParseComments)
		if err != nil {
			kotu("%s: %v", yol, err)
			continue
		}
		bizim := path.Dir(yol) == "veritabani"
		for _, im := range f.Imports {
			p, _ := strconv.Unquote(im.Path.Value)
			if p == "os/exec" {
				surec[yol] = true
				if im.Name != nil {
					kotu("%s: os/exec başka adla alınıyor", yol)
				}
			}
			if pgSurucusu.MatchString(p) || bizim && (p == "syscall" || p == "net" || p == "net/http" || p == "plugin") {
				kotu("%s: %s", yol, p)
			}
		}
		for _, g := range f.Comments {
			for _, c := range g.List {
				if strings.HasPrefix(c.Text, "//go:embed") && bizim && c.Text != "//go:embed rol/denetim.sql" {
					kotu("%s: %s", yol, c.Text)
				}
			}
		}
		for _, d := range f.Decls {
			ad := "" // bildirimin adı; işlevde işlevin adı
			islev, _ := d.(*ast.FuncDecl)
			if islev != nil {
				ad = islev.Name.Name
			}
			ast.Inspect(d, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.ImportSpec:
					return false
				case *ast.ValueSpec:
					if islev == nil {
						ad = x.Names[0].Name
					}
				case *ast.SelectorExpr:
					if f.Name.Name == "docker" && httpYazimi.MatchString(x.Sel.Name) {
						get[x.Sel.Name] = append(get[x.Sel.Name], ad)
					}
					if x.Sel.Name == "StartProcess" || x.Sel.Name == "ForkExec" {
						kotu("%s: %s süreç başlatıyor (%s)", yol, ad, x.Sel.Name)
					}
					if bizim { // yöntem; aynı adlı yerel değişken sayılmaz
						ic["."+x.Sel.Name] = append(ic["."+x.Sel.Name], ad)
					}
					if p, paket := x.X.(*ast.Ident); paket && p.Name == "exec" && f.Name.Name == "gocisi" {
						gocKos["exec."+x.Sel.Name] = append(gocKos["exec."+x.Sel.Name], ad)
					} else if paket && p.Name == "exec" {
						ic["exec."+x.Sel.Name] = append(ic["exec."+x.Sel.Name], yolda(bizim, ad))
					}
				case *ast.Ident:
					if _, sabit := disCagiran[x.Name]; sabit {
						dis[x.Name] = append(dis[x.Name], f.Name.Name+"."+ad)
					}
					if f.Name.Name == "gocisi" && slices.Contains([]string{"kos", "komut", "Komut"}, x.Name) && x.Name != ad {
						gocKos[x.Name] = append(gocKos[x.Name], ad)
					}
					if bizim && x.Name != ad {
						ic[x.Name] = append(ic[x.Name], ad)
					}
				case *ast.CallExpr:
					if s, secili := x.Fun.(*ast.SelectorExpr); f.Name.Name == "gocisi" && secili && s.Sel.Name == "docker" {
						alt := "sabit değil"
						if len(x.Args) > 2 {
							if b, metin := x.Args[2].(*ast.BasicLit); metin {
								alt, _ = strconv.Unquote(b.Value)
							}
						}
						goc[alt] = append(goc[alt], ad)
					}
					if s, secili := x.Fun.(*ast.SelectorExpr); bizim && secili && (s.Sel.Name == "oku" || s.Sel.Name == "okuRolle" && ad != "oku") && !kendiMetni(x.Args[len(x.Args)-1]) {
						kotu("%s: %s oku'ya bu paketin metni olmayan bir sorgu veriyor", yol, ad)
					}
				case *ast.BasicLit:
					if x.Kind != token.STRING {
						break
					}
					m, err := strconv.Unquote(x.Value)
					if err != nil {
						kotu("%s: %v", yol, err)
					}
					if bizim {
						metinler[ad] += m
					} else if pgProgrami.MatchString(m) && yol != komutYazan {
						kotu("%s: Postgres programı bu paketin dışında (%s)", yol, ad)
					}
					if strings.Contains(m, "docker.sock") && f.Name.Name != "docker" {
						kotu("%s: Docker soketine docker paketi dışından gidiliyor", yol)
					}
				}
				return true
			})
		}
	}
	if l := slices.Sorted(maps.Keys(surec)); !slices.Equal(l, surecBaslatan) {
		kotu("süreç başlatabilen dosyalar %q, beklenen %q", l, surecBaslatan)
	}
	if !maps.EqualFunc(get, dockerGet, slices.Equal) {
		kotu("docker paketinin HTTP çağrıları %q, beklenen %q", get, dockerGet)
	}
	if !maps.EqualFunc(goc, gocKomutu, slices.Equal) {
		kotu("göç kabının docker komutları %q, beklenen %q", goc, gocKomutu)
	}
	if !maps.EqualFunc(gocKos, gocSureci, slices.Equal) {
		kotu("göç kabı paketinde süreç başlatanlar %q, beklenen %q", gocKos, gocSureci)
	}
	for ad, bek := range disCagiran {
		// Bildirimler: arayüzün ve istemcinin aynı adlı yöntemi, sarmalın kendisi.
		g := slices.DeleteFunc(slices.Sorted(slices.Values(dis[ad])), func(x string) bool { return x == "ajan." || strings.HasSuffix(x, "."+ad) })
		if !slices.Equal(g, bek) {
			kotu("%s çağıranları %q, beklenen %q", ad, g, bek)
		}
	}
	for ad := range ic {
		if _, sayili := icKullanan[ad]; strings.HasPrefix(ad, "exec.") && !sayili && slices.ContainsFunc(ic[ad], func(x string) bool { return x != "" }) {
			kotu("%s: %q", ad, ic[ad])
		}
	}
	for ad, bek := range icKullanan {
		g := slices.DeleteFunc(slices.Sorted(slices.Values(ic[ad])), func(x string) bool { return x == "" })
		if !slices.Equal(g, bek) {
			kotu("%s kullananlar %q, beklenen %q", ad, g, bek)
		}
	}
	for ad, m := range metinler {
		l := yazanDeyim.FindAllString(m, -1)
		if bek := map[string]int{"sahipAcSQL": 1, "sahipKapatSQL": 1}[ad]; len(l) != bek {
			kotu("%s içinde %d yazan deyim, beklenen %d: %q", ad, len(l), bek, l)
		}
		var islevler []string
		for _, x := range islevCagrisi.FindAllStringSubmatch(m, -1) {
			islevler = append(islevler, strings.ToLower(x[1]))
		}
		slices.Sort(islevler)
		if islevler = slices.Compact(islevler); !slices.Equal(islevler, sunucuIslevi[ad]) {
			kotu("%s içinde sunucu işlevleri %q, beklenen %q", ad, islevler, sunucuIslevi[ad])
		}
	}
	if !strings.Contains(metinler["sahipAcSQL"], "ALTER ROLE %I LOGIN PASSWORD %L VALID UNTIL %L") || !strings.Contains(metinler["sahipKapatSQL"], "ALTER ROLE %I NOLOGIN PASSWORD NULL") {
		kotu("iki sabit metin beklenen biçimde değil")
	}
	if !strings.Contains(metinler["okuRolle"], "BEGIN TRANSACTION READ ONLY;\n") || !strings.Contains(metinler["oturum"], "default_transaction_read_only=on") {
		kotu("okuma salt okur işlemde koşmuyor")
	}
	return ihlal
}

// yolda başka paketlerin exec kullanımını saymaz: orada dosya listesi yeter.
func yolda(bizim bool, ad string) string {
	if bizim {
		return ad
	}
	return ""
}

// kendiMetni oku'ya verilen sorgunun yalnız sabit metinden, gömülü denetimden ve dize değeri üreten işlevlerden kurulduğunu
// söyler: dışarıdan gelen bir metin sorgunun kendisi olamaz.
func kendiMetni(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.BinaryExpr:
		return x.Op == token.ADD && kendiMetni(x.X) && kendiMetni(x.Y)
	case *ast.BasicLit:
		return true
	case *ast.Ident:
		return x.Name == "rolDenetimi" || x.Name == "teshisRolu"
	case *ast.CallExpr:
		f, islev := x.Fun.(*ast.Ident)
		return islev && slices.Contains([]string{"dize", "saniye", "tablolarSorgusu", "kayitSorgusu"}, f.Name)
	}
	return false
}

func TestYazmaSiniri(t *testing.T) {
	for _, x := range sinirIhlalleri(kaynak(t)) {
		t.Error(x)
	}
}

// Sınırı aşmanın doğal yolları yakalanır: her biri ağaca eklenir ve sınır düşer.
func TestYazmaSiniriAsilamaz(t *testing.T) {
	asil := kaynak(t)
	const bas = "package veritabani\n\nimport \"context\"\n\n"
	for ad, d := range map[string]struct {
		yol, metin string // yeni dosya
		eski, yeni string // var olan dosyada değişiklik
		bek        string
	}{
		"pakette kendi exec'iyle psql": {yol: "veritabani/yeni.go", metin: "package veritabani\n\nimport (\n\t\"context\"\n\t\"os/exec\"\n)\n\n" +
			"func Calistir(ctx context.Context, kap, sorgu string) error {\n\treturn exec.CommandContext(ctx, \"docker\", \"exec\", kap, \"psql\", \"-c\", sorgu).Run()\n}\n",
			bek: "süreç başlatabilen dosyalar"},
		"pakette var olan dosyada ikinci exec": {yol: "veritabani/dokum.go", eski: `exec.LookPath("age")`, yeni: `exec.Command("docker", "exec", "x", "sh").Output()`, bek: "exec.Command:"},
		"başka pakette kabukla psql": {yol: "rapor/tam.go", eski: `"--send-alert", konu`, yeni: `"-c", "psql -c 'ALTER ROLE x LOGIN'"`,
			bek: "Postgres programı bu paketin dışında"},
		"başka pakette yeni süreç": {yol: "ajan/yeni.go", metin: "package ajan\n\nimport \"os/exec\"\n\nfunc psqlKos(x string) error { return exec.Command(\"sh\", \"-c\", x).Run() }\n",
			bek: "süreç başlatabilen dosyalar"},
		"exec'siz süreç": {yol: "ajan/yeni.go", metin: "package ajan\n\nimport \"os\"\n\nfunc baslat() { _, _ = os.StartProcess(\"/bin/sh\", nil, nil) }\n",
			bek: "süreç başlatıyor"},
		"girişi başka paket açıyor": {yol: "uygula/yeni.go", metin: "package uygula\n\nimport (\n\t\"context\"\n\n\t\"github.com/skylab-kulubu/skylab-infra/agent/veritabani\"\n)\n\n" +
			"func ac(ctx context.Context, i *veritabani.Istemci) error { return i.SahipGirisiyle(ctx, \"x\", nil) }\n",
			bek: "SahipGirisiyle çağıranları"},
		"girişi aynı paketteki başka işlev açıyor": {yol: "ajan/yeni.go", metin: "package ajan\n\nimport \"context\"\n\nfunc (a *Ajan) ac(ctx context.Context) error { return a.sahipGirisiyle(ctx, \"x\", nil) }\n",
			bek: "sahipGirisiyle çağıranları"},
		"girişi başka paket kapatıyor": {yol: "sunucu/yeni.go", metin: "package sunucu\n\nimport \"context\"\n\n" +
			"func kapat(ctx context.Context, i interface{ SahipGirisiniKapat(context.Context, string) error }) error { return i.SahipGirisiniKapat(ctx, \"x\") }\n",
			bek: "SahipGirisiniKapat çağıranları"},
		"oku'ya dışarıdan metin": {yol: "veritabani/yeni.go", metin: bas + "func (i *Istemci) Sor(ctx context.Context, v, sorgu string) ([]string, error) { return i.oku(ctx, v, sorgu) }\n",
			bek: "metni olmayan bir sorgu"},
		"var olan sorguya dışarıdan metin": {yol: "veritabani/goc.go", eski: "SET LOCAL ajan.sorgu = `+dize(sorgu)+`;", yeni: "`+sorgu+`;", bek: "Dogrula oku'ya bu paketin metni olmayan"},
		"oku ile oturum sonlandırma": {yol: "veritabani/yeni.go", metin: bas + "func (i *Istemci) Kes(ctx context.Context, v string) error {\n" +
			"\t_, err := i.oku(ctx, v, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity`)\n\treturn err\n}\n",
			bek: ".oku kullananlar"},
		"var olan sorguda oturum sonlandırma": {yol: "veritabani/goc.go", eski: "SELECT count(*) FROM pg_stat_activity\n", yeni: "SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity\n",
			bek: `Mesgul içinde sunucu işlevleri ["pg_backend_pid" "pg_terminate_backend"]`},
		"teşhis süper kullanıcıyla": {yol: "veritabani/teshis.go", eski: "i.okuRolle(ctx, psqlTeshis,", yeni: "i.okuRolle(ctx, psql,", bek: "psql kullananlar"},
		"teşhis sorgusu SQL olarak": {yol: "veritabani/teshis.go", eski: "`+dize(sorgu)+`", yeni: "`+sorgu+`", bek: "Teshis oku'ya bu paketin metni olmayan"},
		"yeni yazan metin": {yol: "veritabani/yeni.go", metin: bas + "const temizle = `DELETE FROM users`\n\nfunc (i *Istemci) Temizle(ctx context.Context) error { return i.sahipYaz(ctx, ayar, temizle, \"\", \"\") }\n",
			bek: "yazan deyim"},
		"komut koşucusu dışarıdan": {yol: "veritabani/yeni.go", metin: bas + "func (i *Istemci) Kos(ctx context.Context, argv []string) error { return i.komut()(ctx, argv, nil, nil, nil) }\n",
			bek: "komut kullananlar"},
		"Docker'a API ile yazma": {yol: "docker/yeni.go", metin: "package docker\n\nimport (\n\t\"context\"\n\t\"net/http\"\n)\n\n" +
			"func (i *Istemci) Kos(ctx context.Context, kap string) {\n\t_, _ = http.NewRequestWithContext(ctx, http.MethodPost, \"http://docker/containers/\"+kap+\"/exec\", nil)\n}\n",
			bek: "docker paketinin HTTP çağrıları"},
		"Docker'a API ile yazma, metin yöntem": {yol: "docker/docker.go", eski: "http.MethodGet, taban", yeni: `"POST", taban`, bek: "docker paketinin HTTP çağrıları"},
		"Docker'a hazır yöntemle yazma": {yol: "docker/yeni.go", metin: "package docker\n\nfunc (i *Istemci) Dur(kap string) {\n\th, taban := i.istemci()\n\t_, _ = h.Post(taban+\"/containers/\"+kap+\"/stop\", \"\", nil)\n}\n",
			bek: "docker paketinin HTTP çağrıları"},
		"Docker'a API ile yazma, sonradan değişen yöntem": {yol: "docker/docker.go", eski: "res, err := h.Do(req)", yeni: "req.Method = \"POST\"\n\tres, err := h.Do(req)", bek: "docker paketinin HTTP çağrıları"},
		"Docker'a API ile yazma, elle kurulan istek":      {yol: "docker/yeni.go", metin: "package docker\n\nimport \"net/http\"\n\nvar istek = http.Request{}\n", bek: "docker paketinin HTTP çağrıları"},
		"göç kabı paketinde ikinci süreç": {yol: "gocisi/gocisi.go", eski: "func (k *Kosucu) simdi() time.Time {", yeni: "func (k *Kosucu) girdi(ctx context.Context, kap string) error {\n" +
			"\treturn exec.CommandContext(ctx, \"docker\", \"exec\", kap, \"sh\").Run()\n}\n\nfunc (k *Kosucu) simdi() time.Time {", bek: "göç kabı paketinde süreç başlatanlar"},
		"göç kabı paketinde koşucuyu doğrudan çağırma": {yol: "gocisi/gocisi.go", eski: "func (k *Kosucu) simdi() time.Time {", yeni: "func (k *Kosucu) girdi(ctx context.Context, kap string) error {\n" +
			"\treturn k.komut()(ctx, []string{\"docker\", \"exec\", kap, \"sh\"}, nil, nil, nil)\n}\n\nfunc (k *Kosucu) simdi() time.Time {", bek: "göç kabı paketinde süreç başlatanlar"},
		"Docker soketi başka pakette":            {yol: "ajan/yeni.go", metin: "package ajan\n\nconst soket = \"/var/run/docker.sock\"\n", bek: "Docker soketine"},
		"göç kabı paketinde exec":                {yol: "gocisi/gocisi.go", eski: `okumaSuresi, "logs", "--tail"`, yeni: `okumaSuresi, "exec", "--tail"`, bek: "göç kabının docker komutları"},
		"göç kabı paketinde sabit olmayan komut": {yol: "gocisi/gocisi.go", eski: `okumaSuresi, "logs"`, yeni: `okumaSuresi, ad`, bek: "göç kabının docker komutları"},
		"Postgres sürücüsü":                      {yol: "ajan/yeni.go", metin: "package ajan\n\nimport _ \"github.com/jackc/pgx/v5\"\n", bek: "/pgx/"},
		"salt okur kapalı":                       {yol: "veritabani/veritabani.go", eski: "BEGIN TRANSACTION READ ONLY;", yeni: "BEGIN;", bek: "salt okur işlemde koşmuyor"},
	} {
		t.Run(ad, func(t *testing.T) {
			l := maps.Clone(asil)
			if d.eski == "" {
				l[d.yol] = d.metin
			} else if l[d.yol] = strings.Replace(l[d.yol], d.eski, d.yeni, 1); l[d.yol] == asil[d.yol] {
				t.Fatalf("%s içinde %q yok", d.yol, d.eski)
			}
			g := sinirIhlalleri(l)
			if !slices.ContainsFunc(g, func(x string) bool { return strings.Contains(x, d.bek) }) {
				t.Errorf("yakalanmadı; ihlaller %q", g)
			}
		})
	}
}
