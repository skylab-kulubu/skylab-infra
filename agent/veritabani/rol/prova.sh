#!/bin/bash
# Rol ayrımının SQL provası: dört ürünün origin/main göç dosyalarıyla, tek kullanımlık PostgreSQL kümesinde.
# Dışarıdan bağlantı ayarı almaz; yalnız kendi dizinindeki Unix soketine bağlanır; bitince kümeyi kapatır ve dizini siler.
#   prova.sh [yerel] [ürün…]      yerel: C (varsayılan) ya da tr_TR.UTF-8; ürün: core skynotify skymail account_center
set -uo pipefail
umask 077
YEREL=C
case ${1:-} in C | tr_TR.UTF-8) YEREL=$1; shift ;; esac
URUNLER=${*:-"core skynotify skymail account_center"}
DIR=$(cd "$(dirname "$0")" && pwd -P)
KOK=${KOK:?ürün klonlarının durduğu dizin}
PG=${PG_BIN:?PostgreSQL programlarının dizini}
TABAN=${GECICI:?geçici dizin}
[[ -x $PG/postgres && -d $TABAN ]] || { echo "DUR: PostgreSQL ya da geçici dizin yok ($PG, $TABAN)"; exit 2; }
unset PGHOST PGPORT PGUSER PGDATABASE PGSERVICE PGPASSFILE PGOPTIONS PGPASSWORD
export LC_ALL=$YEREL TZ=UTC
# shellcheck source=db-rol.sh
. "$DIR/db-rol.sh"

T=$(mktemp -d "$TABAN/dbrol.XXXXXXXX"); SOKET=$T/s; PORT=$((20000 + RANDOM % 20000)); mkdir "$SOKET"
# shellcheck disable=SC2329
temizle() {
  if [[ -f $T/veri/postmaster.pid ]]; then
    "$PG/pg_ctl" -D "$T/veri" -w -t 20 -m fast stop >/dev/null || { echo "DUR: küme durdurulamadı, dizin duruyor: $T"; exit 2; }
  fi
  case $T in "$TABAN"/dbrol.????????) rm -rf -- "$T" ;; esac
}
trap temizle EXIT
trap 'exit 130' INT TERM
"$PG/initdb" -D "$T/veri" -U yonetici -A trust --auth-host=reject --locale="$YEREL" -E UTF8 --no-sync >/dev/null || exit 2
# Sahip girişleri parola ile, ötekiler güvenle: parola süresi ancak böyle sınanır.
{ for u in $URUNLER; do echo "local all deneme_${u}_owner scram-sha-256"; done; echo "local all all trust"; } >|"$T/veri/pg_hba.conf"
"$PG/pg_ctl" -D "$T/veri" -l "$T/pg.log" -o "-k $SOKET -p $PORT -c listen_addresses='' -c shared_buffers=64MB -c fsync=off" -w start >/dev/null || exit 2

GECTI=0; KALDI=0
gecti() { GECTI=$((GECTI + 1)); }
kaldi() { KALDI=$((KALDI + 1)); printf '  KALDI  %s: %s\n' "$R" "$1"; [[ ! -s $T/hata ]] || head -2 "$T/hata"; }
q() { local rol=$1 vt=$2; shift 2; "$PG/psql" -X -qAtw -h "$SOKET" -p "$PORT" -U "$rol" -d "$vt" -v ON_ERROR_STOP=1 -v VERBOSITY=verbose "$@" 2>|"$T/hata"; }
esit() { if [[ $1 == "$2" ]]; then gecti; else kaldi "$3 (beklenen: $2, gelen: $1)"; fi; }
# akis KİP: SQL akışını yönetici olarak koşar; tamam işareti yoksa başarısız.
akis() { local c; c=$(db_rol_akis "$1" "$R" "$GT" | q yonetici "$R") && [[ ${c##*$'\n'} == "DB_ROL_TAMAM $1" ]]; }
olur() { local ad=$1; shift; if "$@" >/dev/null; then : >|"$T/hata"; gecti; else kaldi "$ad"; fi; }
# hata_ver AD BEKLENEN KOMUT…: komut başarısız olmalı ve hatada BEKLENEN geçmeli. Sunucu iletileri yerele göre çevrilir; bu yüzden
# metin değil hata kodu (42501 yetki, 55P03 kilit) ya da kendi DUR_ adımız aranır.
hata_ver() {
  local ad=$1 bek=$2; shift 2
  if "$@" >/dev/null; then : >|"$T/hata"; kaldi "$ad: hata vermedi"; return; fi
  if grep -Fq -- "$bek" "$T/hata"; then gecti; else kaldi "$ad: beklenen hata yok ($bek)"; fi
}
# Parmak izi: rollerin, veritabanının ve şemanın dökümü; döküm başına değişen \restrict satırları hariç.
parmak() {
  if "$PG/pg_dumpall" -h "$SOKET" -p "$PORT" -U yonetici --roles-only >|"$T/roller" 2>|"$T/hata" &&
    "$PG/pg_dump" -h "$SOKET" -p "$PORT" -U yonetici -C -s "$R" >|"$T/sema" 2>|"$T/hata" &&
    grep -q '^CREATE ROLE' "$T/roller" && grep -q '^CREATE TABLE' "$T/sema"; then
    cat "$T/roller" "$T/sema" | grep -v -E '^\\(un)?restrict ' >|"$1"
  else kaldi "parmak izi alınamadı"; echo "yok $1" >|"$1"; fi
}
ayni() { parmak "$T/o2"; if cmp -s "$1" "$T/o2"; then gecti; else : >|"$T/hata"; kaldi "$2 iz bıraktı"; fi; }
dizinle() { local DB_ROL_DIZIN=$1; shift; cp "$DIR"/{ayir,geri,denetim}.sql "$DB_ROL_DIZIN/" && "$@"; }
# eksik KİP: SQL dosyaları boşken ve her satırından kesikken akış "tamam" diyemez.
eksik() {
  local kip=$1 f n i d="$T/eksik" kabul=''
  shift; mkdir -p "$d"
  for f; do
    n=$(grep -c '' "$DIR/$f")
    for ((i = 0; i < n; i++)); do
      cp "$DIR"/{ayir,geri,denetim}.sql "$d/"; awk -v n="$i" 'NR <= n' "$DIR/$f" >|"$d/$f"
      if (DB_ROL_DIZIN=$d; akis "$kip"); then kabul="$kabul $f:$i"; fi
    done
  done
  : >|"$T/hata"; esit "$kabul" '' "eksik dosyayla $kip tamam dedi"
}
bozuk_denet() { # SQL: bozar, denetler, geri alır
  { printf "\\\\set ON_ERROR_STOP on\nBEGIN;\n%s\nSET LOCAL dbrol.r = '%s';\nSET LOCAL dbrol.gt = '%s';\n" "$1" "$R" "$GT"
    cat "$DIR/denetim.sql"; echo 'ROLLBACK;'; } | q yonetici "$R"
}
SINANAN=' '
bozuk() { SINANAN="$SINANAN$1 "; hata_ver "bozuk durum $1" " $1=" bozuk_denet "$2"; }
onkosul() { # AD BEKLENEN BOZ DÜZELT: bozuk düzende ayrım durur ve hiçbir şey değişmez
  olur "$1: hazırlık" q yonetici "$R" -c "$3"
  parmak "$T/o1"; hata_ver "ön koşul $1" "$2" akis ayir; ayni "$T/o1" "$1: duran ayrım"
  olur "$1: düzeltme" q yonetici "$R" -c "$4"
}

urun() {
  R=deneme_$1; DEPO=$2; GDIZIN=$3; GT=$4; DUZEN=$5
  local O=${R}_owner f son='' TB KOL GKOL SHA n t0 t1 bg yon p
  local g0=$GECTI k0=$KALDI
  SHA=$(git -C "$KOK/$DEPO" rev-parse --short=8 origin/main)
  # ── Bugünkü düzen: grup NOLOGIN, iki giriş, giriş oturumu gruba çevirir
  q yonetici postgres -c "CREATE ROLE $R NOLOGIN" -c "CREATE ROLE ${R}_a LOGIN IN ROLE $R" -c "CREATE ROLE ${R}_b LOGIN IN ROLE $R" \
    -c "ALTER ROLE ${R}_a SET role = '$R'" -c "ALTER ROLE ${R}_b SET role = '$R'" -c "CREATE DATABASE $R OWNER $R" || return
  if [[ $DUZEN == kisik ]]; then # PUBLIC'in hakları kaldırılmış veritabanı
    q yonetici "$R" -c "REVOKE ALL ON DATABASE $R FROM PUBLIC" -c "GRANT CONNECT, TEMPORARY ON DATABASE $R TO $R" \
      -c "ALTER SCHEMA public OWNER TO $R" -c "REVOKE ALL ON SCHEMA public FROM PUBLIC" -c "GRANT USAGE, CREATE ON SCHEMA public TO $R"
  fi
  mkdir "$T/$R"; git -C "$KOK/$DEPO" archive origin/main -- "$GDIZIN" | tar -x -C "$T/$R"
  case $R in
    deneme_account_center) q "${R}_a" "$R" -c "CREATE TABLE $GT (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())" ;;
    deneme_core) q "${R}_a" "$R" -c "CREATE TABLE $GT (version bigint PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())" ;;
    *) q "${R}_a" "$R" -c "CREATE TABLE $GT (version bigint PRIMARY KEY, dirty boolean NOT NULL)" ;;
  esac
  if [[ $R == deneme_account_center ]]; then find "$T/$R/$GDIZIN" -name '*.sql'; else find "$T/$R/$GDIZIN" -name '*.up.sql'; fi | LC_ALL=C sort >|"$T/liste"
  n=$(grep -c . "$T/liste"); son=$(tail -n 1 "$T/liste")
  while IFS= read -r f; do
    [[ $f != "$son" ]] || break
    q "${R}_a" "$R" -c "$(cat "$f")" >/dev/null || { kaldi "göç $(basename "$f")"; return; }
  done <"$T/liste"
  TB=$(q yonetici "$R" -c "SELECT relname FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relkind = 'r' AND relname <> '$GT' ORDER BY relname DESC LIMIT 1")
  KOL=$(q yonetici "$R" -c "SELECT attname FROM pg_attribute WHERE attrelid = '$TB'::regclass AND attnum = 1")
  GKOL=$(q yonetici "$R" -c "SELECT attname FROM pg_attribute WHERE attrelid = '$GT'::regclass AND attnum = 1")
  esit "$(q "${R}_a" "$R" -c 'SELECT current_user, session_user')" "$R|${R}_a" 'giriş gruba çevriliyor'
  parmak "$T/ilk"

  # ── Ölçüm sorgusu bugünkü düzende hatasız koşar ve grubu sahip olarak gösterir
  olur 'ölçüm sorgusu' q yonetici "$R" -o "$T/olcum" -f "$DIR/olcum.sql"
  esit "$(grep -c "^vt|$R|" "$T/olcum")" 1 'ölçüm sahibi gösteriyor'

  # ── Ön koşullar: her biri adıyla durur, iz bırakmaz
  onkosul 'giriş yok' DUR_ROLLER "ALTER ROLE ${R}_b RENAME TO gecici_b" "ALTER ROLE gecici_b RENAME TO ${R}_b"
  onkosul 'göç tablosu yok' DUR_GOC_TABLOSU "ALTER TABLE $GT RENAME TO gecici_g" "ALTER TABLE gecici_g RENAME TO $GT"
  q yonetici postgres -c "CREATE DATABASE ikinci_vt OWNER ${R}_a"
  onkosul 'ikinci veritabanı' DUR_BASKA_VERITABANI 'SELECT 1' 'SELECT 1'
  q yonetici postgres -c 'DROP DATABASE ikinci_vt'
  onkosul 'yabancı sahip' ' iliski-sahibi=1' 'CREATE TABLE yabanci (i int)' 'DROP TABLE yabanci'
  onkosul 'üçüncü üye' ' gruba-yabanci-uye=1' "CREATE ROLE ucuncu LOGIN IN ROLE $R" 'DROP ROLE ucuncu'
  onkosul 'başka şema' ' baska-sema=1' 'CREATE SCHEMA baska' 'DROP SCHEMA baska'
  onkosul 'girişe doğrudan hak' ' giris-dogrudan-hak=1' "GRANT SELECT ON $TB TO ${R}_b" "REVOKE SELECT ON $TB FROM ${R}_b"
  onkosul 'hazır rol üyeliği' ' fazla-uyelik=1' "GRANT pg_write_all_data TO ${R}_a" "REVOKE pg_write_all_data FROM ${R}_a"

  # ── Kilitli tablo: 0,8 saniyede vazgeçer, iz bırakmaz
  (q "${R}_a" "$R" -c "BEGIN; SELECT count(*) FROM $TB; SELECT pg_sleep(3); COMMIT" >/dev/null) & bg=$!
  sleep 1; hata_ver 'açık işlem varken' 55P03 akis ayir; wait "$bg"
  ayni "$T/ilk" 'kilitte duran ayrım'

  # ── Yarıda kesilen akış: psql 0 dönebilir, işaret yoktur, iz kalmaz
  p=$(db_rol_akis ayir "$R" "$GT" | grep -v -x -e 'COMMIT;' -e '\\echo DB_ROL_TAMAM ayir' | q yonetici "$R"); esit "$p" '' 'kesik akışta tamam işareti yok'
  ayni "$T/ilk" 'kesik akış'
  eksik ayir ayir.sql denetim.sql; ayni "$T/ilk" 'eksik dosyayla ayrım'

  # ── Ayrım, uygulama okuyup yazarken
  : >|"$T/yuk"
  (for _ in $(seq 1 60); do "$PG/psql" -X -qAtw -h "$SOKET" -p "$PORT" -U "${R}_a" -d "$R" -c "SELECT count(*) FROM $TB" -c "DELETE FROM $TB WHERE false" >/dev/null 2>>"$T/yuk"; done) & bg=$!
  t0=$(perl -MTime::HiRes=time -e 'print time'); olur 'ayrım' akis ayir; t1=$(perl -MTime::HiRes=time -e 'print time'); wait "$bg"
  esit "$(grep -c . "$T/yuk")" 0 'ayrım sırasında uygulamanın hatası'
  olur 'denetim' akis denetim
  olur 'ikinci kez ayrım' akis ayir
  olur 'tam kopyayla denetim' dizinle "$T/eksik" akis denetim
  parmak "$T/ayrik"; eksik denetim denetim.sql; eksik geri geri.sql; ayni "$T/ayrik" 'eksik dosyayla geri dönüş'
  esit "$(q "${R}_b" "$R" -c 'SELECT current_user, session_user')" "$R|${R}_b" 'iki giriş de aynı düzende'

  # ── Uygulama şemayı değiştiremez (iki giriş, gruptayken ve kendi adıyla)
  for p in a b; do
    for yon in '' 'SET ROLE NONE;'; do
      hata_ver "$p tablo açma" 42501 q "${R}_$p" "$R" -c "$yon CREATE TABLE x (i int)"
      hata_ver "$p tablo silme" 42501 q "${R}_$p" "$R" -c "$yon DROP TABLE $TB"
      hata_ver "$p sütun ekleme" 42501 q "${R}_$p" "$R" -c "$yon ALTER TABLE $TB ADD COLUMN zz int"
      hata_ver "$p boşaltma" 42501 q "${R}_$p" "$R" -c "$yon TRUNCATE $TB"
      hata_ver "$p göç kaydı" 42501 q "${R}_$p" "$R" -c "$yon DELETE FROM $GT"
      hata_ver "$p şema açma" 42501 q "${R}_$p" "$R" -c "$yon CREATE SCHEMA s"
      hata_ver "$p hak verme" 42501 q "${R}_$p" "$R" -c "$yon GRANT CREATE ON SCHEMA public TO $R" -c "CREATE TABLE x (i int)"
      hata_ver "$p sahibe geçme" 42501 q "${R}_$p" "$R" -c "$yon SET ROLE $O"
    done
  done
  olur 'kilit ve silme' q "${R}_a" "$R" -c "BEGIN; LOCK TABLE $TB IN SHARE ROW EXCLUSIVE MODE; DELETE FROM $TB; ROLLBACK"

  # ── Göç işi: sahip girişi süreli parolayla açılır; son ürün göçü onunla koşar
  PGPASSWORD=yok hata_ver 'sahip girişi kapalı' "\"$O\"" q "$O" "$R" -c 'SELECT 1'
  p=$(openssl rand -hex 32)
  q yonetici postgres -c "ALTER ROLE $O LOGIN PASSWORD '$p' VALID UNTIL '2020-01-01'"
  PGPASSWORD=$p hata_ver 'süresi geçmiş parola' "\"$O\"" q "$O" "$R" -c 'SELECT 1'
  q yonetici postgres -c "ALTER ROLE $O VALID UNTIL '2099-01-01'"
  hata_ver 'girişi açıkken denetim' ' sahip-girisi-acik=1' akis denetim
  hata_ver 'girişi açıkken geri dönüş' DUR_GOC_SURUYOR akis geri
  if PGPASSWORD=$p q "$O" "$R" -c "$(cat "$son")" >/dev/null; then gecti; else kaldi "son göç sahip rolüyle: $(basename "$son")"; fi
  if PGPASSWORD=$p q "$O" "$R" -c "CREATE TABLE yeni_t (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, v int); CREATE TABLE yeni_s (id serial, v int); CREATE VIEW yeni_v AS SELECT * FROM yeni_t; CREATE FUNCTION yeni_f() RETURNS int LANGUAGE sql AS 'SELECT 1'" >/dev/null; then gecti; else kaldi 'sahip rolüyle yeni nesneler'; fi
  (PGPASSWORD=$p "$PG/psql" -X -qAtw -h "$SOKET" -p "$PORT" -U "$O" -d "$R" -c 'SELECT pg_sleep(30)' >/dev/null 2>&1) & bg=$!
  sleep 0.5; q yonetici postgres -c "ALTER ROLE $O NOLOGIN PASSWORD NULL"
  SINANAN="$SINANAN sahip-oturumu "; hata_ver 'giriş kapandı, oturum sürüyor' ' sahip-oturumu=1' akis denetim
  q yonetici postgres -c "SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity WHERE usename = '$O'" >/dev/null; wait "$bg"
  olur 'göçten sonra denetim' akis denetim
  esit "$(q "${R}_a" "$R" -c 'INSERT INTO yeni_t (v) VALUES (1) RETURNING id' -c 'INSERT INTO yeni_s (v) VALUES (1) RETURNING id' -c 'SELECT count(*) FROM yeni_v' -c 'SELECT yeni_f()' | tr '\n' ' ')" '1 1 1 1 ' 'yeni nesneler uygulamaya açık'

  # ── Bozuk durumlar: denetimin her satırı en az bir kez yakalar
  bozuk uygulama-niteligi "ALTER ROLE ${R}_b CREATEROLE;"
  bozuk uygulama-niteligi "ALTER ROLE ${R}_a SUPERUSER;"
  bozuk grup-girisi "ALTER ROLE $R LOGIN;"
  bozuk giris-ayari "ALTER ROLE ${R}_b RESET role;"
  bozuk fazla-uyelik "GRANT pg_execute_server_program TO ${R}_a;"
  bozuk fazla-uyelik "GRANT pg_write_all_data TO $R;"
  bozuk uygulama-sahibe-gecer "GRANT $O TO ${R}_b;"
  bozuk eksik-uyelik "REVOKE $R FROM ${R}_b;"
  bozuk eksik-uyelik "GRANT $R TO ${R}_a WITH SET FALSE;"
  bozuk uye-yonetir "GRANT $R TO ${R}_b WITH ADMIN TRUE;"
  bozuk gruba-yabanci-uye "CREATE ROLE ucuncu LOGIN IN ROLE $R;"
  bozuk giris-dogrudan-hak "GRANT TRUNCATE ON $TB TO ${R}_a;"
  bozuk uygulama-create "GRANT CREATE ON SCHEMA public TO ${R}_a;"
  bozuk uygulama-create "GRANT CREATE ON SCHEMA public TO PUBLIC;"
  bozuk uygulama-create "GRANT CREATE ON DATABASE $R TO $R;"
  bozuk uygulama-nesnesi "ALTER TABLE yeni_t OWNER TO ${R}_a;"
  bozuk fazla-tablo-hakki "GRANT TRUNCATE ON $TB TO $R;"
  bozuk fazla-tablo-hakki "GRANT MAINTAIN ON $TB TO PUBLIC;"
  bozuk fazla-tablo-hakki "GRANT REFERENCES ($KOL) ON $TB TO $R;"
  bozuk goc-kaydi-yazilir "GRANT INSERT ON $GT TO $R;"
  bozuk goc-kaydi-yazilir "GRANT DELETE ON $GT TO PUBLIC;"
  bozuk goc-kaydi-yazilir "GRANT UPDATE ($GKOL) ON $GT TO PUBLIC;"
  bozuk sahip-yetkili-islev "ALTER FUNCTION yeni_f() SECURITY DEFINER;"
  bozuk baska-sema "CREATE SCHEMA baska AUTHORIZATION $O;"
  bozuk veritabani-sahibi "ALTER DATABASE $R OWNER TO yonetici;"
  bozuk iliski-sahibi "ALTER VIEW yeni_v OWNER TO yonetici;"
  bozuk islev-sahibi "ALTER FUNCTION yeni_f() OWNER TO yonetici;"
  bozuk tur-sahibi "CREATE TYPE yeni_e AS ENUM ('x');"
  bozuk sahip-niteligi "ALTER ROLE $O CREATEROLE;"
  bozuk sahip-girisi-acik "ALTER ROLE $O LOGIN;"
  bozuk sahip-uyeligi "GRANT pg_read_all_data TO $O;"
  bozuk baglanamaz "REVOKE CONNECT ON DATABASE $R FROM PUBLIC, $R;"
  bozuk tablo-hakki-eksik "REVOKE INSERT ON $TB FROM $R;"
  bozuk okunamaz "REVOKE SELECT ON yeni_v FROM $R;"
  bozuk sira-hakki-eksik "REVOKE USAGE ON ALL SEQUENCES IN SCHEMA public FROM $R;"
  bozuk islev-calismaz "REVOKE EXECUTE ON FUNCTION yeni_f() FROM PUBLIC;"
  bozuk varsayilan-hak-eksik "ALTER DEFAULT PRIVILEGES FOR ROLE $O IN SCHEMA public REVOKE INSERT ON TABLES FROM $R;"
  olur 'bozuk denemeler iz bırakmadı' akis denetim

  # ── Yedek ve geri yükleme: sahipler ve haklar dökümden gelir
  "$PG/pg_dump" -h "$SOKET" -p "$PORT" -U yonetici -Fc -f "$T/sonra.dump" "$R"
  q yonetici postgres -c "CREATE DATABASE donus OWNER $O"
  olur 'ayrılmış yedek geri yüklenir' "$PG/pg_restore" -h "$SOKET" -p "$PORT" -U yonetici -d donus "$T/sonra.dump"
  esit "$(q yonetici donus -c "SELECT count(*) FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r','S','v') AND (pg_get_userbyid(relowner) <> '$O' OR NOT has_table_privilege('$R', oid, 'SELECT'))")" 0 'geri yüklenende sahip ve hak'
  q yonetici postgres -c 'DROP DATABASE donus'

  # ── Geri dönüş: ilk hâle, uygulama okuyup yazarken
  q yonetici "$R" -c 'DROP VIEW yeni_v; DROP TABLE yeni_t, yeni_s; DROP FUNCTION yeni_f()'
  olur 'geri dönüş' akis geri
  olur 'geri dönünce eski düzende göç' q "${R}_a" "$R" -c "BEGIN; CREATE TABLE IF NOT EXISTS $GT (version bigint); CREATE TABLE x (i int); ALTER TABLE $TB ADD COLUMN zz int; ROLLBACK"
  hata_ver 'ikinci kez geri dönüş' DUR_AYRILMAMIS akis geri

  # ── Ayrılmamış düzende alınmış yedek geri yüklenir, yeniden ayrılır ve geri dönülür: üç durumda da aynı hâl
  "$PG/pg_dump" -h "$SOKET" -p "$PORT" -U yonetici -Fc -f "$T/once.dump" "$R"
  q yonetici postgres -c "DROP DATABASE $R" -c "CREATE DATABASE $R OWNER $R"
  if [[ $DUZEN == kisik ]]; then q yonetici postgres -c "REVOKE ALL ON DATABASE $R FROM PUBLIC" -c "GRANT CONNECT, TEMPORARY ON DATABASE $R TO $R"; fi
  olur 'eski yedek geri yüklenir' "$PG/pg_restore" -h "$SOKET" -p "$PORT" -U yonetici -d "$R" "$T/once.dump"
  parmak "$T/eski"; olur 'eski yedekten sonra ayrım' akis ayir; olur 'eski yedekten sonra geri dönüş' akis geri
  parmak "$T/son"
  if cmp -s "$T/eski" "$T/son"; then gecti; else : >|"$T/hata"; kaldi "geri dönüş ilk hâlle aynı değil: $(diff "$T/eski" "$T/son" | grep '^[<>]' | head -4 | tr '\n' ';')"; fi

  # ── Denetimin her satırı sınandı mı
  # shellcheck disable=SC2013 # denetim adları tek sözcük
  for p in $(sed -n "s/.*SELECT '\([^']*\)'.*count.*/\1/p; s/.*SELECT '\(goc-kaydi-yazilir\)'.*/\1/p; s/.*SELECT '\(eksik-uyelik\)'.*/\1/p" "$DIR/denetim.sql" | sort -u); do
    case $SINANAN in *" $p "*) gecti ;; *) : >|"$T/hata"; kaldi "denetim satırı sınanmadı: $p" ;; esac
  done
  printf '%-22s %s  göç %-4s ayrım %s ms  geçti %s, kaldı %s\n' "$R" "$SHA" "$n" "$(perl -e "printf '%.0f', 1000*($t1-$t0)")" $((GECTI - g0)) $((KALDI - k0))
}

printf 'PostgreSQL %s, yerel %s\n' "$("$PG/postgres" --version | awk '{print $3}')" "$YEREL"
for u in $URUNLER; do
  case $u in
    core) urun core core-backend db/migrations schema_migrations acik ;;
    skynotify) urun skynotify skynotify-backend db/migrations schema_migrations acik ;;
    skymail) urun skymail skymail-backend db/migrations schema_migrations kisik ;;
    account_center) urun account_center account-center migrations account_center_schema_migrations kisik ;;
    *) echo "DUR: ürün tanınmıyor: $u"; exit 2 ;;
  esac
done
R=ad
for a in '' Core core-x _core 1core core_a core_owner "x'y" 'a b' "$(printf 'a%.0s' $(seq 1 41))"; do if db_rol_akis ayir "$a" schema_migrations >/dev/null 2>&1; then : >|"$T/hata"; kaldi "geçersiz ad kabul edildi: $a"; else gecti; fi; done
printf 'TOPLAM geçti %s, kaldı %s\n' "$GECTI" "$KALDI"
((KALDI == 0))
