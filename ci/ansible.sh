#!/usr/bin/env bash
# ansible/ dizininin CI denetimleri. Hiçbir kipi sunucuya bağlanmaz; ayar da uygulamaz.
#   kur DİZİN   ansible-core (lint verilirse lint araçlarıyla) ve koleksiyonları sabit özetlerle DİZİN'e kurar.
#   denetim     Kilit dosyaları .in dosyalarıyla uyumlu mu, sözdizimi (ansible-playbook --syntax-check) ve ansible-lint.
#   kilitle     .in dosyalarından özetli kilit dosyalarını yeniden üretir (uv gerekir; geliştirici makinesinde).
# Güvenlik kuralları ayrıdır: go run ./ansible/denetim/komut .
# Kullanım: ci/ansible.sh kur DİZİN [lint] | denetim | kilitle
set -euo pipefail
export LC_ALL=C.UTF-8

cd "$(dirname "${BASH_SOURCE[0]}")/.."
depo=$PWD

kur() {
  local dizin=$1 gereksinim=$depo/ansible/gereksinimler.txt ad='' surum='' kaynak='' commit='' n=0
  [[ ${2:-} != lint ]] || gereksinim=$depo/ansible/lint/gereksinimler.txt
  rm -f "$dizin/surum" # yarıda kalan kurulum eski özetle geçerli görünmesin
  /usr/bin/python3 -m venv "$dizin/venv"
  "$dizin/venv/bin/pip" install --quiet --disable-pip-version-check --require-hashes --only-binary :all: -r "$gereksinim"
  while read -r ad surum kaynak commit; do
    [[ -n $ad && $ad != '#'* ]] || continue
    [[ $commit =~ ^[0-9a-f]{40}$ ]] || { printf '%s: commit sabiti geçersiz\n' "$ad" >&2; exit 1; }
    git init -q "$dizin/kaynak/$ad"
    git -C "$dizin/kaynak/$ad" fetch -q --depth 1 "$kaynak" "$commit"
    git -C "$dizin/kaynak/$ad" checkout -q --detach "$commit"
    grep -qxF "version: $surum" "$dizin/kaynak/$ad/galaxy.yml" || { printf '%s: commit %s sürümü değil\n' "$ad" "$surum" >&2; exit 1; }
    "$dizin/venv/bin/ansible-galaxy" collection install --offline --no-deps -p "$dizin/koleksiyonlar" "$dizin/kaynak/$ad" >/dev/null
    n=$((n + 1))
  done <ansible/koleksiyonlar.liste
  (( n >= 1 )) || { printf 'koleksiyon listesi boş\n' >&2; exit 1; }
  # Ajan kurulu sürümü bu özetten tanır (agent/motor/ansible).
  cat "$gereksinim" ansible/koleksiyonlar.liste | sha256sum | cut -d' ' -f1 >"$dizin/surum"
}

denetim() {
  local d='' f='' s=''
  # Her .in satırındaki sabit sürüm kilit dosyasında da olmalı (kilitle unutulursa yakalanır).
  for f in ansible/gereksinimler ansible/lint/gereksinimler; do
    while IFS= read -r s; do
      grep -qF -- "$s \\" "$f.txt" || { printf '%s.txt eski: %s yok (ci/ansible.sh kilitle)\n' "$f" "$s" >&2; exit 1; }
    done < <(grep -E '^[a-z].*==' "$f.in")
  done
  d=$(mktemp -d)
  # shellcheck disable=SC2064 # dizin şimdi bilinir
  trap "rm -rf '$d'" EXIT
  kur "$d" lint
  # Lint kendi önbelleğini proje dizinine yazar; depo temiz kalsın diye kopyada koşar.
  cp -R ansible "$d/ansible"
  cd "$d/ansible"
  export PATH="$d/venv/bin:$PATH" ANSIBLE_HOME="$d/ev" ANSIBLE_COLLECTIONS_PATH="$d/koleksiyonlar"
  ansible-playbook --version | head -1
  ansible-playbook --syntax-check sunucu.yml
  ansible-lint -c .ansible-lint
}

kilitle() {
  local -a uv=(uv pip compile --quiet --universal --python-version 3.12 --generate-hashes --custom-compile-command 'ci/ansible.sh kilitle')
  cd ansible
  "${uv[@]}" -o gereksinimler.txt gereksinimler.in
  "${uv[@]}" -c gereksinimler.txt -o lint/gereksinimler.txt lint/gereksinimler.in
}

case ${1:-} in
  kur) [[ -n ${2:-} ]] || { printf 'kullanım: ci/ansible.sh kur DİZİN [lint]\n' >&2; exit 2; }; kur "$2" "${3:-}" ;;
  denetim) denetim ;;
  kilitle) kilitle ;;
  *) printf 'kullanım: ci/ansible.sh kur DİZİN [lint] | denetim | kilitle\n' >&2; exit 2 ;;
esac
