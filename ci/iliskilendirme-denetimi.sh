#!/usr/bin/env bash
# Mobil uygulama ilişkilendirme dosyalarının denetimi: kulübün uygulaması (SkyApp) bir bağlantıyı ancak alan adı
# bu dosyalarla uygulamayı tanırsa açar. Telefonlar dosyayı yönlendirme izlemeden ve JSON olarak ister; dosya düşerse
# bağlantılar sessizce tarayıcıda açılmaya başlar. Günlük iş akışı (.github/workflows/iliskilendirme.yml) koşar.
#
#   apple-app-site-association  iOS (Universal Links, passkey): 200, application/json, yönlendirme yok, beklenen appID
#                               ve yollar. Eksikse HATA (iş kırmızı).
#   assetlinks.json             Android (App Links, passkey): Android imza parmak izleri aşağıda tanımlı değilken
#                               yalnız UYARI; tanımlandıktan sonra dosya her parmak izini taşımalı, yoksa HATA.
#   Apple'ın CDN kopyası        Telefonların gerçekte okuduğu kopya; Apple kendi takvimiyle tazeler, yalnız UYARI.
#
# Kullanım: ci/iliskilendirme-denetimi.sh   Çıkış 0 temiz (uyarı olabilir), 1 hata.
# Yalnız herkese açık adreslere kimliksiz GET atar.
set -euo pipefail
export LC_ALL=C

# iOS: mağaza derlemesini imzalayan Apple ekibi + paket kimliği.
APPLE_APP_ID='4XC9R339XQ.com.yildizskylab.skyapp'
# Android: paket adı.
ANDROID_PAKET='com.yildizskylab.app'
# Android imza parmak izleri (SHA-256, "AB:CD:…", büyük harf): yükleme anahtarı ve Play App Signing anahtarı.
# Mobile Lab'den gelince iki değer buraya girilir; boşken assetlinks denetimi yalnız "henüz yok" uyarısı verir.
ANDROID_PARMAK_IZLERI=()

HATA=0
UYARI=0
OZET=()

gh_satir() { # tür mesaj: GitHub Actions'ta işaretli satır, yerelde düz satır
  if [[ -n ${GITHUB_ACTIONS:-} ]]; then printf '::%s::%s\n' "$1" "$2"; else printf '%s: %s\n' "$1" "$2"; fi
}
hata() { gh_satir error "$1"; HATA=1; OZET+=("| ❌ | $1 |"); }
uyari() { gh_satir warning "$1"; UYARI=1; OZET+=("| ⚠️ | $1 |"); }
tamam() { printf 'tamam: %s\n' "$1"; OZET+=("| ✅ | $1 |"); }

GOVDE=''
DURUM=''
TUR=''
# getir URL: yönlendirme izlemeden GET; GOVDE, DURUM (HTTP kodu ya da 000) ve TUR (Content-Type, küçük harf) dolar.
getir() {
  local dosya='' basliklar='' cikti=''
  dosya=$(mktemp)
  basliklar=$(mktemp)
  cikti=$(curl -sS --proto '=https' --max-time 20 --retry 3 --retry-delay 5 --max-redirs 0 \
    -A 'skylab-iliskilendirme-denetimi' -D "$basliklar" -o "$dosya" -w '%{http_code}' "$1" 2>/dev/null) || cikti=${cikti:-000}
  DURUM=${cikti:-000}
  GOVDE=$(cat "$dosya")
  TUR=$(grep -i '^content-type:' "$basliklar" | tail -1 | cut -d: -f2- | tr -d ' \r' | tr '[:upper:]' '[:lower:]' || true)
  rm -f "$dosya" "$basliklar"
}

# json_mu ad: DURUM 200, TUR application/json ve gövde JSON değilse HATA yazar, 1 döner.
json_mu() {
  if [[ $DURUM != 200 ]]; then
    case $DURUM in
      30?) hata "$1: $DURUM yönlendirme (telefonlar yönlendirme izlemez; dosya bu adreste 200 dönmeli)" ;;
      000) hata "$1: bağlantı kurulamadı" ;;
      *) hata "$1: HTTP $DURUM (200 bekleniyordu)" ;;
    esac
    return 1
  fi
  if [[ $TUR != application/json* ]]; then hata "$1: Content-Type '${TUR:-yok}' (application/json bekleniyordu)"; return 1; fi
  if ! jq -e . >/dev/null 2>&1 <<<"$GOVDE"; then hata "$1: gövde geçerli JSON değil"; return 1; fi
  return 0
}

# aasa alan yol...: iOS dosyası; appID applinks'te olmalı, verilen her yol applinks bileşenlerinde dışlanmadan geçmeli.
# Yol "webcredentials" ise appID webcredentials.apps'te de olmalı.
aasa() {
  local alan=$1 ad='' yol='' eksik=()
  shift
  ad="$alan apple-app-site-association"
  getir "https://$alan/.well-known/apple-app-site-association"
  json_mu "$ad" || return 0
  if ! jq -e --arg id "$APPLE_APP_ID" '[.applinks.details[]? | (.appIDs // [.appID]) | .[]] | index($id) != null' >/dev/null <<<"$GOVDE"; then
    hata "$ad: applinks'te $APPLE_APP_ID yok"
    return 0
  fi
  for yol in "$@"; do
    if [[ $yol == webcredentials ]]; then
      jq -e --arg id "$APPLE_APP_ID" '(.webcredentials.apps // []) | index($id) != null' >/dev/null <<<"$GOVDE" || eksik+=("webcredentials")
      continue
    fi
    jq -e --arg id "$APPLE_APP_ID" --arg yol "$yol" \
      '[.applinks.details[]? | select(((.appIDs // [.appID]) | index($id)) != null) | (.components // [])[] | select(.["/"] == $yol and (.exclude // false) == false)] | length > 0' \
      >/dev/null <<<"$GOVDE" || eksik+=("$yol")
  done
  if ((${#eksik[@]})); then hata "$ad: eksik: ${eksik[*]}"; return 0; fi
  tamam "$ad: $APPLE_APP_ID${*:+ ($*)}"
}

# assetlinks alan ilişki...: Android dosyası; ANDROID_PAKET için verilen ilişkiler ve tanımlı her parmak izi olmalı.
assetlinks() {
  local alan=$1 ad='' iliski='' iz='' eksik=() izler=''
  shift
  ad="$alan assetlinks.json"
  getir "https://$alan/.well-known/assetlinks.json"
  if ((${#ANDROID_PARMAK_IZLERI[@]} == 0)); then
    if [[ $DURUM == 404 ]]; then uyari "$ad: henüz yok (Android parmak izleri gelmedi)"; return 0; fi
    json_mu "$ad" || return 0
    uyari "$ad: dosya var ama beklenen Android parmak izleri henüz tanımlı değil (yalnız biçim denetlendi)"
  else
    json_mu "$ad" || return 0
  fi
  izler=$(jq -r --arg p "$ANDROID_PAKET" '[.[]? | select(.target.package_name == $p) | .target.sha256_cert_fingerprints[]?] | .[] | ascii_upcase' <<<"$GOVDE" 2>/dev/null || true)
  if [[ -z $izler ]]; then hata "$ad: $ANDROID_PAKET için parmak izi yok"; return 0; fi
  for iliski in "$@"; do
    jq -e --arg p "$ANDROID_PAKET" --arg r "$iliski" '[.[]? | select(.target.package_name == $p) | .relation[]?] | index($r) != null' \
      >/dev/null <<<"$GOVDE" || eksik+=("$iliski")
  done
  for iz in ${ANDROID_PARMAK_IZLERI[@]+"${ANDROID_PARMAK_IZLERI[@]}"}; do
    grep -qxF "$iz" <<<"$izler" || eksik+=("parmak izi ${iz:0:8}…")
  done
  if ((${#eksik[@]})); then hata "$ad: eksik: ${eksik[*]}"; return 0; fi
  tamam "$ad: $ANDROID_PAKET"
}

# apple_cdn alan: Apple'ın CDN kopyası appID'yi taşıyor mu (yalnız uyarı).
apple_cdn() {
  getir "https://app-site-association.cdn-apple.com/a/v1/$1"
  if [[ $DURUM == 200 ]] && jq -e --arg id "$APPLE_APP_ID" '[.applinks.details[]? | (.appIDs // [.appID]) | .[]] | index($id) != null' >/dev/null 2>&1 <<<"$GOVDE"; then
    tamam "$1: Apple CDN kopyası güncel"
  else
    uyari "$1: Apple CDN kopyasında $APPLE_APP_ID yok ya da kopya alınamadı (HTTP $DURUM; Apple kendi takvimiyle tazeler)"
  fi
}

SITE_YOLLARI=('/kapi/*' '/bilet/*' '/sertifika/*')
# Kulüp sitesi: yoklama QR'ı, bilet, sertifika + passkey (passkey alan adı yildizskylab.com).
aasa yildizskylab.com "${SITE_YOLLARI[@]}" webcredentials
assetlinks yildizskylab.com delegate_permission/common.handle_all_urls delegate_permission/common.get_login_creds
# Kısa bağlantılar: bütün yollar.
aasa skyl.app '/*'
assetlinks skyl.app delegate_permission/common.handle_all_urls
# Uygulamanın web derlemesi (Mobile Lab): yalnız appID.
aasa app.yildizskylab.com
assetlinks app.yildizskylab.com delegate_permission/common.handle_all_urls

for alan in yildizskylab.com skyl.app app.yildizskylab.com; do apple_cdn "$alan"; done

if [[ -n ${GITHUB_STEP_SUMMARY:-} ]]; then
  {
    printf '## Mobil uygulama ilişkilendirme dosyaları\n\n| | |\n|---|---|\n'
    printf '%s\n' "${OZET[@]}"
  } >>"$GITHUB_STEP_SUMMARY"
fi

if ((HATA)); then echo "SONUÇ: HATA"; exit 1; fi
if ((UYARI)); then echo "SONUÇ: tamam (uyarılarla)"; else echo "SONUÇ: tamam"; fi
