package plan

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

const dogrulama = "SELECT CASE WHEN to_regclass('public.mail_notlari') IS NOT NULL THEN 1 ELSE 0 END;\n"

func gecerliGoclu() map[string]any {
	m := gecerli()
	urun(m)["ad"] = "skynotify-backend"
	urun(m)["gocler"] = map[string]any{
		"production_son": "20261226040000",
		"yeni": []any{
			map[string]any{"surum": "20261228100000", "sha256": strings.Repeat("1", 64), "kilit": []any{"mail_queue"}, "dogrulama": dogrulama},
			map[string]any{"surum": "20261228100100", "sha256": strings.Repeat("2", 64), "agir": true, "dogrulama": dogrulama},
		},
		"yasak": []any{map[string]any{"surum": "20261229100000", "dogrulama": dogrulama}},
	}
	delete(m, "sonra")
	return m
}

func gocler(m map[string]any) map[string]any { return urun(m)["gocler"].(map[string]any) }
func yeniGoc(m map[string]any, i int) map[string]any {
	return gocler(m)["yeni"].([]any)[i].(map[string]any)
}

func TestGoclerGecerli(t *testing.T) {
	p, err := Ayristir(ham(t, gecerliGoclu()))
	if err != nil {
		t.Fatal(err)
	}
	g := p.Urunler[0].Gocler
	if !g.Var() || g.Son() != "20261228100100" || !g.Yeni[1].Agir || g.Yeni[0].Kilit[0] != "mail_queue" {
		t.Fatalf("%+v", g)
	}
	m := gecerliGoclu()
	gocler(m)["yeni"] = []any{}
	if p, err = Ayristir(ham(t, m)); err != nil {
		t.Fatal(err)
	}
	if g := p.Urunler[0].Gocler; g.Var() || g.Son() != "20261226040000" {
		t.Fatalf("göç taşımayan yayın %+v", g)
	}
}

func TestGoclerRet(t *testing.T) {
	for ad, boz := range map[string]func(m map[string]any){
		"göçlü üründe göç bilgisi yok": func(m map[string]any) { delete(urun(m), "gocler") },
		"göç bilgisi null":             func(m map[string]any) { urun(m)["gocler"] = nil },
		"göçsüz üründe göç bilgisi":    func(m map[string]any) { urun(m)["ad"] = "skymail-frontend" },
		"bilinmeyen alan":              func(m map[string]any) { gocler(m)["kip"] = "off" },
		"son sürüm yok":                func(m map[string]any) { delete(gocler(m), "production_son") },
		"son sürüm biçimsiz":           func(m map[string]any) { gocler(m)["production_son"] = "0042" },
		"production'dakinden küçük":    func(m map[string]any) { yeniGoc(m, 0)["surum"] = "20261226040000" },
		"sırasız":                      func(m map[string]any) { yeniGoc(m, 1)["surum"] = "20261228090000" },
		"dosya özeti kısa":             func(m map[string]any) { yeniGoc(m, 0)["sha256"] = "abc" },
		"tablo adı":                    func(m map[string]any) { yeniGoc(m, 0)["kilit"] = []any{"mail_queue'; --"} },
		"doğrulama yok":                func(m map[string]any) { delete(yeniGoc(m, 0), "dogrulama") },
		"yasak göç yayında":            func(m map[string]any) { gocler(m)["yasak"].([]any)[0].(map[string]any)["surum"] = "20261228100000" },
		"yasak göçün doğrulaması yok":  func(m map[string]any) { delete(gocler(m)["yasak"].([]any)[0].(map[string]any), "dogrulama") },
	} {
		m := gecerliGoclu()
		boz(m)
		if _, err := Ayristir(ham(t, m)); err == nil {
			t.Errorf("%s: kabul edildi", ad)
		}
	}
}

// Kurulu ajan bilinmeyen alanı reddeder: göçsüz ürünün planına yeni alan girmemeli.
func TestGocsuzPlanDegismez(t *testing.T) {
	p, err := Ayristir(ham(t, gecerli()))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(p); strings.Contains(string(b), "gocler") {
		t.Fatalf("göçsüz planda göç alanı: %s", b)
	}
}

// README'deki örnek sözleşmeye uyar: ürün depoları onu kopyalar.
func TestDogrulamaOrnegi(t *testing.T) {
	b, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, ornek, _ := strings.Cut(string(b), "```sql\n")
	ornek, _, _ = strings.Cut(ornek, "```")
	if err := DogrulamaDenetle(ornek); err != nil {
		t.Fatalf("%v\n%s", err, ornek)
	}
}

func TestDogrulamaDenetle(t *testing.T) {
	for _, sql := range []string{
		dogrulama,
		"-- indeks geçerli\nselect case when exists (\n  select 1 from pg_index where indexrelid = to_regclass('public.i') and indisvalid -- 'yarım\n) then 1 else 0 end",
		"SELECT CASE WHEN (SELECT count(*) FROM bildirim_turleri WHERE ad = 'it''s; from') = 1 THEN 1 ELSE 0 END -- ;\n;",
	} {
		if err := DogrulamaDenetle(sql); err != nil {
			t.Errorf("%q: %v", sql, err)
		}
	}
	for ad, sql := range map[string]string{
		"boş":                  " \n",
		"psql komutu":          "SELECT CASE WHEN true THEN 1 ELSE 0 END\n\\! id",
		"iki deyim":            "SELECT CASE WHEN true THEN 1 ELSE 0 END; COMMIT",
		"iki deyim, dizeyle":   "SELECT CASE WHEN 'a' = 'a' THEN 1 ELSE 0 END; DELETE FROM x WHERE y = 'THEN 1 ELSE 0 END'",
		"yorumda saklı deyim":  "SELECT CASE WHEN '--' = '' THEN 1 ELSE 0 END; DROP TABLE x --' THEN 1 ELSE 0 END",
		"dolar tırnağı":        "SELECT CASE WHEN $$a$$ = 'a' THEN 1 ELSE 0 END",
		"tırnaklı ad":          `SELECT CASE WHEN "a" THEN 1 ELSE 0 END`,
		"çok satır":            "SELECT CASE WHEN true THEN 1 ELSE 0 END FROM mail_queue",
		"kapanmayan dize":      "SELECT CASE WHEN true THEN 1 ELSE 0 END '",
		"blok yorum":           "SELECT CASE WHEN /* true */ true THEN 1 ELSE 0 END",
		"iç içe blok yorum":    "SELECT CASE WHEN true /* /* */ ' */ THEN 1 ELSE 0 END; COMMIT; DROP TABLE y; --' THEN 1 ELSE 0 END",
		"satır başı":           "SELECT CASE WHEN true THEN 1 ELSE 0 END --x\r; COMMIT; DROP TABLE y",
		"kapanmayan parantez":  "SELECT CASE WHEN (true THEN 1 ELSE 0 END",
		"başka değer":          "SELECT CASE WHEN true THEN 2 ELSE 0 END",
		"göç dosyası":          "ALTER TABLE mail_queue ADD COLUMN x int;",
		"boş karakter":         "SELECT CASE WHEN true THEN 1 ELSE 0 END\x00",
		"bozuk UTF-8":          "SELECT CASE WHEN '\xff' = '' THEN 1 ELSE 0 END",
		"çok uzun":             "SELECT CASE WHEN true THEN 1 ELSE 0 END" + strings.Repeat(" ", enUzunDogrulama),
		"yalnız yorum":         "-- SELECT CASE WHEN true THEN 1 ELSE 0 END",
		"parantezli ikinci iş": "SELECT CASE WHEN true THEN 1 ELSE 0 END UNION SELECT CASE WHEN true THEN 1 ELSE 0 END",
	} {
		if DogrulamaDenetle(sql) == nil {
			t.Errorf("%s: kabul edildi", ad)
		}
	}
}
