//go:build tumlesik

package veritabani

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

const rolleriSil = `ALTER DATABASE skynotify OWNER TO postgres;
DO $$
DECLARE r text;
BEGIN
  FOR r IN SELECT rolname FROM pg_roles WHERE rolname IN ('skynotify_owner', 'skynotify_a', 'skynotify_b', 'skynotify') ORDER BY length(rolname) DESC LOOP
    PERFORM pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = r;
    EXECUTE pg_catalog.format('DROP OWNED BY %I CASCADE', r);
    EXECUTE pg_catalog.format('DROP ROLE %I', r);
  END LOOP;
END
$$;
CREATE SCHEMA IF NOT EXISTS public;`

// ayir bugünkü düzeni (her şeyin sahibi uygulama grubu) kurar ve rolleri geçişte koşacak SQL akışıyla ayırır.
func ayir(t *testing.T, i *Istemci) {
	t.Helper()
	yaz(t, i, rolleriSil)
	t.Cleanup(func() { yaz(t, i, rolleriSil) })
	sifirla(t, i)
	yaz(t, i, `CREATE ROLE skynotify NOLOGIN;
CREATE ROLE skynotify_a LOGIN IN ROLE skynotify PASSWORD 'gecici-deneme-a';
CREATE ROLE skynotify_b LOGIN IN ROLE skynotify PASSWORD 'gecici-deneme-b';
ALTER ROLE skynotify_a SET role = 'skynotify';
ALTER ROLE skynotify_b SET role = 'skynotify';
ALTER DATABASE skynotify OWNER TO skynotify;
ALTER SCHEMA public OWNER TO skynotify;
ALTER TABLE schema_migrations OWNER TO skynotify;
ALTER TABLE mail_queue OWNER TO skynotify;
ALTER TABLE mail_task_links OWNER TO skynotify;`)
	var x *RolSapmasi
	if err := i.RolDenetimi(t.Context(), ayrilmis); !errors.As(err, &x) || x.neden != "dört rolden biri yok" {
		t.Fatalf("ayrımdan önce: %v", err)
	}
	sql, err := exec.Command("bash", "-c", `. rol/db-rol.sh && db_rol_akis ayir skynotify schema_migrations`).Output()
	if err != nil {
		t.Fatal(err)
	}
	cikti, err := yazan(t, i, string(sql)).CombinedOutput()
	if err != nil || !strings.HasSuffix(string(cikti), "DB_ROL_TAMAM ayir\n") {
		t.Fatalf("%v\n%s", err, cikti)
	}
}

func TestTumlesikRolDenetimi(t *testing.T) {
	i := gercek(t)
	ayir(t, i)
	if err := i.RolDenetimi(t.Context(), ayrilmis); err != nil {
		t.Fatal(err)
	}
	for boz, d := range map[string][2]string{
		"CREATE TABLE baskasinin (id bigint)":                 {"DROP TABLE baskasinin", "iliski-sahibi 1"},
		"GRANT CREATE ON SCHEMA public TO skynotify":          {"REVOKE CREATE ON SCHEMA public FROM skynotify", "uygulama-create 3"},
		"GRANT skynotify_owner TO skynotify_a":                {"REVOKE skynotify_owner FROM skynotify_a", "uygulama-sahibe-gecer 1"},
		"GRANT DELETE ON schema_migrations TO skynotify":      {"REVOKE DELETE ON schema_migrations FROM skynotify", "goc-kaydi-yazilir 1"},
		"ALTER ROLE skynotify_owner LOGIN":                    {"ALTER ROLE skynotify_owner NOLOGIN", "sahip-girisi-acik 1"},
		"REVOKE SELECT ON mail_queue FROM skynotify":          {"GRANT SELECT ON mail_queue TO skynotify", "tablo-hakki-eksik 1"},
		"ALTER TABLE schema_migrations RENAME TO baska_kayit": {"ALTER TABLE baska_kayit RENAME TO schema_migrations", "göç kayıt tablosu yok"},
	} {
		yaz(t, i, boz+";")
		err := i.RolDenetimi(t.Context(), ayrilmis)
		var x *RolSapmasi
		if !errors.As(err, &x) || !strings.Contains(err.Error(), d[1]) {
			t.Errorf("%s: %v", boz, err)
		}
		yaz(t, i, d[0]+";")
	}
	if err := i.RolDenetimi(t.Context(), ayrilmis); err != nil {
		t.Fatal(err)
	}
}
