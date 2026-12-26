package plan

import (
	"encoding/json"
	"os"
	"slices"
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

// arada: 28 Aralık'ın iki göçünden ilki production dalında ama sunucuya yazılmamış; ondan önceki son göç taban.
func aradali() map[string]any {
	m := gecerliGoclu()
	ilk := yeniGoc(m, 0)
	gocler(m)["production_son"] = ilk["surum"]
	gocler(m)["yeni"] = []any{yeniGoc(m, 1)}
	gocler(m)["arada"] = []any{ilk}
	gocler(m)["taban"] = "20261226040000"
	gocler(m)["onceki_acilir"] = true
	return m
}

func arada(m map[string]any, i int) map[string]any {
	return gocler(m)["arada"].([]any)[i].(map[string]any)
}

func TestVeritabaniProductionDalindanAyrilir(t *testing.T) {
	const taban, ilk, ikinci = "20261226040000", "20261228100000", "20261228100100"
	geriAlinmis := func(yeni bool) map[string]any {
		// Dal ilk göçten önceye geri alınmış: göç veritabanında kaldı, kaynakta yok.
		m := aradali()
		gocler(m)["production_son"] = taban
		arada(m, 0)["kaynakta_yok"] = true
		if !yeni {
			gocler(m)["yeni"] = []any{}
		}
		return m
	}
	for _, d := range []struct {
		ad, surum string
		m         map[string]any
		kalan     []string
		hata      bool
	}{
		{"dal ilerlemiş, veritabanı geride", taban, aradali(), []string{ilk, ikinci}, false},
		{"dal ilerlemiş, veritabanı dalda", ilk, aradali(), []string{ikinci}, false},
		{"göçler uygulanmış", ikinci, aradali(), nil, false},
		{"bilinmeyen sürüm", "20261227000000", aradali(), nil, true},
		{"tabandan eski", "20261220000000", aradali(), nil, true},
		{"dal geri alınmış, veritabanı ileride", ilk, geriAlinmis(false), nil, false},
		{"dal geri alınmış, veritabanı da geride", taban, geriAlinmis(false), nil, false},
		{"kaynakta olmayan göçün üstüne yenisi", ilk, geriAlinmis(true), nil, true},
		{"kaynakta olmayan göç hiç uygulanmamış", taban, geriAlinmis(true), []string{ikinci}, false},
	} {
		p, err := Ayristir(ham(t, d.m))
		if err != nil {
			t.Errorf("%s: %v", d.ad, err)
			continue
		}
		g := p.Urunler[0].Gocler
		kalan, err := g.Kalan(d.surum)
		var surumler []string
		for _, x := range kalan {
			surumler = append(surumler, x.Surum)
		}
		if (err != nil) != d.hata || !slices.Equal(surumler, d.kalan) {
			t.Errorf("%s: %v, %v", d.ad, surumler, err)
		}
		if g.Tamam(d.surum) != (!d.hata && len(d.kalan) == 0) {
			t.Errorf("%s: tamam %v", d.ad, g.Tamam(d.surum))
		}
	}
	p, _ := Ayristir(ham(t, geriAlinmis(false)))
	if g := p.Urunler[0].Gocler; g.Var() || g.Son() != taban {
		t.Errorf("uygulayacak göçü olmayan yayın: %v %s", g.Var(), g.Son())
	}
	m := aradali()
	gocler(m)["yeni"] = []any{}
	if p, err := Ayristir(ham(t, m)); err != nil || !p.Urunler[0].Gocler.Var() || p.Urunler[0].Gocler.Son() != ilk {
		t.Errorf("yalnız production dalında bekleyen göç de göçtür: %v", err)
	}
}

func TestAradaRet(t *testing.T) {
	for ad, boz := range map[string]func(m map[string]any){
		"taban yok":                         func(m map[string]any) { delete(gocler(m), "taban") },
		"arada yok":                         func(m map[string]any) { delete(gocler(m), "arada") },
		"taban biçimsiz":                    func(m map[string]any) { gocler(m)["taban"] = "42" },
		"taban aradakinden büyük":           func(m map[string]any) { gocler(m)["taban"] = "20261228100000" },
		"özet yok":                          func(m map[string]any) { delete(arada(m, 0), "sha256") },
		"doğrulama yok":                     func(m map[string]any) { delete(arada(m, 0), "dogrulama") },
		"production'ın son göçü bilinmiyor": func(m map[string]any) { gocler(m)["production_son"] = "20261227000000" },
		"aynı göç iki kez": func(m map[string]any) {
			gocler(m)["production_son"] = "20261226040000"
			arada(m, 0)["kaynakta_yok"] = true
			arada(m, 0)["surum"] = "20261228100100"
		},
		"yeni göç kaynakta yok":     func(m map[string]any) { yeniGoc(m, 0)["kaynakta_yok"] = true },
		"yasak göç production'da":   func(m map[string]any) { gocler(m)["yasak"].([]any)[0].(map[string]any)["surum"] = "20261228100000" },
		"yasak göç taban":           func(m map[string]any) { gocler(m)["yasak"].([]any)[0].(map[string]any)["surum"] = "20261226040000" },
		"production'da olmayan göç": func(m map[string]any) { gocler(m)["production_son"] = "20261226040000" },
	} {
		m := aradali()
		boz(m)
		if _, err := Ayristir(ham(t, m)); err == nil {
			t.Errorf("%s: kabul edildi", ad)
		}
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
