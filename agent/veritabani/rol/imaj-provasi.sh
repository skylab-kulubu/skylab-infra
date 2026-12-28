#!/bin/bash
# Rol ayrımının ürün imajlarıyla provası. Yalnız Docker ister; imajları GHCR'den anonim çeker, derleme yapmaz.
#   imaj-provasi.sh ÜRÜN TABAN ESKİ YENİ
#     TABAN  bugünkü düzendeki şemayı kuran imaj (göçü açılırken koşar); "bos": yalnız göç kayıt tablosu
#     ESKİ   ayrımdan sonra, yeni şemada ve göç kipi kapalı açılması gereken eski sürüm
#     YENİ   göçü sahip girişiyle koşacak ve sonra uygulama girişiyle açılacak sürüm
# İşlevlerin çoğu "olur" ve "trap" üzerinden çağrılır; shellcheck bunları göremez.
# shellcheck disable=SC2317,SC2329
set -uo pipefail
umask 077
[[ $# == 4 ]] || { sed -n '2,8p' "$0"; exit 64; }
URUN=$1; TABAN=$2; ESKI=$3; YENI=$4
DIR=$(cd "$(dirname "$0")" && pwd -P)
# shellcheck source=db-rol.sh
. "$DIR/db-rol.sh"
PG_IMAJ=${PG_IMAJ:-postgres:18@sha256:6ffe8a1f493d046f17c6ba72238347d9b9c63bf90d1dd385ecee394942eaf8bc}
AD=dbrol-$$
T=$(mktemp -d "${TMPDIR:-/tmp}/dbrol.XXXXXXXX") || exit 2
# Yalnız bu koşunun etiketini taşıyan kaplar, kendi ağı ve kendi geçici dizini.
temizle() {
  docker ps -aq --filter "label=dbrol=$AD" | while IFS= read -r c; do docker rm -f -v "$c"; done >/dev/null 2>&1
  docker network rm "$AD" >/dev/null 2>&1
  case $T in */dbrol.????????) rm -rf -- "$T" ;; esac
}
trap temizle EXIT
trap 'exit 130' INT TERM

# Rol ve veritabanı adları denemeye özgü; bütün parola ve anahtarlar koşuda üretilir, dış adresler çözülmeyen adlardır.
R=deneme; GT=schema_migrations; KISIK=0; SIR=$(openssl rand -hex 24)
case $URUN in
  core) DEPO=core-backend; GOC=(./core-backend migrate); ORTAM=(PORT=8080 SKYPASS_EPHEMERAL_KEY=true) ;;
  skynotify)
    DEPO=skynotify-backend; GOC=(./skynotify-backend migrate)
    ORTAM=(APP_PORT=3000 SMTP_FROM=deneme@example.invalid SMTP_HOST=127.0.0.1 SMTP_PORT=1 SMTP_USER=deneme "SMTP_PASS=$SIR"
      SMTP_FQDN=example.invalid KEYCLOAK_REALM_URL=http://127.0.0.1:9/realms/deneme
      KEYCLOAK_SERVICE_CLIENT_ID=deneme "KEYCLOAK_SERVICE_CLIENT_SECRET=$SIR") ;;
  skymail)
    DEPO=skymail-backend; GOC=(./skymail-backend migrate); KISIK=1
    ORTAM=(APP_PORT=3000 KEYCLOAK_REALM_URL=http://127.0.0.1:9/realms/deneme SKYMAIL_GRAPH=fake) ;;
  account-center)
    DEPO=account-center; GOC=(node scripts/migrate.mjs); GT=account_center_schema_migrations; KISIK=1
    ORTAM=(PORT=3000 APP_URL=https://my.deneme.invalid "SESSION_SECRET=$(openssl rand -base64 32)"
      "TOKEN_ENCRYPTION_KEY=$(openssl rand -base64 32)" OIDC_ISSUER=https://e.deneme.invalid/realms/deneme
      OIDC_CLIENT_ID=account-center "OIDC_CLIENT_SECRET=$SIR" OIDC_UPSTREAM_SESSION_MAX_SECONDS=28800
      AUTH_TRUSTED_PROXY=cloudflare ACCOUNT_ACCESS_GATE_MODE=off ANDROID_ASSET_LINKS_PACKAGE_NAME=invalid.deneme.uygulama
      "ANDROID_ASSET_LINKS_SHA256_CERT_FINGERPRINTS=$(printf 'AB:%.0s' $(seq 1 31))AB") ;;
  *) echo "DUR: ürün tanınmıyor: $URUN"; exit 64 ;;
esac
O=${R}_owner
imaj() { printf 'ghcr.io/skylab-kulubu/%s:%s' "$DEPO" "$1"; }

GECTI=0; KALDI=0
gecti() { GECTI=$((GECTI + 1)); printf '  geçti  %s\n' "$1"; }
kaldi() { KALDI=$((KALDI + 1)); printf '  KALDI  %s\n' "$1"; [[ ! -s $T/cikti ]] || tail -n 15 "$T/cikti"; : >"$T/cikti"; }
olur() { local ad=$1; shift; if "$@" >"$T/cikti" 2>&1; then gecti "$ad"; : >"$T/cikti"; else kaldi "$ad"; fi; }
bitir() { printf '%s %s→%s: geçti %s, kaldı %s\n' "$URUN" "$TABAN" "$YENI" "$GECTI" "$KALDI"; ((KALDI == 0)); exit; }
sql() { docker exec -i "$AD-pg" psql -X -qAt -U postgres -d "$1" -v ON_ERROR_STOP=1 "${@:2}"; }
akis() { local c; c=$(db_rol_akis "$1" "$R" "$GT" | sql "$R") && [[ ${c##*$'\n'} == "DB_ROL_TAMAM $1" ]]; }
# kayit: göç kaydının satır sayısı ve özeti; boş tabloda da dolu bir değer, okunamazsa hata.
kayit() { sql "$R" -c "SELECT count(*) || ' satır ' || coalesce(md5(string_agg(g::text, ',' ORDER BY g::text)), 'bos') FROM public.$GT g"; }
# Uygulama girişlerinin yetki hataları (42501). Günlük satırının başında giriş adı ve hata kodu yazar; ileti dili fark etmez.
yetki_hatasi() { docker logs "$AD-pg" 2>&1 | grep -c -E " (${R}|${R}_a|${R}_b) 42501 "; }
# ortam_yaz DOSYA AD=DEĞER…: adres ve parola komut satırına girmez.
ortam_yaz() { local f=$1; shift; printf '%s\n' "$@" >"$f"; }
adres() { printf 'postgres://%s:%s@%s-pg:5432/%s?sslmode=disable' "$1" "$2" "$AD" "$R"; }
# goc AD=ADRES İMAJ: ürünün göç komutunu tek seferlik kapta koşar; başarı = çıkış 0 ve son satırda "ok":true raporu.
goc() {
  ortam_yaz "$T/goc.env" "$1"
  docker run --rm --label "dbrol=$AD" --network "$AD" --env-file "$T/goc.env" --read-only --cap-drop ALL \
    --security-opt no-new-privileges "$2" "${GOC[@]}" >"$T/goc.txt" 2>"$T/goc.err"
  local rc=$?; cat "$T/goc.err" "$T/goc.txt"; rm -f "$T/goc.env"
  ((rc == 0)) && tail -n 1 "$T/goc.txt" | grep -F '"event":"migrations"' | grep -Fq '"ok":true'
}
# goc_kaydi degisir|ayni KOMUT…: komut başarılı olmalı, göç kaydı da beklendiği gibi değişmeli ya da aynı kalmalı.
goc_kaydi() {
  local bek=$1 k1 k2 olan=ayni; shift
  k1=$(kayit) || return 1
  "$@" || return 1
  k2=$(kayit) || return 1
  [[ $k1 == "$k2" ]] || olan=degisir
  echo "göç kaydı: $k1 → $k2, beklenen: $bek"
  [[ $olan == "$bek" ]]
}
# ac İMAJ GİRİŞ PAROLA KİP: uygulamayı açar, imajın kendi sağlık denetimini bekler, arka plan işleri için 30 sn daha tutar.
ac() {
  local c h
  ortam_yaz "$T/uyg.env" "${ORTAM[@]}" "DATABASE_URL=$(adres "$2" "$3")" "DATABASE_MIGRATIONS_MODE=$4"
  c=$(docker run -d --label "dbrol=$AD" --network "$AD" --env-file "$T/uyg.env" --health-interval 5s "$1") || return 1
  rm -f "$T/uyg.env"
  for _ in $(seq 1 72); do
    h=$(docker inspect -f '{{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{end}}' "$c")
    case $h in 'running healthy') sleep "${BEKLE:-30}"; break ;; exited* | dead*) break ;; esac
    sleep 5
  done
  h=$(docker inspect -f '{{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{end}}' "$c")
  docker logs "$c" 2>&1 | tail -n 15; echo "durum: $h"
  docker rm -f -v "$c" >/dev/null
  [[ $h == 'running healthy' ]]
}

printf '%s: taban %s, eski %s, yeni %s, %s\n' "$URUN" "$TABAN" "$ESKI" "$YENI" "${PG_IMAJ%@*}"
docker pull -q "$PG_IMAJ" >/dev/null || exit 2
for e in $(printf '%s\n' "$TABAN" "$ESKI" "$YENI" | grep -vx bos | sort -u); do
  docker pull -q "$(imaj "$e")" >/dev/null || exit 2
  docker image inspect -f "$e {{index .RepoDigests 0}}" "$(imaj "$e")"
done
docker network create "$AD" >/dev/null || exit 2
ortam_yaz "$T/pg.env" "POSTGRES_PASSWORD=$(openssl rand -hex 24)"
docker run -d --name "$AD-pg" --label "dbrol=$AD" --network "$AD" --env-file "$T/pg.env" "$PG_IMAJ" \
  -c log_line_prefix='%m %u %e ' >/dev/null || exit 2
rm -f "$T/pg.env"
for _ in $(seq 1 60); do docker exec "$AD-pg" pg_isready -q -h 127.0.0.1 -U postgres && break; sleep 1; done
PA=$(openssl rand -hex 24); PB=$(openssl rand -hex 24)
sql postgres <<SQL || exit 2
CREATE ROLE $R NOLOGIN;
CREATE ROLE ${R}_a LOGIN IN ROLE $R PASSWORD '$PA';
CREATE ROLE ${R}_b LOGIN IN ROLE $R PASSWORD '$PB';
ALTER ROLE ${R}_a SET role = '$R';
ALTER ROLE ${R}_b SET role = '$R';
CREATE DATABASE $R OWNER $R;
SQL
if ((KISIK)); then
  sql "$R" <<SQL || exit 2
REVOKE ALL ON DATABASE $R FROM PUBLIC;
GRANT CONNECT, TEMPORARY ON DATABASE $R TO $R;
ALTER SCHEMA public OWNER TO $R;
REVOKE ALL ON SCHEMA public FROM PUBLIC;
GRANT USAGE, CREATE ON SCHEMA public TO $R;
SQL
fi

# 1. Bugünkü düzen
if [[ $TABAN == bos ]]; then
  olur 'göç kayıt tablosu' sql "$R" -c "SET ROLE $R" -c "CREATE TABLE $GT (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())"
else
  olur "taban sürüm açılırken göç eder" ac "$(imaj "$TABAN")" "${R}_a" "$PA" apply
fi
((KALDI == 0)) || bitir
# Geçişin 1. adımı: düzen aynı, yalnız göç kipi kapalı. Boş tabanda açılacak eski şema yok.
[[ $TABAN == bos ]] || olur 'göç kipi kapalı, uygulama hâlâ sahip' ac "$(imaj "$ESKI")" "${R}_b" "$PB" off

# 2. Ayrım
olur 'ayrım' akis ayir
olur 'denetim' akis denetim
((KALDI == 0)) || bitir
h0=$(yetki_hatasi)
reddedilir() { ! goc "$@"; }
olur 'uygulama girişiyle göç reddedilir, kayıt aynı kalır' goc_kaydi ayni reddedilir "DATABASE_URL=$(adres "${R}_b" "$PB")" "$(imaj "$YENI")"
# Reddin nedeni yetki olmalı; aynı satır aşağıdaki "yetki hatası yok" sayımının çalıştığını da gösterir.
if (($(yetki_hatasi) > h0)); then gecti 'red yetki hatasından ve günlükte görünüyor'; else kaldi 'göç yetki dışında bir nedenle durdu'; fi

# 3. Göç işi: süreli sahip girişi
PO=$(openssl rand -hex 32)
# Süre sunucunun saatinden hesaplanır; parola psql'e stdin'den gider.
sql postgres <<SQL
SELECT format('ALTER ROLE $O LOGIN PASSWORD %L VALID UNTIL %L', '$PO', now() + interval '30 minutes') \gexec
SQL
olur "göç sahip girişiyle uygulanır: ${GOC[*]}" goc_kaydi degisir goc "DATABASE_MIGRATIONS_URL=$(adres "$O" "$PO")" "$(imaj "$YENI")"
tail -n 1 "$T/goc.txt" 2>/dev/null | cut -c1-2500
olur 'ikinci kez göç: kayıt aynı kalır' goc_kaydi ayni goc "DATABASE_MIGRATIONS_URL=$(adres "$O" "$PO")" "$(imaj "$YENI")"
sql postgres -c "ALTER ROLE $O NOLOGIN PASSWORD NULL" -c "SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity WHERE usename = '$O'" >/dev/null
olur 'göçten sonra denetim' akis denetim

# 4. Ayrılmış düzende açılış
h0=$(yetki_hatasi)
olur 'yeni sürüm uygulama girişiyle açılır' ac "$(imaj "$YENI")" "${R}_a" "$PA" off
olur 'eski sürüm yeni şemada, göç kipi kapalı açılır' ac "$(imaj "$ESKI")" "${R}_b" "$PB" off
h1=$(yetki_hatasi)
if ((h1 == h0)); then gecti 'çalışırken yetki hatası yok'; else docker logs "$AD-pg" 2>&1 | grep -E " 42501 " | tail -n 5 >"$T/cikti"; kaldi "çalışırken $((h1 - h0)) yetki hatası"; fi

# 5. Geri dönüş
olur 'geri dönüş' akis geri
if [[ $URUN == account-center ]]; then olur 'eski düzende göç komutu' goc_kaydi ayni goc "DATABASE_URL=$(adres "${R}_a" "$PA")" "$(imaj "$YENI")"
else olur 'eski düzende açılırken göç' ac "$(imaj "$YENI")" "${R}_a" "$PA" apply; fi
bitir
