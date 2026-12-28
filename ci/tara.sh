#!/usr/bin/env bash
# Herkese açık depo taraması (yayın hattının CI-5 denetimi, ADR 0105): bu depo herkese açık; içeriği şu kurallara uyar. Çıkış 0 temiz, 1 bulgu, 2 kullanım hatası.
#   ip       IPv4/IPv6 adresi yok. İzinli: döngü, özel ağlar (RFC 1918, 100.64/10, 169.254/16), belge örnekleri
#            (RFC 5737, 2001:db8::/32), 0.0.0.0 ve 255.x maskeleri. OID ve sürüm gibi dört parçalı olmayan diziler sayılmaz.
#   eposta   Kişisel e-posta adresi yok. İzinli: example/test/invalid alanları, GitHub noreply adresleri, ssh biçimi
#            git@github.com ve ci/izinli-eposta.liste'deki rol adresleri.
#   forms    Forms kaynakları bu depoda yönetilmez: istenen durum dizinlerinde forms-backend, forms-frontend, skyforms geçmez.
#   is-akisi İş akışlarında pull_request_target tetikleyicisi yok; her `uses:` tam commit SHA'sıyla sabit
#            (yerel ./ yolları ve @sha256 özetli docker:// imajları hariç).
# Kullanım: ci/tara.sh [ip|eposta|forms|is-akisi]...   (argümansız: hepsi). Yalnız git'in izlediği metin dosyalarına bakar.
# Bulgu satırı: dosya:satır: kural: açıklama. Adres değerleri ekrana basılmaz (yalnız sınıf).
set -euo pipefail
export LC_ALL=C

cd "$(git rev-parse --show-toplevel)"

BULGU=0
bulgu() { printf '%s: %s\n' "$1" "$2"; BULGU=1; }

# Taranan dosyalar: git'in izledikleri, ikili olmayanlar. ci/tara.sh kendi desenlerini taşır; yine de taranır
# (desenler adres değil, kurala takılmaz).
izlenen() { git ls-files -z; }

ip_tara() {
  local satir='' dosya='' no='' cikti=''
  # Aday satırlar: dört parçalı noktalı sayı ya da 2xxx: ile başlayan IPv6 parçası.
  while IFS= read -r satir; do
    dosya=${satir%%:*}; satir=${satir#*:}; no=${satir%%:*}; satir=${satir#*:}
    cikti=$(printf '%s\n' "$satir" | awk -v yer="$dosya:$no" '
      function izinli4(a,   o) {
        split(a, o, ".")
        if (o[1] == 0 || o[1] == 10 || o[1] == 127 || o[1] == 255) return 1
        if (o[1] == 172 && o[2] >= 16 && o[2] <= 31) return 1
        if (o[1] == 192 && o[2] == 168) return 1
        if (o[1] == 169 && o[2] == 254) return 1
        if (o[1] == 100 && o[2] >= 64 && o[2] <= 127) return 1
        if (o[1] == 192 && o[2] == 0 && o[3] == 2) return 1
        if (o[1] == 198 && o[2] == 51 && o[3] == 100) return 1
        if (o[1] == 203 && o[2] == 0 && o[3] == 113) return 1
        return 0
      }
      {
        s = $0
        while (match(s, /[0-9.]+/)) {
          t = substr(s, RSTART, RLENGTH); s = substr(s, RSTART + RLENGTH)
          sub(/^[.]+/, "", t); sub(/[.]+$/, "", t)
          n = split(t, p, ".")
          if (n != 4) continue
          ok = 1
          for (i = 1; i <= 4; i++) if (p[i] == "" || length(p[i]) > 3 || p[i] + 0 > 255) ok = 0
          if (ok && !izinli4(t)) { print yer ": ip: IPv4 adresi (izinli aralık dışında)"; exit }
        }
        s = tolower($0)
        while (match(s, /(^|[^0-9a-f:])2[0-9a-f][0-9a-f][0-9a-f]:[0-9a-f]*:[0-9a-f:]*/)) {
          t = substr(s, RSTART, RLENGTH); s = substr(s, RSTART + RLENGTH)
          sub(/^[^0-9a-f:]/, "", t)
          if (t ~ /^2001:0?db8:/) continue
          print yer ": ip: IPv6 adresi (genel aralık)"; exit
        }
      }' || true)
    if [[ -n $cikti ]]; then printf '%s\n' "$cikti"; BULGU=1; fi
  done < <(izlenen | xargs -0 grep -nIHiE '([0-9]{1,3}\.){3}[0-9]{1,3}|(^|[^0-9a-f:])2[0-9a-f]{3}:[0-9a-f]*:' 2>/dev/null || true)
}

eposta_tara() {
  local satir='' dosya='' no='' adres='' izinli=''
  [[ -f ci/izinli-eposta.liste ]] && izinli=$(grep -vE '^[[:space:]]*(#|$)' ci/izinli-eposta.liste | tr '[:upper:]' '[:lower:]' || true)
  while IFS= read -r satir; do
    dosya=${satir%%:*}; satir=${satir#*:}; no=${satir%%:*}; adres=${satir#*:}
    adres=$(printf '%s' "$adres" | tr '[:upper:]' '[:lower:]')
    case $adres in
      *@example.com|*@example.org|*@example.net|*.example|*.invalid|*.test|*@*.example.com) continue ;;
      *@users.noreply.github.com|noreply@github.com|git@github.com) continue ;;
    esac
    if [[ -n $izinli ]] && printf '%s\n' "$izinli" | grep -qxF -- "$adres"; then continue; fi
    bulgu "$dosya:$no" "eposta: e-posta adresi (izin listesinde değil: ci/izinli-eposta.liste)"
  done < <(izlenen | xargs -0 grep -noIHE '[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}' 2>/dev/null || true)
}

forms_tara() {
  local d='' satir=''
  for d in tofu ansible rabbitmq dokploy cloudflare gorevler; do
    [[ -d $d ]] || continue
    while IFS= read -r satir; do
      bulgu "${satir%%:*}:$(printf '%s' "${satir#*:}" | cut -d: -f1)" "forms: Forms kaynağı istenen durumda (Forms bu depoda yönetilmez)"
    done < <(git ls-files -z -- "$d" | xargs -0 grep -nIHiE 'forms-(backend|frontend)|skyforms' 2>/dev/null || true)
  done
}

is_akisi_tara() {
  local f='' no=0 satir='' deger=''
  while IFS= read -r -d '' f; do
    no=0
    while IFS= read -r satir || [[ -n $satir ]]; do
      no=$((no + 1))
      [[ $satir =~ ^[[:space:]]*# ]] && continue
      if [[ $satir == *pull_request_target* ]]; then
        bulgu "$f:$no" "is-akisi: pull_request_target yasak"
      fi
      if [[ $satir =~ ^[[:space:]]*(-[[:space:]]+)?uses:[[:space:]]*([^[:space:]#]+) ]]; then
        deger=${BASH_REMATCH[2]}; deger=${deger//\"/}; deger=${deger//\'/}
        case $deger in
          ./*) continue ;;
          docker://*@sha256:*)
            [[ $deger =~ @sha256:[0-9a-f]{64}$ ]] && continue ;;
          *@*)
            [[ $deger =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+@[0-9a-f]{40}$ ]] && continue ;;
        esac
        bulgu "$f:$no" "is-akisi: uses tam commit SHA'sıyla sabit değil ($deger)"
      fi
    done <"$f"
  done < <(git ls-files -z -- '.github/workflows/*.yml' '.github/workflows/*.yaml' '.github/actions/**/action.yml' '.github/actions/**/action.yaml')
}

kurallar=("$@")
(( ${#kurallar[@]} )) || kurallar=(ip eposta forms is-akisi)
for k in "${kurallar[@]}"; do
  case $k in
    ip) ip_tara ;;
    eposta) eposta_tara ;;
    forms) forms_tara ;;
    is-akisi) is_akisi_tara ;;
    *) printf 'bilinmeyen kural: %s\n' "$k" >&2; exit 2 ;;
  esac
done
exit "$BULGU"
