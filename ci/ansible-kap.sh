#!/usr/bin/env bash
# ansible/ rollerini systemd'li boş bir Ubuntu kabında dener (yalnız CI; gerçek sunucuya dokunmaz):
#   1. Depo dışı değer dosyası yokken ya da betik envanterdeki sürüm değilken oyun durur.
#   2. Denetim kipi fark gösterir ama hiçbir şey yazmaz; iki koşunun planı aynıdır.
#   3. Uygulama, ardından denetim kipi: 0 değişiklik.
#      Zamanlayıcılar açıktır, servisler koşar, elle değiştirilen zamanlayıcı geri düzelir.
#   4. Depo dışı değerler hiçbir çıktıda görünmez.
#   5. Çıkan dosyaları gerçek Traefik yükler; ön-istek cevapları ortamına uyar.
#   6. Bütün birim şablonları systemd-analyze verify'dan geçer.
#   7. Dizinde boş bölümlü bir dosya varken oyun durur (Traefik o durumda bütün dinamik dosyaları bırakır).
# Kullanım: ci/ansible-kap.sh
set -euo pipefail
export LC_ALL=C.UTF-8

cd "$(dirname "${BASH_SOURCE[0]}")/.."

UBUNTU=ubuntu:24.04@sha256:541f4bc68ba6724c7bbf055e3f8e9fd1be134f690a5521a22e7904249ed82f09
TRAEFIK=traefik:v3.8.2@sha256:941d9c397e4e3a22376d0c7d188c441375f42ff6314330a67ab9ea5a21c32968
DINAMIK=/etc/dokploy/traefik/dynamic
ZAMANLAYICILAR=(erisim-kaydi erisim-kaydi-bekci imaj-tarama traefik-bekci)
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
  docker exec -w "$OYUN" -e LC_ALL=C.UTF-8 -e ANSIBLE_COLLECTIONS_PATH=/opt/ansible/koleksiyonlar "$SUNUCU" \
    /opt/ansible/venv/bin/ansible-playbook --diff "$@" sunucu.yml >"$cikti" 2>"$cikti.hata"
}
basarili() { local ad=$1; oyna "$@" || { jq -r '.. | .msg? // empty' "$d/$ad.json" >&2 || true; cat "$d/$ad.json.hata" >&2; dur "$ad: oyun başarısız"; }; }
degisen() { jq -e '.stats.sunucu.changed' "$d/$1.json"; }
# Plan yalnız değişiklik gösteren görevlerdir (ansible/README.md, "Ajan için sözleşme").
sade() {
  jq -S '[.plays[].tasks[] | select(.hosts.sunucu.changed)
    | {gorev: .task.name, sonuc: (.hosts.sunucu | walk(if type == "object" then del(.after_header, .before_header) else . end))}]' "$d/$1.json"
}

# systemd PID 1 olmalı; paketler kurulduktan sonra init'e geçilir.
docker run -d --name "$SUNUCU" --privileged --cgroupns=private --tmpfs /run --tmpfs /run/lock -v "$PWD:/depo:ro" "$UBUNTU" sh -c '
  export DEBIAN_FRONTEND=noninteractive
  apt-get -qq update && apt-get -qq install -y --no-install-recommends systemd systemd-sysv tzdata python3 python3-venv git ca-certificates \
    && exec /sbin/init' >/dev/null
hazir=''
for _ in {1..90}; do
  hazir=$(kap systemctl is-system-running 2>/dev/null || true)
  [[ $hazir != running && $hazir != degraded ]] || break
  sleep 2
done
[[ $hazir == running || $hazir == degraded ]] || { docker logs "$SUNUCU" 2>&1 | tail -20 >&2; dur "kapta systemd açılmadı: $hazir"; }
kap /depo/ci/ansible.sh kur /opt/ansible
kap mkdir -p "$DINAMIK"

OYUN=/depo/ansible
! oyna degersiz --check || dur 'depo dışı değer dosyası yokken oyun durmadı'
tamam 'depo dışı değer dosyası olmadan durur'

kap install -d -m 0700 /etc/skylab-infra/ansible
kap install -m 0600 /depo/ansible/deneme/depo-disi.yml /etc/skylab-infra/ansible/depo-disi.yml

# Betikler depoda değildir; kapta yerlerine boş birer betik konur. Envanterdeki özet tutmadığı için oyun önce durmalı.
# shellcheck disable=SC2016 # değişkeni kabın kabuğu açar
kap sh -c 'for a in erisim-kaydi imaj-tarama traefik-bekci erasure-alarm retention-alarm skynotify-mask-alarm; do
  printf "#!/bin/sh\nexit 0\n" >/usr/local/sbin/skylab-$a && chmod 0755 /usr/local/sbin/skylab-$a; done'
! oyna betik --check || dur 'betik envanterdeki sürüm değilken oyun durmadı'
jq -r '.. | .msg? // empty' "$d/betik.json" | grep -qF 'envanterdeki sürüm değil' || dur 'duruş nedeni betik değil'
tamam 'betik envanterdeki sürüm değilse durur'

# Sonrası için özetler boş betiğinkiyle değiştirilir (yalnız kaptaki kopyada).
ozet=$(kap sha256sum /usr/local/sbin/skylab-traefik-bekci | cut -d' ' -f1)
OYUN=/opt/oyun
kap cp -r /depo/ansible "$OYUN"
kap sed -i -E "s/^( +ozet: ).*/\\1$ozet/" "$OYUN/envanter/group_vars/all/birimler.yml"

basarili denetim1 --check
basarili denetim2 --check
(( $(degisen denetim1) > 0 )) || dur 'boş sistemde fark görünmedi'
[[ -z $(kap ls -A "$DINAMIK") && -z $(kap find /etc/systemd/system -name 'skylab-*') ]] || dur 'denetim kipi dosya yazdı'
diff <(sade denetim1) <(sade denetim2) >&2 || dur 'aynı durumda iki plan farklı'
tamam "denetim kipi $(degisen denetim1) fark gösterir, dosya yazmaz, iki koşu aynı"

basarili uygulama
basarili denetim3 --check
[[ $(degisen denetim3) == 0 ]] || { sade denetim3 >&2; dur 'uygulamadan sonra fark kaldı'; }
tamam 'uygulamadan sonra denetim kipi 0 değişiklik'

for z in "${ZAMANLAYICILAR[@]}"; do
  kap systemctl is-enabled --quiet "skylab-$z.timer" || dur "skylab-$z.timer açılışta başlamıyor"
  kap systemctl is-active --quiet "skylab-$z.timer" || dur "skylab-$z.timer çalışmıyor"
  kap systemctl start "skylab-$z.service" || { kap systemctl status --no-pager "skylab-$z.service" >&2; dur "skylab-$z.service koşmadı"; }
done
kap sed -i 's/^OnCalendar=.*:11:00$/OnCalendar=*-*-* *:59:00/' /etc/systemd/system/skylab-traefik-bekci.timer
kap systemctl daemon-reload
basarili sapma --check
(( $(degisen sapma) > 0 )) || dur 'elle değiştirilen zamanlayıcı fark göstermedi'
basarili duzeltme
kap systemctl show -p TimersCalendar skylab-traefik-bekci.timer | grep -qF '*:11:00' || dur 'systemd düzeltilen zamanı yüklemedi'
basarili denetim4 --check
[[ $(degisen denetim4) == 0 ]] || dur 'düzeltmeden sonra fark kaldı'
tamam 'zamanlayıcılar açık, servisler koşuyor, elle değişiklik bulunup düzeltiliyor'

# İçe aktarılmayı bekleyenler dahil bütün şablonlar (şablon ifadesi taşımazlar, dosya olduğu gibi birimdir).
# shellcheck disable=SC2016 # değişkeni kabın kabuğu açar
kap sh -c 'mkdir /tmp/birim && for f in /depo/ansible/roller/birimler/templates/*.j2; do cp "$f" "/tmp/birim/$(basename "$f" .j2)"; done
  systemd-analyze verify --man=no /tmp/birim/*' >&2 || dur 'birim dosyası systemd denetiminden geçmedi'
tamam 'bütün birim dosyaları systemd denetiminden geçer'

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
