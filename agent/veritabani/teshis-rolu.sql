-- Teşhis görevlerinin giriş rolü: onaylı bir teşhis sorgusu (gorevler/<ad>/sorgu.sql) bu rolle koşar.
--
-- Sorgulanacak her ürün veritabanında bir kez, süper kullanıcıyla koşulur; yeniden koşulabilir:
--   psql -v ON_ERROR_STOP=1 -1 -d <veritabanı> -f teshis-rolu.sql
-- Ajan rolü kurmaz. Her sorgudan önce ona bakar; buradakinden fazla yetkisi varsa sorguyu koşmaz.
--
-- Parolası yoktur: ağdan giremez, yalnız Postgres kabının içindeki yerel soketten girer. Yetkisi ürünün şemasını okumaktır.
-- Sonradan eklenen bir tabloyu göremez; o tablo sorgulanacaksa dosya yeniden koşulur.
DO $$
BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'skylab_teshis') THEN
    CREATE ROLE skylab_teshis;
  END IF;
  EXECUTE format('GRANT CONNECT ON DATABASE %I TO skylab_teshis', current_database());
END
$$;
ALTER ROLE skylab_teshis LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION NOBYPASSRLS
  CONNECTION LIMIT 2 PASSWORD NULL;
ALTER ROLE skylab_teshis SET default_transaction_read_only = on;
GRANT USAGE ON SCHEMA public TO skylab_teshis;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO skylab_teshis;
