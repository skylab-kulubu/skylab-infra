#!/usr/bin/env bash
# Yayımlanmış bir modül imajının kayıt satırını (/modul.json) alır ve içindeki özeti imajdaki giriş dosyasıyla
# karşılaştırır. İmaj çalıştırılmaz.
# Kullanım: ci/panel-modul-satiri.sh <imaj@sha256:özet> <çıktı dosyası>
set -euo pipefail

[[ $1 =~ @sha256:[0-9a-f]{64}$ ]] || { echo 'imaj özetle verilmeli' >&2; exit 1; }
IS=$(mktemp -d)
kap=$(docker create "$1")
trap 'docker rm -f "$kap" >/dev/null; rm -rf "$IS"' EXIT
docker cp -q "$kap:/modul.json" "$IS/modul.json"
giris=$(jq -er '.entry | select(test("^/_mf/[a-z0-9-]+/sha-[0-9a-f]{7}/remoteEntry\\.js$"))' "$IS/modul.json")
docker cp -q "$kap:/srv$giris" "$IS/giris.js"
[[ "sha384-$(openssl dgst -sha384 -binary "$IS/giris.js" | openssl base64 -A)" == "$(jq -r .integrity "$IS/modul.json")" ]] ||
  { echo 'imajdaki giriş dosyası modul.json ile tutmuyor' >&2; exit 1; }
cp "$IS/modul.json" "$2"
cat "$2"
