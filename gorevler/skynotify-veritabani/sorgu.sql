-- Her satır bir çıktıdır: gorev.json'daki adı ve değeri.
WITH tablo AS (
  SELECT c.oid
  FROM pg_class c
  JOIN pg_namespace n ON n.oid = c.relnamespace
  WHERE c.relkind IN ('r', 'p') AND n.nspname NOT IN ('pg_catalog', 'information_schema')
), indeks AS (
  SELECT count(*) FILTER (WHERE NOT i.indisvalid) AS gecersiz
  FROM pg_index i
  JOIN tablo t ON t.oid = i.indrelid
)
SELECT 'tablo-sayisi', count(*)::text FROM tablo
UNION ALL
SELECT 'boyut-mb', (coalesce(sum(pg_total_relation_size(oid)), 0) / 1048576)::bigint::text FROM tablo
UNION ALL
SELECT 'gecersiz-indeks', gecersiz::text FROM indeks
UNION ALL
SELECT 'indeks-durumu', CASE WHEN gecersiz = 0 THEN 'temiz' ELSE 'bozuk' END FROM indeks
