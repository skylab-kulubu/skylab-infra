#!/usr/bin/env bash
# Panel modüllerinin canlı denetimi: panelin adresinde sunulan modüller ve sunucudaki modül kaydı depodakiyle aynı mı?
# Yalnız herkese açık adreslere kimliksiz GET atar, hiçbir şey yazmaz.
#
#   kayıt     /_mf/modules.json, depodaki modules.<ortam>.json ile aynı içerik; farkı elle değişiklik ya da
#             uygulanmamış dağıtımdır.
#   sürümler  Barındırılan her sürümün giriş dosyası 200, immutable, SHA-384 özeti surumler.json'daki gibi. Yolda
#             X-Frame-Options yok: modül kendi önizleme sayfalarını çerçevede açar.
#   404       Olmayan sürüm ve olmayan dosya 404 döner ve önbelleğe girmez.
#
# Kullanım: ci/panel-modul-denetimi.sh [ortam]   Çıkış 0 temiz, 1 fark ya da hata.
# PANELMODUL_KOK   dosyaların kökü (varsayılan panelmodul)
# PANELMODUL_YEREL 1 ise adres 127.0.0.1'e çözülür ve sertifika denetlenmez (yalnız PR denemesi)
set -euo pipefail
export LC_ALL=C

ORTAM=${1:-sandbox}
case $ORTAM in
  sandbox) ALAN=sandbox-admin.yildizskylab.com ;;
  *) printf 'tanımlı ortam değil: %s\n' "$ORTAM" >&2; exit 1 ;;
esac
DIZIN=${PANELMODUL_KOK:-panelmodul}/$ORTAM
CURL=(curl -sS --max-time 20 --retry 3 --retry-delay 3 --max-redirs 0 -A skylab-panel-modul-denetimi)
if [[ ${PANELMODUL_YEREL:-} == 1 ]]; then CURL+=(-k --resolve "$ALAN:443:127.0.0.1"); fi

IS=$(mktemp -d)
trap 'rm -rf "$IS"' EXIT
HATA=0
hata() {
  if [[ -n ${GITHUB_ACTIONS:-} ]]; then printf '::error::%s\n' "$1"; else printf 'hata: %s\n' "$1"; fi
  HATA=1
}

DURUM='' ONBELLEK=''
# getir yol: gövde $IS/govde'ye, HTTP kodu DURUM'a, Cache-Control ONBELLEK'e.
getir() {
  DURUM=$("${CURL[@]}" -D "$IS/baslik" -o "$IS/govde" -w '%{http_code}' "https://$ALAN$1") || DURUM=000
  ONBELLEK=''
  if [[ $DURUM != 000 ]]; then
    ONBELLEK=$(tr -d '\r' <"$IS/baslik" | awk -F': *' 'tolower($1) == "cache-control" { print tolower($2) }')
  fi
}
yok_mu() {
  getir "$1"
  if [[ $DURUM != 404 ]]; then hata "$1: HTTP $DURUM (404 bekleniyordu)"; return; fi
  case $ONBELLEK in
    no-cache|no-store) printf 'tamam: %s 404, %s\n' "$1" "$ONBELLEK" ;;
    *) hata "$1: 404 önbelleğe girebilir (Cache-Control: ${ONBELLEK:-yok})" ;;
  esac
}

getir /_mf/modules.json
if [[ $DURUM != 200 ]]; then
  hata "sunucudaki kayıt okunamadı: HTTP $DURUM"
elif ! canli=$(jq -S . "$IS/govde" 2>/dev/null) || [[ $canli != "$(jq -S . "$DIZIN/modules.$ORTAM.json")" ]]; then
  hata "sunucudaki kayıt depodakinden farklı: elle değiştirilmiş ya da son değişiklik dağıtılmamış"
else
  echo 'tamam: sunucudaki kayıt depodakiyle aynı'
fi

while IFS=$'\t' read -r giris ozet; do
  getir "$giris"
  if [[ $DURUM != 200 ]]; then
    hata "$giris: HTTP $DURUM (200 bekleniyordu)"
  elif [[ $ONBELLEK != *immutable* ]]; then
    hata "$giris: immutable değil (Cache-Control: ${ONBELLEK:-yok})"
  elif [[ "sha384-$(openssl dgst -sha384 -binary "$IS/govde" | openssl base64 -A)" != "$ozet" ]]; then
    hata "$giris: SHA-384 özeti surumler.json'dakinden farklı"
  elif grep -qi '^x-frame-options:' "$IS/baslik"; then
    hata "$giris: X-Frame-Options başlığı var, modülün önizlemesi açılmaz"
  else
    printf 'tamam: %s\n' "$giris"
  fi
  yok_mu "${giris%/*}/yok.js"
done < <(jq -r '.[] | [.entry, .integrity] | @tsv' "$DIZIN/surumler.json")

while IFS= read -r modul; do
  yok_mu "/_mf/$modul/sha-0000000/remoteEntry.js"
done < <(jq -r '[.[].id] | unique[]' "$DIZIN/surumler.json")

exit "$HATA"
