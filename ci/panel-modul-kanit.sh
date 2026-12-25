#!/usr/bin/env bash
# Bir modül imajının kaynak kanıtını doğrular: SkyNotify deposunun main'inde, ortak yayın iş akışıyla ve verilen
# commit'ten derlenmiş olmalı.
# Kullanım: ci/panel-modul-kanit.sh <imaj@sha256:özet> <commit'in tamamı ya da ilk 7 karakteri>   (GH_TOKEN gerekir)
#           ci/panel-modul-kanit.sh hepsi   surumler.json'daki her satır; satır, imajın içindekiyle de karşılaştırılır
#                                           (docker kullanır)
set -euo pipefail

DEPO=skylab-kulubu/skynotify-frontend
IMAJ=ghcr.io/skylab-kulubu/skynotify-panel-modul
IMZALAYAN=skylab-kulubu/e-skylab/.github/workflows/ghcr-yayin.yml
dur() { printf 'kanıt: %s\n' "$1" >&2; exit 1; }

kanit() {
  local kayitlar
  [[ $1 =~ ^$IMAJ@sha256:[0-9a-f]{64}$ && $2 =~ ^[0-9a-f]{7}([0-9a-f]{33})?$ ]] || dur "imaj ya da commit biçimsiz: $1 $2"
  kayitlar=$(gh attestation verify "oci://$1" --repo "$DEPO" --signer-workflow "$IMZALAYAN" \
    --source-ref refs/heads/main --deny-self-hosted-runners --format json) || dur "imajın kaynak kanıtı doğrulanamadı: $1"
  jq -e --arg c "$2" 'any(.[]; .verificationResult.signature.certificate.sourceRepositoryDigest | startswith($c))' \
    >/dev/null <<<"$kayitlar" || dur "imaj bu commit'ten derlenmemiş: $1 $2"
  printf 'tamam: %s, commit %s\n' "${1#*@}" "$2"
}

if [[ ${1:-} != hepsi ]]; then
  kanit "${1:?imaj gerekli}" "${2:?commit gerekli}"
  exit 0
fi

is=$(mktemp -d)
trap 'rm -rf "$is"' EXIT
for dosya in panelmodul/*/surumler.json; do
  jq -c '.[]' "$dosya" >"$is/satirlar"
  while IFS= read -r satir <&3; do
    id=$(jq -r .id <<<"$satir")
    [[ $id == notify ]] || dur "kaynağı tanımlı olmayan modül: $id"
    imaj=$IMAJ@$(jq -r .digest <<<"$satir")
    surum=$(jq -r .version <<<"$satir")
    kanit "$imaj" "${surum#sha-}"
    ci/panel-modul-satiri.sh "$imaj" "$is/modul.json" >/dev/null
    [[ $(jq -S 'del(.digest)' <<<"$satir") == "$(jq -S . "$is/modul.json")" ]] ||
      dur "$dosya: $surum satırı imajdaki modul.json ile aynı değil"
  done 3<"$is/satirlar"
done
