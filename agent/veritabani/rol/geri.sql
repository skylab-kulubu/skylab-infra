-- Ayrımı geri alır: sahiplik uygulama grubuna döner, boşalan <r>_owner silinir. Dağıtım gerekmez.
-- Uygulama iki düzende de çalışır. Göç açılışta koşacaksa kip bundan SONRA apply yapılır.
-- db-rol.sh akışıyla koşulur; COMMIT'i, son satırdaki işareti arayarak akış ekler.
\set ON_ERROR_STOP on
SELECT :'r' || '_owner' AS o \gset
BEGIN;
SET LOCAL lock_timeout = '800ms';
SET LOCAL statement_timeout = '5s';
SET LOCAL search_path = pg_catalog;
SET LOCAL dbrol.r = :'r';

DO $onkosul$
DECLARE
  r text := current_setting('dbrol.r');
BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = r || '_owner') THEN
    RAISE EXCEPTION 'DUR_AYRILMAMIS: %_owner yok; geri alınacak ayrım yok', r;
  END IF;
  IF EXISTS (SELECT FROM pg_roles WHERE rolname = r || '_owner' AND rolcanlogin)
     OR EXISTS (SELECT FROM pg_stat_activity WHERE usename = r || '_owner') THEN
    RAISE EXCEPTION 'DUR_GOC_SURUYOR: %_owner girişi açık ya da oturumu var', r;
  END IF;
  IF EXISTS (SELECT FROM pg_database WHERE pg_get_userbyid(datdba) = r || '_owner' AND datname <> current_database()) THEN
    RAISE EXCEPTION 'DUR_BASKA_VERITABANI: %_owner başka veritabanının da sahibi', r;
  END IF;
END
$onkosul$;

REASSIGN OWNED BY :"o" TO :"r";
ALTER DEFAULT PRIVILEGES FOR ROLE :"o" IN SCHEMA public REVOKE ALL ON TABLES FROM :"r";
ALTER DEFAULT PRIVILEGES FOR ROLE :"o" IN SCHEMA public REVOKE ALL ON SEQUENCES FROM :"r";
REVOKE ALL ON SCHEMA public FROM :"o";
-- Rolün bir nesnesi ya da hakkı kaldıysa bu satır hata verir ve işlem geri alınır.
DROP ROLE :"o";

-- Şema hakkı: grup yeniden veritabanının sahibi; public şeması pg_database_owner'ınsa hakkı oradan gelir ve ayrımın
-- verdiği açık satır kalkar. Hak hiçbir yoldan gelmiyorsa açıkça verilir.
DO $sonuc$
DECLARE
  r text := current_setting('dbrol.r');
BEGIN
  IF (SELECT pg_get_userbyid(nspowner) FROM pg_namespace WHERE nspname = 'public') <> r THEN
    EXECUTE format('REVOKE ALL ON SCHEMA public FROM %I', r);
  END IF;
  IF NOT (has_schema_privilege(r, 'public', 'CREATE') AND has_schema_privilege(r, 'public', 'USAGE')) THEN
    EXECUTE format('GRANT USAGE, CREATE ON SCHEMA public TO %I', r);
  END IF;
  IF (SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = current_database()) <> r THEN
    RAISE EXCEPTION 'DUR_GERI: veritabanının sahibi dönmedi';
  END IF;
END
$sonuc$;
SET LOCAL dbrol.geri_tam = 'evet';
