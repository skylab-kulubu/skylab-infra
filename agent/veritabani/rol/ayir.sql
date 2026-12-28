-- Sahipliği girişi kapalı <r>_owner rolüne taşır; <r>, <r>_a, <r>_b yalnız okur ve yazar.
-- db-rol.sh akışıyla koşulur: bu dosya COMMIT içermez, akış sonuna denetim.sql ile COMMIT'i ekler.
-- Denetim tutmazsa işlem bütünüyle geri alınır; tek başına koşulursa da hiçbir şey kalmaz.
-- Son satır dosyanın tam okunduğunun işaretidir; akış onu COMMIT'ten önce arar.
\set ON_ERROR_STOP on
SELECT :'r' || '_a' AS ra, :'r' || '_b' AS rb, :'r' || '_owner' AS o, current_database() AS db \gset
BEGIN;
SET LOCAL lock_timeout = '800ms';
SET LOCAL statement_timeout = '5s';
SET LOCAL search_path = pg_catalog;
SET LOCAL dbrol.r = :'r';
SET LOCAL dbrol.gt = :'gt';

-- Yalnız denetimin sonradan yakalayamayacağı ön koşullar.
DO $onkosul$
DECLARE
  r text := current_setting('dbrol.r');
  n int;
BEGIN
  IF (SELECT count(*) FROM pg_roles WHERE rolname IN (r, r || '_a', r || '_b')) <> 3 THEN
    RAISE EXCEPTION 'DUR_ROLLER: %, %_a, %_b üçü de olmalı', r, r, r;
  END IF;
  IF to_regclass(format('public.%I', current_setting('dbrol.gt'))) IS NULL THEN
    RAISE EXCEPTION 'DUR_GOC_TABLOSU: public.% yok', current_setting('dbrol.gt');
  END IF;
  -- REASSIGN OWNED, rolün sahibi olduğu öteki veritabanlarını da taşır.
  SELECT count(*) INTO n FROM pg_database
   WHERE pg_get_userbyid(datdba) IN (r, r || '_a', r || '_b', r || '_owner') AND datname <> current_database();
  IF n > 0 THEN
    RAISE EXCEPTION 'DUR_BASKA_VERITABANI: % veritabanı daha bu rollerin', n;
  END IF;
END
$onkosul$;

SELECT format('CREATE ROLE %I NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS', :'o')
 WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = :'o') \gexec
REASSIGN OWNED BY :"r", :"ra", :"rb" TO :"o";

-- PUBLIC'in hakkı kaldırılmış veritabanında sahip olmayan rol bu satır olmadan bağlanamaz.
GRANT CONNECT ON DATABASE :"db" TO :"r";
REVOKE CREATE ON DATABASE :"db" FROM PUBLIC, :"r";
REVOKE CREATE ON SCHEMA public FROM PUBLIC, :"r";
GRANT USAGE, CREATE ON SCHEMA public TO :"o";
GRANT USAGE ON SCHEMA public TO :"r";

GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO :"r";
REVOKE INSERT, UPDATE, DELETE ON TABLE public.:"gt" FROM :"r";
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO :"r";

ALTER DEFAULT PRIVILEGES FOR ROLE :"o" IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO :"r";
ALTER DEFAULT PRIVILEGES FOR ROLE :"o" IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO :"r";
SET LOCAL dbrol.ayir_tam = 'evet';
