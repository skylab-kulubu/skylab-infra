//go:build tumlesik

package veritabani

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/gorev"
)

// teshisKur teşhis rolünü depodaki dosyayla kurar.
func teshisKur(t *testing.T, i *Istemci) {
	t.Helper()
	b, err := os.ReadFile("teshis-rolu.sql")
	if err != nil {
		t.Fatal(err)
	}
	yaz(t, i, string(b))
}

// Teşhis sorgusu kendi giriş rolüyle, salt okur ve tek deyim olarak koşar. Buradaki sorguların çoğunu tanımın denetimi zaten
// reddeder (gorev.Oku); bu sınama rolün onsuz da durdurduğunu gösterir.
func TestTumlesikTeshis(t *testing.T) {
	i := gercek(t)
	sifirla(t, i)
	yaz(t, i, `DO $$ BEGIN IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'skylab_teshis') THEN
  DROP OWNED BY skylab_teshis; DROP ROLE skylab_teshis;
END IF; END $$;`)
	if _, err := i.Teshis(t.Context(), db, "SELECT 'a', 1"); !errors.Is(err, ErrTeshisRolu) {
		t.Fatalf("rol yokken: %v", err)
	}
	teshisKur(t, i)
	teshisKur(t, i) // yeniden koşulabilir
	l, err := i.Teshis(t.Context(), db, "SELECT 'satir', count(*) FROM mail_queue\nUNION ALL SELECT 'rol', (session_user = 'skylab_teshis' AND current_user = 'skylab_teshis')::int -- son")
	if err != nil || !slices.Equal(l, []string{"satir 1000", "rol 1"}) {
		t.Fatalf("%q %v", l, err)
	}
	if l, err := i.Teshis(t.Context(), db, "SELECT id, 1 FROM mail_queue"); err != nil || len(l) != 50 {
		t.Errorf("%d satır, %v", len(l), err)
	}
	yaz(t, i, `CREATE TABLE sonradan (id bigint);
CREATE FUNCTION yazan() RETURNS bigint LANGUAGE sql AS 'INSERT INTO mail_task_links VALUES (2) RETURNING id';
CREATE EXTENSION IF NOT EXISTS dblink;
SELECT lo_from_bytea(424242, 'x') WHERE NOT EXISTS (SELECT FROM pg_largeobject_metadata WHERE oid = 424242);`)
	t.Cleanup(func() { yaz(t, i, "SELECT lo_unlink(424242);") })
	for ad, sql := range map[string]string{
		"yazan işlev":           "SELECT 'a', yazan()",
		"yazan deyim":           "INSERT INTO mail_task_links VALUES (2) RETURNING 'a', id",
		"yazan WITH":            "WITH x AS (DELETE FROM mail_task_links RETURNING id) SELECT 'a', id FROM x",
		"sonradan eklenen":      "SELECT 'a', count(*) FROM sonradan",
		"parola özetleri":       "SELECT 'a', length(rolpassword) FROM pg_authid",
		"parola özetleri, eski": "SELECT 'a', length(passwd) FROM pg_shadow",
		"giriş kuralları":       "SELECT 'a', count(*) FROM pg_hba_file_rules",
		"ayar dosyaları":        "SELECT 'a', count(*) FROM pg_file_settings",
		"dış sunucu parolası":   "SELECT 'a', count(umoptions) FROM pg_user_mapping",
		"abonelik bağlantısı":   "SELECT 'a', count(subconninfo) FROM pg_subscription",
		"sunucu dosyası":        "SELECT 'a', length(pg_read_file('/etc/passwd'))",
		"dosyadan nesne":        "SELECT 'a', lo_import('/etc/passwd')",
		"büyük nesne":           "SELECT 'a', length(lo_get(424242))",
		"ikinci bağlantı":       "SELECT 'a', x FROM dblink('dbname=skynotify user=postgres', 'SELECT 1') AS y(x int)",
		"ikinci bağlantı, sır":  "SELECT 'a', x FROM dblink('dbname=skynotify user=postgres password=x', 'SELECT 1') AS y(x int)",
		"rol değiştirme":        "SELECT 'a', set_config('role', 'postgres', true)",
		"oturum değiştirme":     "SELECT 'a', set_config('session_authorization', 'postgres', true)",
		"oturum kapatma":        "SELECT 'a', count(pg_terminate_backend(pid)) FROM pg_stat_activity WHERE usename = 'postgres'",
		"rol komutu":            "SET ROLE postgres",
		"kabuk":                 "COPY mail_queue TO PROGRAM 'true'",
		"ikinci deyim":          "SELECT 'a', 1; COMMIT; CREATE TABLE public.sizan();",
		"bloğu kapatıp":         "SELECT 'a', 1; END $$; COMMIT; CREATE TABLE public.sizan(); DO $$ BEGIN PERFORM 1",
		"dizeyi kapatıp":        "SELECT 'a', 1'; COMMIT; CREATE TABLE public.sizan(); SELECT '1",
		"olmayan tablo":         "SELECT 'a', count(*) FROM yok",
	} {
		if l, err := i.Teshis(t.Context(), db, sql); !errors.Is(err, ErrSorgu) {
			t.Errorf("%s: %q %v", ad, l, err)
		}
	}
	b, err := yazan(t, i, "SELECT (SELECT count(*) FROM mail_task_links) || ' ' || (SELECT count(*) FROM pg_class WHERE relname = 'sizan');").Output()
	if err != nil || strings.TrimSpace(string(b)) != "1 0" {
		t.Fatalf("teşhis yazdı: %q %v", b, err)
	}

	// Fazla yetkili rolle hiçbir sorgu koşmaz.
	for ad, d := range map[string][2]string{
		"nitelik":         {"ALTER ROLE skylab_teshis SUPERUSER", "ALTER ROLE skylab_teshis NOSUPERUSER"},
		"parola":          {"ALTER ROLE skylab_teshis PASSWORD 'x'", "ALTER ROLE skylab_teshis PASSWORD NULL"},
		"uyelik":          {"GRANT pg_read_all_data TO skylab_teshis", "REVOKE pg_read_all_data FROM skylab_teshis"},
		"sahiplik":        {"ALTER TABLE sonradan OWNER TO skylab_teshis", "ALTER TABLE sonradan OWNER TO postgres"},
		"sistem":          {"GRANT SELECT ON pg_authid TO skylab_teshis", "REVOKE SELECT ON pg_authid FROM skylab_teshis"},
		"sistem, herkese": {"GRANT SELECT ON pg_authid TO PUBLIC", "REVOKE SELECT ON pg_authid FROM PUBLIC"},
		"yazma":           {"GRANT INSERT ON mail_queue TO skylab_teshis", "REVOKE INSERT ON mail_queue FROM skylab_teshis"},
		"islev":           {"CREATE FUNCTION sahibiyle() RETURNS bigint LANGUAGE sql SECURITY DEFINER AS 'SELECT 1::bigint'", "DROP FUNCTION sahibiyle()"},
		"her şeyi yazar":  {"GRANT UPDATE ON mail_queue TO PUBLIC", "REVOKE UPDATE ON mail_queue FROM PUBLIC"},
	} {
		yaz(t, i, d[0]+";")
		if _, err := i.Teshis(t.Context(), db, "SELECT 'a', 1"); !errors.Is(err, ErrTeshisRolu) {
			t.Errorf("%s: %v", ad, err)
		} else {
			t.Logf("%s: %v", ad, err)
		}
		yaz(t, i, d[1]+";")
	}
	if l, err := i.Teshis(t.Context(), db, "SELECT 'a', 1"); err != nil || !slices.Equal(l, []string{"a 1"}) {
		t.Errorf("rol yeniden darken: %q %v", l, err)
	}
}

// Depodaki teşhis görevi gerçek Postgres'te koşar ve çıktısı tanımına uyar.
func TestTumlesikTeshisGorevi(t *testing.T) {
	i := gercek(t)
	sifirla(t, i)
	teshisKur(t, i)
	g, err := gorev.Oku("../../"+gorev.Dizin, "skynotify-veritabani")
	if err != nil {
		t.Fatal(err)
	}
	if g.Veritabani != db {
		t.Fatalf("veritabanı %s", g.Veritabani)
	}
	bak := func(bek ...gorev.Deger) {
		t.Helper()
		l, err := i.Teshis(t.Context(), g.Veritabani, g.Metin)
		if err != nil {
			t.Fatal(err)
		}
		d, err := g.Degerler(l)
		if err != nil {
			t.Fatalf("%q: %v", l, err)
		}
		for _, b := range bek {
			if !slices.Contains(d, b) {
				t.Errorf("%v yok: %v", b, d)
			}
		}
	}
	bak(gorev.Deger{Ad: "tablo-sayisi", Deger: "3"}, gorev.Deger{Ad: "gecersiz-indeks", Deger: "0"}, gorev.Deger{Ad: "indeks-durumu", Deger: "temiz"})
	yaz(t, i, "CREATE INDEX i1 ON mail_queue (durum); UPDATE pg_index SET indisvalid = false WHERE indexrelid = 'i1'::regclass;")
	bak(gorev.Deger{Ad: "gecersiz-indeks", Deger: "1"}, gorev.Deger{Ad: "indeks-durumu", Deger: "bozuk"})
}
