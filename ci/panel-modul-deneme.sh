#!/usr/bin/env bash
# Panel modüllerinin barındırmasını geçici bir makinede uçtan uca dener: üretilen compose.yml, gerçek modül imajları ve
# verilen Traefik sürümü. Panelin yerinde her yola 200 dönen bir servis durur; ona düşen istek 404 beklenirken görünür.
# Yalnız CI içindir: docker ağı ve /etc/skylab/modules/sandbox oluşturur.
# Kullanım: ci/panel-modul-deneme.sh <traefik imajı>
set -euo pipefail

[[ ${GITHUB_ACTIONS:-} == true ]] || { echo 'yalnız CI içinde koşar' >&2; exit 1; }
TRAEFIK=$1
WHOAMI=traefik/whoami:v1.11.0@sha256:200689790a0a0ea48ca45992e0450bc26ccab5307375b41c84dfc4f2475937ab
BUSYBOX=$(awk '$1 == "image:" && $2 ~ /^busybox:/ { print $2; exit }' panelmodul/sandbox/compose.yml)
ALAN=sandbox-admin.yildizskylab.com
CANLI=/etc/skylab/modules/sandbox
KOK=$(mktemp -d)
cp -R panelmodul/sandbox "$KOK/"
export PANELMODUL_KOK=$KOK PANELMODUL_YEREL=1

arac() { go run ./panelmodul/cmd/panel-modul "$1" -kok "$KOK" "${@:2}"; }
kur() { docker compose -p panel-modul-deneme -f "$KOK/sandbox/compose.yml" up -d --remove-orphans --quiet-pull; }
# Traefik yeni konteyneri birkaç saniyede görür: denetim geçene kadar en çok 40 sn beklenir, son deneme çıktısı görünür.
denetle() {
  local i
  for ((i = 0; i < 20; i++)); do
    if ci/panel-modul-denetimi.sh sandbox >/dev/null 2>&1; then break; fi
    sleep 2
  done
  ci/panel-modul-denetimi.sh sandbox
}
kayitli() { sudo jq -r '[.modules[].version] | join(",")' "$CANLI/modules.json"; }
bekle_kayit() { [[ $(kayitli) == "$1" ]] || { echo "kayıtta '$1' bekleniyordu, '$(kayitli)' var" >&2; exit 1; }; }

docker network create dokploy-network >/dev/null
# Panelin yönlendiricisi önceliksizdir (Dokploy'un ürettiği gibi). Sertifika çözücüsü tanımlıdır ama ulaşılamaz:
# Traefik kendi sertifikasını sunar.
docker run -d --name panel --network dokploy-network \
  -l traefik.enable=true \
  -l "traefik.http.routers.panel.rule=Host(\`$ALAN\`)" \
  -l traefik.http.routers.panel.entrypoints=websecure -l traefik.http.routers.panel.tls=true \
  -l traefik.http.services.panel.loadbalancer.server.port=80 "$WHOAMI" >/dev/null
docker run -d --name traefik --network dokploy-network -p 127.0.0.1:443:443 \
  -v /var/run/docker.sock:/var/run/docker.sock:ro "$TRAEFIK" \
  --providers.docker.exposedbydefault=false --providers.docker.network=dokploy-network \
  --entrypoints.web.address=:80 --entrypoints.websecure.address=:443 \
  --certificatesresolvers.letsencrypt.acme.email=prova@example.org \
  --certificatesresolvers.letsencrypt.acme.storage=/acme.json \
  --certificatesresolvers.letsencrypt.acme.caserver=https://127.0.0.1:14000/dir \
  --certificatesresolvers.letsencrypt.acme.httpchallenge.entrypoint=web >/dev/null
bitir() {
  local rc=$?
  if ((rc)); then docker logs --tail 60 traefik || true; docker ps -a; fi
  exit "$rc"
}
trap bitir EXIT

echo '== depodaki durum'
kur
denetle
[[ $(curl -skS --resolve "$ALAN:443:127.0.0.1" -o /dev/null -w '%{http_code}' "https://$ALAN/notify") == 200 ]] ||
  { echo 'panelin öbür yolları panele gitmiyor' >&2; exit 1; }

# Dokploy'un bağlamasında salt okur seçeneği yok; yazmayı dizinin izinleri engeller.
echo '== core gibi okuma: uid 10001 okur, yazamaz'
okur() { docker run --rm --user 10001:10001 --cap-drop ALL -v "$CANLI:/etc/skylab/modules" "$BUSYBOX" sh -c "$1"; }
okur 'cat /etc/skylab/modules/modules.json'
if okur 'touch /etc/skylab/modules/x' 2>/dev/null; then echo 'kayıt dizinine yazılabiliyor' >&2; exit 1; fi

echo '== kodlanmış yol: ne modül dosyası ne önbelleğe giren yanıt'
surum=$(jq -r '.[0].version' "$KOK/sandbox/surumler.json")
for yol in "/_mf/notify/$surum/%2e%2e/sha-0000000/remoteEntry.js" "/_mf/notify/$surum/..%2f..%2f..%2fmodul.json"; do
  kod=$(curl -skS --path-as-is --resolve "$ALAN:443:127.0.0.1" -D "$KOK/baslik" -o "$KOK/govde" -w '%{http_code}' "https://$ALAN$yol")
  echo "$yol: $kod $(grep -i '^cache-control:' "$KOK/baslik" | tr -d '\r' || true)"
  if [[ $kod != 400 && $kod != 404 ]] || grep -qi '^cache-control:.*max-age' "$KOK/baslik" || grep -q sha384- "$KOK/govde"; then
    echo "kodlanmış yol beklenmeyen yanıt aldı: $yol" >&2; exit 1
  fi
done

# Terfi ve geri alma, depodaki durumdan bağımsız iki yayımlanmış sürümle ve boş kayıttan başlar.
eski=sha-428c916 eski_ozet=sha256:76bcf80532161c30c31a5266b6ff835f32ea7817c8f2cbd9a2f720c960ff116d
yeni=sha-bbce115 yeni_ozet=sha256:7dd1a0c51211a163c8f91538f07a06b9a4a5e6a0cb13f76eeaa7f645ecf1c02a
echo '{"modules":[]}' >"$KOK/sandbox/modules.sandbox.json"
echo '[]' >"$KOK/sandbox/surumler.json"
terfi() {
  ci/panel-modul-satiri.sh "ghcr.io/skylab-kulubu/skynotify-panel-modul@$1" "$KOK/modul.json"
  arac terfi -satir "$KOK/modul.json" -ozet "$1"
  kur
  denetle
}

echo '== ilk terfi: önceki kayıt yok, geri alma durur'
terfi "$eski_ozet"
bekle_kayit "$eski"
if arac geri -modul notify; then echo 'önceki kayıt yokken geri alındı' >&2; exit 1; fi

echo '== ikinci terfi'
terfi "$yeni_ozet"
bekle_kayit "$yeni"

echo '== geri alma: önceki sürüm, yeni imaj yok'
arac geri -modul notify
kur
denetle
bekle_kayit "$eski"

echo '== elle değişiklik görünür, dağıtım düzeltir'
echo '{"modules":[]}' | sudo tee "$CANLI/modules.json" >/dev/null
if ci/panel-modul-denetimi.sh sandbox >"$KOK/cikti"; then echo 'elle değişiklik görülmedi' >&2; exit 1; fi
grep -q 'depodakinden farklı' "$KOK/cikti"
kur
denetle
bekle_kayit "$eski"
