#!/usr/bin/env bash
# Cloudflare'in cdn.yildizskylab.com için tuttuğu önbelleği siler.
#   cloudflare-onbellek: yalnız "Cache Purge" izni olan belirteç
#   cloudflare-bolge:    bölgenin kimliği (belirteç bölge listesini okuyamaz)
set -euo pipefail

belirtec=$(<"$CREDENTIALS_DIRECTORY/cloudflare-onbellek")
bolge=$(<"$CREDENTIALS_DIRECTORY/cloudflare-bolge")
[[ $bolge =~ ^[0-9a-f]{32}$ ]] || { echo 'bölge kimliği biçimsiz' >&2; exit 1; }

# Belirteç curl'ün komut satırına girmez: süreç listesinde görünürdü. printf kabuğun kendi komutudur.
yanit=$(printf 'Authorization: Bearer %s\n' "$belirtec" |
  curl --silent --show-error --fail-with-body --proto '=https' --max-time 30 \
    --header @- --header 'Content-Type: application/json' \
    --data '{"hosts":["cdn.yildizskylab.com"]}' \
    "https://api.cloudflare.com/client/v4/zones/$bolge/purge_cache") || { printf '%s\n' "$yanit" >&2; exit 1; }
[[ $yanit =~ \"success\":[[:space:]]*true ]] || { printf '%s\n' "$yanit" >&2; exit 1; }
echo 'onbellek temizlendi'
