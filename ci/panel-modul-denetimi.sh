#!/usr/bin/env bash
# Panel modüllerinin canlı denetimi: panelin adresinde sunulan modüller ve sunucudaki modül kaydı depodakiyle aynı mı?
# Yalnız herkese açık adreslere kimliksiz GET atar, hiçbir şey yazmaz.
#
#   kayıt     /_mf/modules.json, depodaki modules.<ortam>.json ile aynı içerik; farkı elle değişiklik ya da
#             uygulanmamış dağıtımdır.
#   sürümler  Barındırılan her sürümün giriş dosyası 200, immutable, SHA-384 özeti surumler.json'daki gibi. Yolda
#             X-Frame-Options yok: modül kendi önizleme sayfalarını çerçevede açar.
#             Notify'ın mail-frame.html'i de kendi Content-Security-Policy başlığıyla sunulur.
#   etki      Kayıttaki modülün core kataloğunda satırı yoksa core kaydı uyarıyla atar, panel modülü yüklemez: hata.
#             core'un main'ine bakılır; sandbox'ta koşan core daha eski olabilir.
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

# E-posta önizlemesinin ayrı sayfası (mail-frame.html) olmayan, ondan önceki derlemeler.
CERCEVESIZ=' sha-428c916 '
KATALOG=https://raw.githubusercontent.com/skylab-kulubu/core-backend/main/config/shell-apps.json

DURUM='' ONBELLEK=''
# getir yol: gövde $IS/govde'ye, HTTP kodu DURUM'a, Cache-Control ONBELLEK'e.
getir() {
  : >"$IS/baslik"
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

# Listeler baştan okunur: okunamayan dosya boş liste sayılmaz.
girisler=$(jq -r '.[] | [.id, .version, .entry, .integrity] | @tsv' "$DIZIN/surumler.json")
modullerim=$(jq -r '[.[].id] | unique[]' "$DIZIN/surumler.json")
kayitli=$(jq -r '.modules[].id' "$DIZIN/modules.$ORTAM.json")

getir /_mf/modules.json
if [[ $DURUM != 200 ]]; then
  hata "sunucudaki kayıt okunamadı: HTTP $DURUM"
elif ! canli=$(jq -S . "$IS/govde" 2>/dev/null) || [[ $canli != "$(jq -S . "$DIZIN/modules.$ORTAM.json")" ]]; then
  hata "sunucudaki kayıt depodakinden farklı: elle değiştirilmiş ya da son değişiklik dağıtılmamış"
else
  echo 'tamam: sunucudaki kayıt depodakiyle aynı'
fi

if [[ -z $kayitli ]]; then
  echo 'bilgi: kayıt boş, panel hiçbir modül yüklemez'
elif [[ ${PANELMODUL_YEREL:-} != 1 ]]; then
  if katalog=$(curl -fsS --max-time 20 --retry 3 "$KATALOG" | jq -r '[.. | objects | select(has("module") and has("id")) | .id][]'); then
    while IFS= read -r modul; do
      grep -qxF -- "$modul" <<<"$katalog" || hata "$modul kayıtta ama etkisiz: core kataloğunda modül satırı yok, panel yüklemez"
    done <<<"$kayitli"
  else
    hata 'core kataloğu okunamadı; kaydın etkili olup olmadığı bilinmiyor'
  fi
fi

while IFS=$'\t' read -r modul surum giris ozet; do
  [[ -n $giris ]] || continue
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
  [[ $modul == notify ]] || continue
  if [[ $CERCEVESIZ == *" $surum "* ]]; then
    echo "bilgi: $surum mail-frame.html'den önceki derleme, sayfa denetlenmedi"
    continue
  fi
  cerceve=${giris%/*}/mail-frame.html
  getir "$cerceve"
  csp=$(tr -d '\r' <"$IS/baslik" | awk -F': *' 'tolower($1) == "content-security-policy" { print $2 }')
  if [[ $DURUM != 200 || $ONBELLEK != *immutable* ]]; then
    hata "$cerceve: HTTP $DURUM, Cache-Control: ${ONBELLEK:-yok} (200 ve immutable bekleniyordu)"
  elif [[ $csp != 'sandbox allow-scripts' ]]; then
    hata "$cerceve: Content-Security-Policy 'sandbox allow-scripts' değil (${csp:-yok})"
  elif grep -qi '^x-frame-options:' "$IS/baslik"; then
    hata "$cerceve: X-Frame-Options başlığı var, önizleme açılmaz"
  else
    printf 'tamam: %s\n' "$cerceve"
  fi
done <<<"$girisler"

while IFS= read -r modul; do
  [[ -n $modul ]] || continue
  yok_mu "/_mf/$modul/sha-0000000/remoteEntry.js"
done <<<"$modullerim"

exit "$HATA"
