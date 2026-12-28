package gorev

import (
	"os"
	"strings"
	"testing"
)

func TestSorguDenetle(t *testing.T) {
	depodaki, err := os.ReadFile("../../" + Dizin + "/skynotify-veritabani/sorgu.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		string(depodaki),
		"SELECT 'bekleyen', count(*) FROM mail_queue WHERE durum = 'pg_authid; it''s /* bekliyor */ -- $$'",
		"-- pg_authid /* \nselect 'eski', count(DISTINCT q.id) from public.mail_queue q where q.created_at < now() - interval '1 day' -- pg_shadow\n",
		"WITH son AS (SELECT max(id) AS id FROM mail_queue) SELECT 'son', CASE WHEN id > 1.5 THEN 'var' ELSE 'yok' END FROM son",
		"SELECT relname, n_dead_tup::bigint FROM pg_stat_user_tables",
		"SELECT 'boyut', pg_database_size(current_database()) / 1048576",
	} {
		if err := sorguDenetle(s); err != nil {
			t.Errorf("%v: %s", err, s)
		}
	}
	for ad, s := range map[string]string{
		"parola özetleri":        "SELECT 'a', length(rolpassword) FROM pg_authid",
		"büyük harfle":           "SELECT 'a', count(*) FROM PG_SHADOW",
		"şemasıyla":              "SELECT 'a', count(*) FROM pg_catalog.pg_class",
		"tırnaklı ad":            `SELECT 'a', count(*) FROM "pg_authid"`,
		"kaçışlı ad":             `SELECT 'a', count(*) FROM U&"\0070g_authid"`,
		"tablo deyimi":           "WITH x AS (TABLE pg_authid) SELECT 'a', count(*) FROM x",
		"dış sunucu parolası":    "SELECT 'a', count(*) FROM pg_user_mappings",
		"giriş kuralları":        "SELECT 'a', count(*) FROM pg_hba_file_rules",
		"ayar dosyaları":         "SELECT 'a', count(*) FROM pg_file_settings",
		"abonelik bağlantısı":    "SELECT 'a', length(subconninfo) FROM pg_subscription",
		"öbür oturumlar":         "SELECT 'a', count(*) FROM pg_stat_activity",
		"sütun istatistiği":      "SELECT 'a', most_common_vals FROM pg_stats",
		"bilgi şeması":           "SELECT 'a', count(*) FROM information_schema.tables",
		"sunucu dosyası":         "SELECT 'a', length(pg_read_file('/etc/passwd'))",
		"büyük nesne":            "SELECT 'a', length(lo_get(1))",
		"büyük nesne, boşlukla":  "SELECT 'a', length(lo_get -- \n (1))",
		"dosyadan nesne":         "SELECT 'a', lo_import('/etc/passwd')",
		"ikinci bağlantı":        "SELECT 'a', x FROM dblink('dbname=core', 'SELECT 1') AS t",
		"rol değiştirme":         "SELECT 'a', set_config('role', 'postgres', true)",
		"metinden sorgu":         "SELECT 'a', query_to_xml('SELECT 1', true, true, '')",
		"metinden sorgu, ikinci": "SELECT 'a', count(*) FROM ts_stat('SELECT 1')",
		"ürünün işlevi":          "SELECT 'a', kullanici_sil(1)",
		"şemasıyla işlev":        "SELECT 'a', public.count(1)",
		"nokta ile işlev":        "SELECT 'a', ('/etc/passwd'::text).dosya_oku",
		"kabuk":                  "COPY mail_queue TO PROGRAM 'true'",
		"yazan deyim":            "INSERT INTO mail_queue VALUES (1)",
		"ikinci deyim":           "SELECT 'a', 1; DROP TABLE mail_queue",
		"dolarlı dize":           "SELECT 'a', $$pg_authid$$",
		"kaçışlı dize":           `SELECT 'a', E'b'`,
		"dizede ters bölü":       `SELECT 'a', '\'`,
		"kapanmayan dize":        "SELECT 'a",
		"açıklama":               "SELECT 'a', 1 /* x */",
		"iç içe açıklama":        "SELECT 'a' /* /*/ , 'x */ */ , set_config(chr(114), chr(112), true) -- '\n",
		"iç içe, yıldızla":       "SELECT 'a' /*/*/ , 'x */ */ , set_config(chr(114), chr(112), true) -- '\n",
		"işlecin içinde":         "SELECT 'a', 1 */* x */ 2",
		"ASCII dışı ad":          "SELECT 'a', count(*) FROM ürün",
		"sayıya bitişik ad":      "SELECT 'a', 1from pg_class",
		"yalnız açıklama":        "-- SELECT\n",
	} {
		if err := sorguDenetle(s); err == nil {
			t.Errorf("%s kabul edildi: %s", ad, s)
		} else if strings.Contains(err.Error(), "passwd") {
			t.Errorf("%s: hata sorgunun içeriğini taşıyor: %v", ad, err)
		}
	}
}
