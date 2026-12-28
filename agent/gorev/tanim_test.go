package gorev

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const (
	betikJSON  = `{"surum": 1, "aciklama": "Deneme.", "kip": "betik", "sirlar": ["anahtar"], "sure_dk": 5, "cikti": [{"ad": "silinen"}, {"ad": "durum", "sinif": ["temiz", "bozuk"]}]}`
	teshisJSON = `{"surum": 1, "aciklama": "Deneme.", "kip": "teshis", "veritabani": "skynotify", "cikti": [{"ad": "tablo-sayisi"}]}`
)

// yaz bir görev dizini kurar; dosyalar ad, içerik çiftleridir.
func yaz(t *testing.T, dosyalar ...string) string {
	t.Helper()
	kok := t.TempDir()
	if err := os.Mkdir(filepath.Join(kok, "olgu"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(dosyalar); i += 2 {
		if err := os.WriteFile(filepath.Join(kok, "olgu", dosyalar[i]), []byte(dosyalar[i+1]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return kok
}

func TestOku(t *testing.T) {
	b, err := Oku(yaz(t, "gorev.json", betikJSON, "betik.sh", "echo silinen 3\n"), "olgu")
	if err != nil || b.Ad != "olgu" || b.Kip != Betik || b.Metin != "echo silinen 3\n" || len(b.Ozet) != 64 {
		t.Fatalf("%+v %v", b, err)
	}
	if x, err := Oku(yaz(t, "gorev.json", teshisJSON, "sorgu.sql", "SELECT 'tablo-sayisi', 1"), "olgu"); err != nil || x.Veritabani != "skynotify" {
		t.Fatalf("%+v %v", x, err)
	}
	// Özet iki dosyayı da kapsar; aralarındaki sınır kaydırılamaz.
	for ad, l := range map[string][]string{
		"betik başka":  {"gorev.json", betikJSON, "betik.sh", "echo silinen 4\n"},
		"tanım başka":  {"gorev.json", strings.Replace(betikJSON, "Deneme", "Deney", 1), "betik.sh", "echo silinen 3\n"},
		"sınır kaymış": {"gorev.json", betikJSON + "\n", "betik.sh", "echo silinen 3\n"},
	} {
		if x, err := Oku(yaz(t, l...), "olgu"); err != nil || x.Ozet == b.Ozet {
			t.Errorf("%s: özet %s, %v", ad, x.Ozet, err)
		}
	}
}

func TestOkuDurur(t *testing.T) {
	uzun := strings.Repeat("a", 25)
	degis := func(kaynak, eski, yeni string) []string {
		if !strings.Contains(kaynak, eski) {
			t.Fatalf("%q yok", eski)
		}
		if kaynak == betikJSON {
			return []string{"gorev.json", strings.Replace(kaynak, eski, yeni, 1), "betik.sh", "true\n"}
		}
		return []string{"gorev.json", strings.Replace(kaynak, eski, yeni, 1), "sorgu.sql", "SELECT 1"}
	}
	sql := func(s string) []string { return []string{"gorev.json", teshisJSON, "sorgu.sql", s} }
	betik := func(s string) []string { return []string{"gorev.json", betikJSON, "betik.sh", s} }
	for ad, l := range map[string][]string{
		"tanım yok":                {"betik.sh", "true\n"},
		"betik yok":                {"gorev.json", betikJSON},
		"betik yerine sorgu":       {"gorev.json", betikJSON, "sorgu.sql", "SELECT 1"},
		"fazla dosya":              {"gorev.json", betikJSON, "betik.sh", "true\n", "ek.sh", "true\n"},
		"boş betik":                betik(" \n"),
		"satırbaşı":                betik("true\r\n"),
		"yön değiştiren":           betik("echo \u202e1\n"),
		"görünmeyen boşluk":        betik("echo\u200b 1\n"),
		"bozuk UTF-8":              betik("echo \xff\n"),
		"çok büyük":                betik(strings.Repeat("#", enBuyukDosya+1)),
		"bilinmeyen alan":          degis(betikJSON, `"surum": 1`, `"surum": 1, "host": "x"`),
		"büyük harfli anahtar":     degis(betikJSON, `"kip"`, `"Kip"`),
		"çift anahtar":             degis(betikJSON, `"kip": "betik"`, `"kip": "teshis", "kip": "betik"`),
		"fazladan veri":            degis(betikJSON, `]}]}`, `]}]} {}`),
		"sürüm 2":                  degis(betikJSON, `"surum": 1`, `"surum": 2`),
		"açıklama boş":             degis(betikJSON, "Deneme.", " "),
		"açıklama iki satır":       degis(betikJSON, "Deneme.", `a\nb`),
		"açıklama uzun":            degis(betikJSON, "Deneme.", strings.Repeat("a", enUzunAnlatim+1)),
		"kip başka":                degis(betikJSON, `"kip": "betik"`, `"kip": "sql"`),
		"süre yok":                 degis(betikJSON, `"sure_dk": 5, `, ""),
		"süre uzun":                degis(betikJSON, `"sure_dk": 5`, `"sure_dk": 31`),
		"betikte veritabanı":       degis(betikJSON, `"sure_dk"`, `"veritabani": "core", "sure_dk"`),
		"sır adında yol":           degis(betikJSON, `"anahtar"`, `"../core"`),
		"aynı sır iki kez":         degis(betikJSON, `"anahtar"`, `"anahtar", "anahtar"`),
		"altı sır":                 degis(betikJSON, `"anahtar"`, `"a","b","c","d","e","f"`),
		"çıktı yok":                degis(betikJSON, `[{"ad": "silinen"}, {"ad": "durum", "sinif": ["temiz", "bozuk"]}]`, `[]`),
		"aynı çıktı iki kez":       degis(betikJSON, `"ad": "durum"`, `"ad": "silinen"`),
		"uzun çıktı adı":           degis(betikJSON, `"silinen"`, `"`+uzun+`"`),
		"sınıfta boşluk":           degis(betikJSON, `"temiz"`, `"cok temiz"`),
		"boş sınıf listesi":        degis(betikJSON, `["temiz", "bozuk"]`, `[]`),
		"teşhiste sır":             degis(teshisJSON, `"cikti"`, `"sirlar": ["a"], "cikti"`),
		"teşhiste süre":            degis(teshisJSON, `"cikti"`, `"sure_dk": 1, "cikti"`),
		"veritabanı biçimsiz":      degis(teshisJSON, `"skynotify"`, `"sky notify"`),
		"teşhis rol değiştirir":    sql("SELECT set_config('role', 'x', true)"),
		"büyük harfle":             sql("SELECT SET_CONFIG('role', 'x', true)"),
		"kaçışla":                  sql(`SELECT U&"\0073et_config"('role', 'x', true)`),
		"metinden sorgu":           sql("SELECT query_to_xml('SELECT 1', true, true, '')"),
		"parola özetleri":          sql("SELECT 'a', length(rolpassword) FROM pg_authid"),
		"parola özetleri, görünüm": sql(`SELECT 'a', length(passwd) FROM "pg_shadow"`),
		"abonelik bağlantısı":      sql("SELECT 'a', length(subconninfo) FROM pg_subscription"),
		"dış sunucu parolası":      sql("SELECT 'a', count(*) FROM pg_user_mappings"),
		"metinden sorgu, ts_stat":  sql("SELECT * FROM ts_stat('SELECT 1')"),
	} {
		if x, err := Oku(yaz(t, l...), "olgu"); err == nil {
			t.Errorf("%s: kabul edildi: %+v", ad, x)
		}
	}
	for _, ad := range []string{"", "..", "../olgu", "Olgu", "yok", "olgu/"} {
		if _, err := Oku(yaz(t, betik("true\n")...), ad); err == nil {
			t.Errorf("ad %q kabul edildi", ad)
		}
	}
	// Sembolik bağ: betik depo dışını gösteremez.
	kok := yaz(t, "gorev.json", betikJSON)
	dis := filepath.Join(t.TempDir(), "dis.sh")
	if err := errors.Join(os.WriteFile(dis, []byte("true\n"), 0o644), os.Symlink(dis, filepath.Join(kok, "olgu", "betik.sh"))); err != nil {
		t.Fatal(err)
	}
	if _, err := Oku(kok, "olgu"); err == nil {
		t.Error("sembolik bağ kabul edildi")
	}
}

func TestDegerler(t *testing.T) {
	x := Tanim{Cikti: []Cikti{{Ad: "silinen"}, {Ad: "durum", Sinif: []string{"temiz", "bozuk"}}}}
	for _, d := range []struct {
		satirlar []string
		bek      []Deger
		uyar     bool
	}{
		{[]string{"durum temiz", "", "silinen 0"}, []Deger{{"silinen", "0"}, {"durum", "temiz"}}, true},
		{[]string{"silinen 123456789", "durum bozuk"}, []Deger{{"silinen", "123456789"}, {"durum", "bozuk"}}, true},
		{[]string{"silinen 3"}, []Deger{{"silinen", "3"}}, false},
		{[]string{"silinen 3", "durum temiz", "ad Ali"}, []Deger{{"silinen", "3"}, {"durum", "temiz"}}, false},
		{[]string{"silinen 3", "silinen 4", "durum temiz"}, []Deger{{"silinen", "3"}, {"durum", "temiz"}}, false},
		{[]string{"silinen 5321234567", "durum temiz"}, []Deger{{"durum", "temiz"}}, false},
		{[]string{"silinen -1", "durum orta"}, nil, false},
		{[]string{"silinen 03", "durum  temiz"}, nil, false},
		{[]string{"silinen 3.5", "durum temiz "}, nil, false},
		{nil, nil, false},
	} {
		l, err := x.Degerler(d.satirlar)
		if !reflect.DeepEqual(l, d.bek) || (err == nil) != d.uyar || err != nil && !errors.Is(err, ErrCikti) {
			t.Errorf("%q: %v, %v", d.satirlar, l, err)
		}
	}
}
