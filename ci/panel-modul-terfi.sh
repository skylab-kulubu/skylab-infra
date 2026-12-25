#!/usr/bin/env bash
# SkyNotify panel modülünün terfisi: verilen Release'in (ya da main'deki bir commit'in) modül derlemesini bulur, imajın
# kaynak kanıtını doğrular, kayıt satırını ve özeti o imajdan alır, depodaki dosyaları değiştirir. Elle özet girilmez.
# Kullanım: ci/panel-modul-terfi.sh <vX.Y.Z | tam commit SHA'sı>   (GH_TOKEN gerekir; docker ve go kullanır)
#
# Modül imajı yalnız modülü etkileyen commit'lerde derlenir. Release commit'inin kendi imajı yoksa doğru derleme, onun
# atası olan en yeni derlemedir; o derleme başarısızsa terfi durur.
set -euo pipefail

KAYNAK=${1:?Release etiketi ya da commit gerekli}
DEPO=skylab-kulubu/skynotify-frontend
IMAJ=ghcr.io/skylab-kulubu/skynotify-panel-modul
IMZALAYAN=skylab-kulubu/e-skylab/.github/workflows/ghcr-yayin.yml
dur() { printf 'terfi: %s\n' "$1" >&2; exit 1; }

if [[ $KAYNAK =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  [[ $(gh api "repos/$DEPO/releases/tags/$KAYNAK" --jq '.draft or .prerelease') == false ]] || dur "yayımlanmış Release yok: $KAYNAK"
  commit=$(gh api "repos/$DEPO/commits/refs/tags/$KAYNAK" --jq .sha)
elif [[ $KAYNAK =~ ^[0-9a-f]{40}$ ]]; then
  commit=$KAYNAK
else
  dur 'vX.Y.Z biçiminde bir Release etiketi ya da 40 karakterlik commit bekleniyordu'
fi

# ata a b: a, b'nin kendisi ya da atası mı?
ata() {
  local s
  s=$(gh api "repos/$DEPO/compare/$1...$2" --jq .status)
  [[ $s == ahead || $s == identical ]]
}
ata "$commit" main || dur "commit main'de değil: $commit"

# Derleme, commit main'e girince başlar: bir gün sonrasına kadar başlamış son 100 derleme, eski bir Release için de yeter.
tarih=$(gh api "repos/$DEPO/commits/$commit" --jq .commit.committer.date)
sinir=$(date -u -d "$tarih + 1 day" +%Y-%m-%dT%H:%M:%SZ)
derleme=''
while IFS=$'\t' read -r sha durum sonuc; do
  ata "$sha" "$commit" || continue
  [[ $durum == completed && $sonuc == success ]] || dur "bu sürümün modül derlemesi başarılı değil: ${sha:0:7}"
  derleme=$sha
  break
done < <(gh api "repos/$DEPO/actions/workflows/module-ghcr.yml/runs?branch=main&event=push&per_page=100&created=%3C%3D$sinir" \
  --jq '.workflow_runs[] | [.head_sha, .status, .conclusion // "-"] | @tsv')
[[ -n $derleme ]] || dur "bu sürüm için modül derlemesi bulunamadı: $KAYNAK"

surum=sha-${derleme:0:7}
ozet=$(docker buildx imagetools inspect "$IMAJ:$surum" --format '{{json .Manifest}}' | jq -r .digest)
[[ $ozet =~ ^sha256:[0-9a-f]{64}$ ]] || dur "imajın özeti okunamadı: $surum"
gh attestation verify "oci://$IMAJ@$ozet" --repo "$DEPO" --signer-workflow "$IMZALAYAN" \
  --source-ref refs/heads/main --source-digest "$derleme" --deny-self-hosted-runners >/dev/null ||
  dur "imajın kaynak kanıtı geçersiz: $surum"

satir=$(mktemp)
trap 'rm -f "$satir"' EXIT
ci/panel-modul-satiri.sh "$IMAJ@$ozet" "$satir"
[[ $(jq -r .version "$satir") == "$surum" ]] || dur 'imajdaki sürüm etiketiyle aynı değil'
go run ./panelmodul/cmd/panel-modul terfi -satir "$satir" -ozet "$ozet"
printf 'terfi: %s, %s\n' "$KAYNAK" "$surum"
