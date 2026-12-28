-- Rol ayrımının tek denetimi: ayrım, göç işi ve prova aynı dosyayı koşar. Salt okur.
-- Girdi: işlem içinde dbrol.r (uygulama grubu) ve dbrol.gt (göç kayıt tablosu). Her satır 0 olmalı;
-- değilse adları ve sayılarıyla DUR_DENETIM hatası verir. Son satır dosyanın tam okunduğunun işaretidir.
DO $denetim$
DECLARE
  r  text := current_setting('dbrol.r');
  ra text := r || '_a';
  rb text := r || '_b';
  o  text := r || '_owner';
  gt oid  := to_regclass(format('public.%I', current_setting('dbrol.gt')));
  vt oid  := (SELECT oid FROM pg_database WHERE datname = current_database());
  sema oid := 'public'::regnamespace;
  uc oid[]; -- uygulama tarafının üç rolü
  roid oid; ooid oid;
  fazla text := 'TRUNCATE, TRIGGER, REFERENCES'
    || CASE WHEN current_setting('server_version_num')::int >= 170000 THEN ', MAINTAIN' ELSE '' END;
  s record;
  sapma text := '';
BEGIN
  SELECT array_agg(oid) INTO uc FROM pg_roles WHERE rolname IN (r, ra, rb);
  SELECT oid INTO roid FROM pg_roles WHERE rolname = r;
  SELECT oid INTO ooid FROM pg_roles WHERE rolname = o;
  IF ooid IS NULL OR coalesce(cardinality(uc), 0) <> 3 THEN RAISE EXCEPTION 'DUR_ROLLER: dört rolden biri yok'; END IF;
  IF gt IS NULL THEN RAISE EXCEPTION 'DUR_GOC_TABLOSU: public.% yok', current_setting('dbrol.gt'); END IF;

  FOR s IN
    WITH uzanti AS (SELECT classid, objid FROM pg_depend WHERE deptype = 'e'),
    iliski AS (
      SELECT c.oid, c.relkind, c.relowner FROM pg_class c
       WHERE c.relnamespace = sema AND c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S')
         AND (c.oid, 'pg_class'::regclass::oid) NOT IN (SELECT objid, classid FROM uzanti)),
    islev AS (
      SELECT p.oid, p.proowner, p.prosecdef FROM pg_proc p
       WHERE p.pronamespace = sema AND (p.oid, 'pg_proc'::regclass::oid) NOT IN (SELECT objid, classid FROM uzanti)),
    tur AS (
      SELECT t.oid, t.typowner FROM pg_type t
       WHERE t.typnamespace = sema AND (t.oid, 'pg_type'::regclass::oid) NOT IN (SELECT objid, classid FROM uzanti)),
    varsayilan AS (
      SELECT d.defaclobjtype AS tur, a.privilege_type AS hak FROM pg_default_acl d, aclexplode(d.defaclacl) a
       WHERE d.defaclrole = ooid AND d.defaclnamespace = sema AND a.grantee = roid)
    -- 1. Uygulama rolleri: nitelik, üyelik, doğrudan hak
    SELECT 'uygulama-niteligi' AS ad, count(*) AS n FROM pg_roles
     WHERE oid = ANY (uc) AND (rolsuper OR rolcreaterole OR rolcreatedb OR rolreplication OR rolbypassrls)
    UNION ALL SELECT 'grup-girisi', count(*) FROM pg_roles WHERE oid = roid AND rolcanlogin
    UNION ALL SELECT 'giris-ayari', count(*) FROM pg_roles
     WHERE rolname IN (ra, rb) AND NOT coalesce('role=' || r = ANY (rolconfig), false)
    UNION ALL SELECT 'fazla-uyelik', count(*) FROM pg_auth_members
     WHERE member = ANY (uc) AND NOT (roleid = roid AND member <> roid)
    UNION ALL SELECT 'eksik-uyelik', 2 - count(DISTINCT member) FILTER (WHERE set_option) FROM pg_auth_members
     WHERE roleid = roid AND member = ANY (uc)
    UNION ALL SELECT 'uye-yonetir', count(*) FROM pg_auth_members
     WHERE roleid = roid AND member = ANY (uc) AND admin_option
    UNION ALL SELECT 'gruba-yabanci-uye', count(*) FROM pg_auth_members WHERE roleid = roid AND member <> ALL (uc)
    UNION ALL SELECT 'giris-dogrudan-hak', count(*) FROM pg_shdepend
     WHERE deptype = 'a' AND refclassid = 'pg_authid'::regclass AND refobjid = ANY (uc) AND refobjid <> roid
       AND classid <> 'pg_auth_members'::regclass AND dbid IN (0, vt)
    -- 2. Uygulama rolleri şemayı değiştiremez
    UNION ALL SELECT 'uygulama-nesnesi', count(*) FROM pg_shdepend
     WHERE deptype = 'o' AND refclassid = 'pg_authid'::regclass AND refobjid = ANY (uc) AND dbid IN (0, vt)
    UNION ALL SELECT 'uygulama-create', count(*) FROM unnest(uc) u
     WHERE has_schema_privilege(u, sema, 'CREATE') OR has_database_privilege(u, vt, 'CREATE')
    UNION ALL SELECT 'uygulama-sahibe-gecer', count(*) FROM unnest(uc) u WHERE pg_has_role(u, ooid, 'MEMBER')
    UNION ALL SELECT 'fazla-tablo-hakki', count(*) FROM iliski
     WHERE CASE WHEN relkind <> 'S' THEN has_table_privilege(roid, oid, fazla) OR has_any_column_privilege(roid, oid, 'REFERENCES') ELSE false END
    UNION ALL SELECT 'goc-kaydi-yazilir', (has_table_privilege(roid, gt, 'DELETE') OR has_any_column_privilege(roid, gt, 'INSERT, UPDATE'))::int
    UNION ALL SELECT 'sahip-yetkili-islev', count(*) FROM islev WHERE prosecdef
    UNION ALL SELECT 'baska-sema', count(*) FROM pg_namespace WHERE nspname !~ '^pg_' AND nspname NOT IN ('public', 'information_schema')
    -- 3. Sahip rolü her şeyin sahibi, girişi kapalı
    UNION ALL SELECT 'veritabani-sahibi', count(*) FROM pg_database WHERE oid = vt AND datdba <> ooid
    UNION ALL SELECT 'iliski-sahibi', count(*) FROM iliski WHERE relowner <> ooid
    UNION ALL SELECT 'islev-sahibi', count(*) FROM islev WHERE proowner <> ooid
    UNION ALL SELECT 'tur-sahibi', count(*) FROM tur WHERE typowner <> ooid
    UNION ALL SELECT 'sahip-niteligi', count(*) FROM pg_roles
     WHERE oid = ooid AND (rolsuper OR rolcreaterole OR rolcreatedb OR rolreplication OR rolbypassrls)
    UNION ALL SELECT 'sahip-girisi-acik', count(*) FROM pg_roles WHERE oid = ooid AND rolcanlogin
    UNION ALL SELECT 'sahip-oturumu', count(*) FROM pg_stat_activity WHERE usesysid = ooid
    UNION ALL SELECT 'sahip-uyeligi', count(*) FROM pg_auth_members WHERE roleid = ooid OR member = ooid
    -- 4. Uygulama işini yapabilir, yeni nesnelerde de
    UNION ALL SELECT 'baglanamaz', count(*) FROM unnest(uc) u
     WHERE NOT (has_database_privilege(u, vt, 'CONNECT') AND has_schema_privilege(u, sema, 'USAGE'))
    UNION ALL SELECT 'tablo-hakki-eksik', count(*) FROM iliski
     WHERE relkind IN ('r', 'p') AND oid <> gt AND NOT (has_table_privilege(roid, oid, 'SELECT')
       AND has_table_privilege(roid, oid, 'INSERT') AND has_table_privilege(roid, oid, 'UPDATE')
       AND has_table_privilege(roid, oid, 'DELETE'))
    UNION ALL SELECT 'okunamaz', count(*) FROM iliski
     WHERE CASE WHEN relkind <> 'S' THEN NOT has_table_privilege(roid, oid, 'SELECT') ELSE false END
    UNION ALL SELECT 'sira-hakki-eksik', count(*) FROM iliski
     WHERE CASE WHEN relkind = 'S' THEN NOT has_sequence_privilege(roid, oid, 'USAGE') ELSE false END
    UNION ALL SELECT 'islev-calismaz', count(*) FROM islev WHERE NOT has_function_privilege(roid, oid, 'EXECUTE')
    UNION ALL SELECT 'varsayilan-hak-eksik', count(*) FROM (VALUES ('r'::"char", 'SELECT'), ('r', 'INSERT'),
       ('r', 'UPDATE'), ('r', 'DELETE'), ('S', 'USAGE')) AS b(tur, hak)
     WHERE NOT EXISTS (SELECT FROM varsayilan v WHERE v.tur = b.tur AND v.hak = b.hak)
  LOOP
    IF s.n <> 0 THEN sapma := sapma || ' ' || s.ad || '=' || s.n; END IF;
  END LOOP;
  IF sapma <> '' THEN RAISE EXCEPTION 'DUR_DENETIM:%', sapma; END IF;
END
$denetim$;
SET LOCAL dbrol.denetim_tam = 'evet';
