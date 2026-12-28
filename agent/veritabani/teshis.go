package veritabani

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Onaylı teşhis sorgusu kendi giriş rolüyle koşar: yalnız ürünün şemasını okuyabilen, parolasız skylab_teshis
// (teshis-rolu.sql). Oturumun kendisi o roldür; sorgu daha yetkili bir role dönemez. Ajan rolü kurmaz, yalnız denetler.

// psqlTeshis psql'in teşhis rolüyle girenidir: parola verilmez, sorulmaz.
const psqlTeshis = `exec psql -X -q -At -w -v ON_ERROR_STOP=1 -v VERBOSITY=verbose -U skylab_teshis -d "$1" -f -`

// teshisRolu rolün teshis-rolu.sql'dekinden fazla yetkilerinin adlarını verir. Rol yoksa satır yoktur.
const teshisRolu = `SELECT concat_ws(' ', 'rol',
  CASE WHEN NOT r.rolcanlogin OR r.rolsuper OR r.rolcreaterole OR r.rolcreatedb OR r.rolreplication OR r.rolbypassrls THEN 'nitelik' END,
  CASE WHEN r.rolpassword IS NOT NULL THEN 'parola' END,
  CASE WHEN EXISTS (SELECT FROM pg_auth_members m WHERE r.oid IN (m.member, m.roleid)) THEN 'uyelik' END,
  CASE WHEN EXISTS (SELECT FROM pg_shdepend d WHERE d.refclassid = 'pg_authid'::regclass AND d.refobjid = r.oid AND d.deptype = 'o') THEN 'sahiplik' END,
  CASE WHEN EXISTS (SELECT FROM pg_shdepend d WHERE d.refclassid = 'pg_authid'::regclass AND d.refobjid = r.oid AND d.deptype = 'a'
    AND d.dbid = (SELECT oid FROM pg_database WHERE datname = current_database())
    AND (d.classid = 'pg_proc'::regclass OR d.classid = 'pg_class'::regclass AND d.objid < 16384))
    OR has_table_privilege(r.oid, 'pg_authid', 'SELECT') THEN 'sistem' END,
  CASE WHEN EXISTS (SELECT FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f') AND n.nspname !~ '^pg_'
    AND has_table_privilege(r.oid, c.oid, 'INSERT, UPDATE, DELETE')) THEN 'yazma' END,
  CASE WHEN EXISTS (SELECT FROM pg_proc p WHERE p.prosecdef AND p.oid >= 16384 AND has_function_privilege(r.oid, p.oid, 'EXECUTE')) THEN 'islev' END)
FROM pg_authid r WHERE r.rolname = 'skylab_teshis'`

// ErrTeshisRolu: teşhis rolü kurulu değil ya da olması gerekenden yetkili.
var ErrTeshisRolu = errors.New("teşhis rolü kurulu değil ya da yetkisi fazla")

// Teshis onaylı bir teşhis sorgusunu koşar, her satırı "<ilk sütun> <ikinci sütun>" olarak verir. Metin Dogrula'daki gibi tek
// bir okuma imlecidir. Bozuk ya da yetkisiz sorgu ErrSorgu, rolün sorunu ErrTeshisRolu'dur.
func (i *Istemci) Teshis(ctx context.Context, veritabani, sorgu string) ([]string, error) {
	if strings.ContainsRune(sorgu, 0) {
		return nil, errors.New("Postgres: teşhis sorgusunda boş karakter")
	}
	switch l, err := i.oku(ctx, veritabani, teshisRolu); {
	case err != nil:
		return nil, err
	case len(l) != 1 || l[0] != "rol":
		return nil, fmt.Errorf("%w: %.80s", ErrTeshisRolu, strings.Join(l, " "))
	}
	l, err := i.okuRolle(ctx, psqlTeshis, veritabani, `SET LOCAL ajan.sorgu = `+dize(sorgu)+`;
DO $$
DECLARE
  c refcursor;
  ad text;
  deger text;
  satirlar text[] := '{}';
BEGIN
  OPEN c FOR EXECUTE current_setting('ajan.sorgu');
  FOR n IN 1..50 LOOP
    FETCH c INTO ad, deger;
    EXIT WHEN NOT FOUND;
    satirlar := array_append(satirlar, concat(ad, ' ', deger));
  END LOOP;
  PERFORM set_config('ajan.sonuc', array_to_string(satirlar, chr(10)), true);
END
$$;
SELECT current_setting('ajan.sonuc')`)
	if sorgununHatasi(err) {
		return nil, fmt.Errorf("%w: %w", ErrSorgu, err)
	}
	return l, err
}
