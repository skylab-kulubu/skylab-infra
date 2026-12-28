-- Ayrım öncesi ölçüm: salt okur, ürün veritabanına süper kullanıcıyla bağlanarak.
-- Uygulama grubunun adı veritabanının adıyla aynı varsayılır.
\set ON_ERROR_STOP on
SET default_transaction_read_only = on;
SET statement_timeout = '10s';
SELECT 'surum', current_setting('server_version'), current_database(), current_setting('log_line_prefix'), current_setting('lc_messages');
SELECT 'sahip-oldugu-vt', pg_get_userbyid(datdba), count(*), string_agg(datname, ',') FROM pg_database WHERE NOT datistemplate GROUP BY 2;
SELECT 'vt', pg_get_userbyid(datdba), coalesce(datacl::text,'varsayilan') FROM pg_database WHERE datname = current_database();
SELECT 'sema', nspname, pg_get_userbyid(nspowner), coalesce(nspacl::text,'varsayilan') FROM pg_namespace WHERE nspname !~ '^pg_' AND nspname <> 'information_schema';
SELECT 'iliski', n.nspname, pg_get_userbyid(relowner), relkind, count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = relnamespace WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema' AND relkind IN ('r','p','S','v','m','f') GROUP BY 1,2,3,4 ORDER BY 2,3,4;
SELECT 'islev', pg_get_userbyid(proowner), prosecdef, count(*) FROM pg_proc WHERE pronamespace = 'public'::regnamespace GROUP BY 1,2,3;
SELECT 'uzanti', extname, pg_get_userbyid(extowner), extversion FROM pg_extension;
SELECT 'varsayilan-yetki', pg_get_userbyid(defaclrole), defaclobjtype, defaclacl::text FROM pg_default_acl;
SELECT 'yetkili', a.grantee::regrole, c.relkind, count(DISTINCT c.oid) FROM pg_class c, aclexplode(c.relacl) a WHERE c.relnamespace = 'public'::regnamespace AND a.grantee <> c.relowner GROUP BY 1,2,3;
SELECT 'baska-tur', (SELECT count(*) FROM pg_largeobject_metadata), (SELECT count(*) FROM pg_foreign_server), (SELECT count(*) FROM pg_publication), (SELECT count(*) FROM pg_event_trigger), (SELECT count(*) FROM pg_policy);
SELECT 'rol', rolname, rolcanlogin, rolsuper, rolcreaterole, rolcreatedb, rolbypassrls, rolconnlimit, coalesce(rolconfig::text,'-'), (SELECT string_agg(m.roleid::regrole::text, ',') FROM pg_auth_members m WHERE m.member = r.oid) FROM pg_roles r WHERE rolname ~ ('^' || current_database() || '(_|$)');
SELECT 'uye', roleid::regrole, member::regrole FROM pg_auth_members WHERE roleid::regrole::text = current_database();
SELECT 'baglanan', usename, count(*), max(now() - xact_start) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid() GROUP BY 1,2;
SELECT 'hba', type, database, user_name, auth_method FROM pg_hba_file_rules WHERE error IS NULL ORDER BY line_number;
