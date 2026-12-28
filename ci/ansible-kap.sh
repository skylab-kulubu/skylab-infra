#!/usr/bin/env bash
# ansible/ rollerini boş bir Ubuntu kabında dener (yalnız CI; gerçek sunucuya dokunmaz):
#   1. Depo dışı değer dosyası yokken oyun durur.
#   2. Denetim kipi fark gösterir ama hiçbir şey yazmaz; iki koşunun planı aynıdır.
#   3. Uygulama, ardından denetim kipi: 0 değişiklik.
#   4. Depo dışı değerler hiçbir çıktıda görünmez.
#   5. Çıkan dosyaları gerçek Traefik yükler; ön-istek cevapları ortamına uyar.
#   6. Dizinde boş bölümlü bir dosya varken oyun durur (Traefik o durumda bütün dinamik dosyaları bırakır).
# Kullanım: ci/ansible-kap.sh
set -euo pipefail
export LC_ALL=C.UTF-8

cd "$(dirname "${BASH_SOURCE[0]}")/.."

UBUNTU=ubuntu:24.04@sha256:541f4bc68ba6724c7bbf055e3f8e9fd1be134f690a5521a22e7904249ed82f09
TRAEFIK=traefik:v3.8.2@sha256:941d9c397e4e3a22376d0c7d188c441375f42ff6314330a67ab9ea5a21c32968
DINAMIK=/etc/dokploy/traefik/dynamic
SUNUCU=ansible-deneme-$$
VEKIL=traefik-deneme-$$
d=$(mktemp -d)
# shellcheck disable=SC2329 # trap çağırır
temizle() { docker rm -f -v "$SUNUCU" "$VEKIL" >/dev/null 2>&1 || true; rm -rf "$d"; }
trap temizle EXIT

dur() { printf '::error::%s\n' "$*" >&2; exit 1; }
tamam() { printf 'tamam: %s\n' "$*"; }
kap() { docker exec "$SUNUCU" "$@"; }

# oyna ÇIKTI [bağımsız değişken…]: oyunu kapta koşar.
oyna() {
  local cikti=$d/$1.json; shift
  docker exec -w /depo/ansible -e LC_ALL=C.UTF-8 -e ANSIBLE_COLLECTIONS_PATH=/opt/ansible/koleksiyonlar "$SUNUCU" \
    /opt/ansible/venv/bin/ansible-playbook --diff "$@" sunucu.yml >"$cikti" 2>"$cikti.hata"
}
basarili() { local ad=$1; oyna "$@" || { jq -r '.. | .msg? // empty' "$d/$ad.json" >&2 || true; cat "$d/$ad.json.hata" >&2; dur "$ad: oyun başarısız"; }; }
degisen() { jq -e '.stats.sunucu.changed' "$d/$1.json"; }
# Plan yalnız değişiklik gösteren görevlerdir (ansible/README.md, "Ajan için sözleşme").
sade() {
  jq -S '[.plays[].tasks[] | select(.hosts.sunucu.changed)
    | {gorev: .task.name, sonuc: (.hosts.sunucu | walk(if type == "object" then del(.after_header, .before_header) else . end))}]' "$d/$1.json"
}

docker run -d --name "$SUNUCU" -v "$PWD:/depo:ro" "$UBUNTU" sleep infinity >/dev/null
kap sh -c 'export DEBIAN_FRONTEND=noninteractive; apt-get -qq update && apt-get -qq install -y --no-install-recommends python3 python3-venv git ca-certificates' >/dev/null 2>&1 \
  || dur 'kaba paket kurulamadı'
kap /depo/ci/ansible.sh kur /opt/ansible
kap mkdir -p "$DINAMIK"

! oyna degersiz --check || dur 'depo dışı değer dosyası yokken oyun durmadı'
tamam 'depo dışı değer dosyası olmadan durur'

kap install -d -m 0700 /etc/skylab-infra/ansible
kap install -m 0600 /depo/ansible/deneme/depo-disi.yml /etc/skylab-infra/ansible/depo-disi.yml

basarili denetim1 --check
basarili denetim2 --check
(( $(degisen denetim1) > 0 )) || dur 'boş sistemde fark görünmedi'
[[ -z $(kap ls -A "$DINAMIK") ]] || dur 'denetim kipi dosya yazdı'
diff <(sade denetim1) <(sade denetim2) >&2 || dur 'aynı durumda iki plan farklı'
tamam "denetim kipi $(degisen denetim1) fark gösterir, dosya yazmaz, iki koşu aynı"

basarili uygulama
basarili denetim3 --check
[[ $(degisen denetim3) == 0 ]] || { sade denetim3 >&2; dur 'uygulamadan sonra fark kaldı'; }
tamam 'uygulamadan sonra denetim kipi 0 değişiklik'

# deneme/depo-disi.yml'deki belge örneği adresler.
! grep -lE '192\.0\.2\.|2001:db8' "$d"/*.json "$d"/*.hata >&2 || dur 'depo dışı değer çıktıda göründü'
kap grep -q '192\.0\.2\.0/24' "$DINAMIK/skylab-cf-kilit.yml" || dur 'köken kilidi dosyasında aralık yok'
tamam 'depo dışı değerler çıktıda yok'

docker cp -q "$SUNUCU:$DINAMIK" "$d/dinamik"
cp ansible/deneme/traefik.yml "$d/dinamik/deneme.yml"
chmod -R a+rX "$d"
docker run -d --name "$VEKIL" -p 127.0.0.1::8080 -v "$d/dinamik:/dinamik:ro" "$TRAEFIK" \
  --entryPoints.web.address=:8080 --providers.file.directory=/dinamik --log.level=ERROR >/dev/null

# izin ORTAM KÖKEN: ön-isteğe dönen Access-Control-Allow-Origin değeri (yoksa boş).
izin() {
  curl -sS -o /dev/null -D - -X OPTIONS -H "Host: $1.example" -H "Origin: $2" -H 'Access-Control-Request-Method: GET' \
    "http://$(docker port "$VEKIL" 8080/tcp | head -1)/" 2>/dev/null | tr -d '\r' | sed -n 's/^[Aa]ccess-[Cc]ontrol-[Aa]llow-[Oo]rigin: //p' || true
}
bekle() { local _; for _ in {1..30}; do [[ -z $(izin production https://app.yildizskylab.com) ]] || return 0; sleep 1; done; return 1; }
bekle || { docker logs "$VEKIL" >&2; dur 'Traefik dosyaları yüklemedi'; }
docker logs "$VEKIL" >"$d/traefik.log" 2>&1
! grep -q ERR "$d/traefik.log" || { docker logs "$VEKIL" >&2; dur 'Traefik dosyalarda hata buldu'; }

beklenen() { # ORTAM KÖKEN evet|hayir
  local a; a=$(izin "$1" "$2")
  case $3 in
    evet) [[ $a == "$2" ]] || dur "$1 listesi $2 kökenine izin vermedi" ;;
    hayir) [[ -z $a ]] || dur "$1 listesi $2 kökenine izin verdi" ;;
  esac
}
app=https://app.yildizskylab.com sandbox=https://sandbox.yildizskylab.com
beklenen production "$app" evet
beklenen production "$sandbox" hayir
beklenen production http://localhost:3000 hayir
beklenen production http://127.0.0.1:8080 hayir
beklenen sandbox "$sandbox" evet
beklenen sandbox "$app" hayir
beklenen sandbox http://localhost evet
beklenen sandbox http://localhost:3000 evet
beklenen sandbox http://127.0.0.1:8080 evet
beklenen sandbox https://localhost:3000 hayir
beklenen sandbox http://localhost.kotu.example hayir
beklenen ortak "$app" evet
beklenen ortak "$sandbox" evet
beklenen ortak http://localhost:3000 hayir
tamam 'Traefik dosyaları yükler, ön-istek cevapları ortamına uyar'

printf 'http:\n  routers: {}\n' >"$d/dinamik/bos.yml"
chmod a+r "$d/dinamik/bos.yml"
docker restart "$VEKIL" >/dev/null
sleep 5
[[ -z $(izin production "$app") ]] || dur 'Traefik boş bölümü artık sorun etmiyor; bu denetim gözden geçirilmeli'
docker cp -q "$d/dinamik/bos.yml" "$SUNUCU:$DINAMIK/bos.yml"
! oyna bos --check || dur 'dizinde boş bölüm varken oyun durmadı'
jq -r '.. | .msg? // empty' "$d/bos.json" | grep -qF 'bos.yml içinde boş bölüm: http.routers' || dur 'boş bölümün yeri söylenmedi'
tamam 'boş bölümlü dosya varken oyun durur'
