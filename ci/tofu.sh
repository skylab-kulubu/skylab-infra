#!/usr/bin/env bash
# OpenTofu yapılandırmasının CI denetimleri. Ajanın sunucuda koşacağı OpenTofu ve sağlayıcı sürümleri ajanın kodunda
# sabittir (agent/motor/tofu/sabitler); burada aynı değerler kullanılır.
#   imza     Sabit özetler, yayımcının imzalı SHA256SUMS listesiyle aynı mı: imza anahtarı yayımlandığı yerden alınır,
#            parmak izi sabitle karşılaştırılır, imza doğrulanır, her sabit özet listede tam satır olarak aranır.
#   denetim  Güvenlik kuralları (tofu-arac denetle), kilit dosyası sabitlerle aynı mı, tofu fmt, init (yalnız yerel
#            aynadan; ağdan sağlayıcı kurulmaz), validate ve tflint.
# Kullanım: ci/tofu.sh imza|denetim
set -euo pipefail
export LC_ALL=C

cd "$(git rev-parse --show-toplevel)"
gecici=$(mktemp -d)
trap 'rm -rf "$gecici"' EXIT
arac() { go run ./agent/cmd/tofu-arac "$@"; }

imza() {
  export GNUPGHOME="$gecici/gnupg"
  mkdir -m 700 "$GNUPGHOME"
  local ad='' liste='' imzasi='' anahtar='' parmak='' i=0 durum='' ozetler=''
  while IFS=$'\t' read -r ad liste imzasi anahtar parmak; do
    i=$((i + 1))
    curl -fsSL -o "$gecici/$i.liste" "$liste"
    curl -fsSL -o "$gecici/$i.imza" "$imzasi"
    curl -fsSL -o "$gecici/$i.anahtar" "$anahtar"
    # Kayıt defterinin uç noktası anahtarı JSON içinde verir.
    if jq -e . "$gecici/$i.anahtar" >/dev/null 2>&1; then
      jq -r '.signing_keys.gpg_public_keys[].ascii_armor' "$gecici/$i.anahtar" >"$gecici/$i.asc"
    else
      cp "$gecici/$i.anahtar" "$gecici/$i.asc"
    fi
    gpg --batch --quiet --import "$gecici/$i.asc" 2>/dev/null
    durum=$(gpg --batch --status-fd 1 --verify "$gecici/$i.imza" "$gecici/$i.liste" 2>/dev/null || true)
    if ! grep -q "^\[GNUPG:\] VALIDSIG $parmak " <<<"$durum"; then
      printf '%s: özet listesinin imzası sabit parmak iziyle (%s) doğrulanmadı\n' "$ad" "$parmak" >&2
      exit 1
    fi
    if [[ $ad == tofu ]]; then ozetler=$(arac ozetler tofu); else ozetler=$(arac ozetler "$ad"); fi
    while IFS= read -r satir; do
      grep -qxF -- "$satir" "$gecici/$i.liste" || { printf '%s: sabit özet imzalı listede yok: %s\n' "$ad" "${satir#*  }" >&2; exit 1; }
    done <<<"$ozetler"
    printf '%s: %d sabit özet imzalı listede (imza %s)\n' "$ad" "$(grep -c . <<<"$ozetler")" "$parmak"
  done < <(arac imzalar)
}

denetim() {
  arac denetle .
  arac kur "$gecici/araclar" >"$gecici/ortam"
  local tofu='' kok='' saglayicilar=''
  tofu=$(sed -n 's/^TOFU=//p' "$gecici/ortam")
  TF_CLI_CONFIG_FILE=$(sed -n 's/^TF_CLI_CONFIG_FILE=//p' "$gecici/ortam")
  export TF_CLI_CONFIG_FILE TF_IN_AUTOMATION=1 TF_INPUT=0 CHECKPOINT_DISABLE=1
  "$tofu" version
  "$tofu" fmt -check -recursive -diff tofu
  while read -r kok saglayicilar; do
    # shellcheck disable=SC2086 # sağlayıcılar boşlukla ayrılmış bir liste
    diff -u <(arac kilit $saglayicilar) "$kok/.terraform.lock.hcl" ||
      { printf '%s: kilit dosyası sabit özetlerle aynı değil (tofu-arac kilit ile üret)\n' "$kok" >&2; exit 1; }
    TF_DATA_DIR="$gecici/veri-${kok//\//-}" "$tofu" -chdir="$kok" init -backend=false -lockfile=readonly -input=false -no-color
    TF_DATA_DIR="$gecici/veri-${kok//\//-}" "$tofu" -chdir="$kok" validate -no-color
  done < <(arac kokler)
  tflint_kos
}

tflint_kos() {
  local surum=0.66.0 ozet=22be11cadc25cd02401e94c0ccc91aa63467debb8485c2a755d98f4c0a9d1e2e
  curl -fsSL -o "$gecici/tflint.zip" "https://github.com/terraform-linters/tflint/releases/download/v$surum/tflint_linux_amd64.zip"
  printf '%s  %s\n' "$ozet" "$gecici/tflint.zip" | sha256sum --check --strict
  unzip -q -o "$gecici/tflint.zip" tflint -d "$gecici"
  "$gecici/tflint" --version
  "$gecici/tflint" --chdir=tofu --config="$PWD/tofu/.tflint.hcl" --recursive --no-color
}

case ${1:-} in
  imza) imza ;;
  denetim) denetim ;;
  *) printf 'kullanım: ci/tofu.sh imza|denetim\n' >&2; exit 2 ;;
esac
