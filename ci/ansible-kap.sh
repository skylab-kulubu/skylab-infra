#!/usr/bin/env bash
# ansible/ rollerini systemd'li boş bir Ubuntu kabında dener (yalnız CI; gerçek sunucuya dokunmaz):
# Oyun, ajanın sözleşmesindeki komut ve ortamla koşar (ansible/README.md).
#   1. Depo dışı değer dosyası yokken ya da betik envanterdeki sürüm değilken oyun durur.
#   2. Denetim kipi fark gösterir ama hiçbir şey yazmaz; iki koşunun planı aynıdır.
#   3. Uygulama, ardından denetim kipi: 0 değişiklik. CORS listesi tamamlanmamışken cors.yml yazılmaz.
#      Zamanlayıcılar açıktır, servisler koşar; elle değiştirilen ya da kapatılan zamanlayıcı bulunur ve düzelir.
#   4. Depo dışı değerler hiçbir çıktıda görünmez.
#   5. Çıkan dosyaları gerçek Traefik yükler; ön-istek cevapları ortamına uyar.
#   6. Traefik'in bütün dinamik dosyaları bırakmasına yol açan her örnekte oyun da durur.
#   7. Bütün birim şablonları systemd-analyze verify'dan geçer.
#   8. Ajanın Ansible motoru gerçek çıktıdan aynı sayıda farkı okur.
#   9. Güvenlik denetiminin yasakladığı iki yazım gerçekten komut koşturur, izin verilen biçimleri koşturmaz.
# Kullanım: ci/ansible-kap.sh
set -euo pipefail
export LC_ALL=C.UTF-8

cd "$(dirname "${BASH_SOURCE[0]}")/.."

UBUNTU=ubuntu:24.04@sha256:541f4bc68ba6724c7bbf055e3f8e9fd1be134f690a5521a22e7904249ed82f09
TRAEFIK=traefik:v3.8.2@sha256:941d9c397e4e3a22376d0c7d188c441375f42ff6314330a67ab9ea5a21c32968
DINAMIK=/etc/dokploy/traefik/dynamic
KURULUM=/var/lib/skylab-deployer/ansible
DEPO=/opt/depo
OYUN=$DEPO/ansible
ZAMANLAYICILAR=(erisim-kaydi erisim-kaydi-bekci imaj-tarama traefik-bekci)
SUNUCU=ansible-deneme-$$
VEKIL=traefik-deneme-$$
d=$(mktemp -d)
# shellcheck disable=SC2329 # trap çağırır
temizle() { docker rm -f -v "$SUNUCU" "$VEKIL" >/dev/null 2>&1 || true; rm -rf "$d"; }
trap temizle EXIT

dur() { printf '::error::%s\n' "$*" >&2; exit 1; }
tamam() { printf 'tamam: %s\n' "$*"; }
kap() { docker exec "$SUNUCU" "$@"; }

# oyna ÇIKTI [--check]: oyunu kapta, ajanın kullanacağı komutla koşar.
oyna() {
  local cikti=$d/$1.json; shift
  docker exec -w "$OYUN" "$SUNUCU" env -i PATH=/usr/bin:/bin LC_ALL=C.UTF-8 HOME="$KURULUM/ev" \
    ANSIBLE_HOME="$KURULUM/ev" ANSIBLE_REMOTE_TMP="$KURULUM/ev/tmp" ANSIBLE_COLLECTIONS_PATH="$KURULUM/koleksiyonlar" \
    "$KURULUM/venv/bin/ansible-playbook" "$@" --diff sunucu.yml >"$cikti" 2>"$cikti.hata"
}
ileti() { jq -r '.plays[].tasks[].hosts.sunucu | select(.failed) | (., (.results // [])[]) | .msg // empty' "$d/$1.json"; }
# durmali ÇIKTI NEDEN: oyun denetim kipinde bu iletiyle durmalı.
durmali() {
  ! oyna "$1" --check || dur "$1: oyun durmadı"
  ileti "$1" | grep -qF "$2" || { ileti "$1" >&2; dur "$1: duruş nedeni beklenen değil: $2"; }
}
basarili() { local ad=$1; oyna "$@" || { jq -r '.. | .msg? // empty' "$d/$ad.json" >&2 || true; cat "$d/$ad.json.hata" >&2; dur "$ad: oyun başarısız"; }; }
# motor FARK: ajanın motoru (agent/motor/ansible, TestKap) aynı durumda FARK kadar değişen görev görmeli. Ajanın biriminde
# olduğu gibi /root kapalı, /etc salt okurdur.
motor() {
  kap systemd-run --quiet --wait --pipe --collect -p ProtectHome=yes -p ProtectSystem=full -p PrivateTmp=yes -p NoNewPrivileges=yes \
    -p UMask=0077 --setenv=ANSIBLE_KAP_DEPO="$DEPO" --setenv=ANSIBLE_KAP_FARK="$1" /opt/motor.test -test.run '^TestKap$' -test.v >"$d/motor.txt" 2>&1 \
    || { cat "$d/motor.txt" >&2; dur "motor $1 fark görmedi"; }
  grep -F ' fark, ' "$d/motor.txt"
}
degisen() { jq -e '.stats.sunucu.changed' "$d/$1.json"; }
# Plan: değişen görevlerin adı, değişen öğeleri ve fark metni (ansible/README.md, "Ajan için sözleşme").
plan() {
  jq -S '[.plays[].tasks[] | select(.hosts.sunucu.changed)
    | {gorev: .task.name, sonuc: [.hosts.sunucu | (.results // [.])[] | select(.changed)
        | {oge: .item, fark: [.diff // [] | if type == "array" then .[] else . end | {before, after}]}]}]' "$d/$1.json"
}

# ayni_plan ÇIKTI1 ÇIKTI2: aynı durumdaki iki denetimin planı dolu ve aynı olmalı.
ayni_plan() {
  (( $(plan "$1" | jq length) == $(degisen "$1") && $(degisen "$1") > 0 )) || dur "$1: plan değişen görevleri tutmuyor"
  diff <(plan "$1") <(plan "$2") >&2 || dur "aynı durumda iki plan farklı: $1, $2"
}

# kacis ayarli|ayarsiz: girdideki oyunu boş bir dizinde koşar ve içindeki ifadenin komut koşturup koşturmadığını yazar.
# ayarli deponun ansible.cfg'siyle, ayarsiz Ansible'ın varsayılanıyla koşar.
kacis() {
  kap rm -rf /opt/kacis; kap mkdir /opt/kacis
  docker exec -i "$SUNUCU" tee /opt/kacis/oyun.yml >/dev/null
  [[ $1 == ayarsiz ]] || kap cp "$OYUN/ansible.cfg" /opt/kacis/
  docker exec -w /opt/kacis "$SUNUCU" env -i PATH=/usr/bin:/bin LC_ALL=C.UTF-8 ANSIBLE_HOME="$KURULUM/ev" \
    ANSIBLE_COLLECTIONS_PATH="$KURULUM/koleksiyonlar" \
    "$KURULUM/venv/bin/ansible-playbook" -i localhost, oyun.yml >"$d/kacis.txt" 2>&1 || { cat "$d/kacis.txt" >&2; dur 'örnek oyun başarısız'; }
  if kap test -e /opt/kacis/iz; then echo koşar; else echo koşmaz; fi
}
# Koşuldaki metin sabitinde kaçışla yazılmış şablon.
kosul_ornegi() {
  cat <<'EOF'
- hosts: localhost
  connection: local
  gather_facts: false
  tasks:
    - ansible.builtin.assert: {that: true}
      when: >-
        '\x7b\x7b \x6cookup("pipe", "touch iz") \x7d\x7d' == 'x'
EOF
}
# yaml_ornegi SÜZGEÇLER: metindeki kaçışlı şablon YAML olarak çözülür, sonuç başka bir ifadede kullanılır.
yaml_ornegi() {
  cat <<EOF
- hosts: localhost
  connection: local
  gather_facts: false
  vars:
    metin: '["\\u007b\\u007b \\u006cookup(''pipe'', ''touch iz'') \\u007d\\u007d"]'
  tasks:
    - ansible.builtin.assert: {that: true, fail_msg: "{{ item }}"}
      loop: "{{ metin | $1 }}"
EOF
}

# systemd PID 1 olmalı; paketler kurulduktan sonra init'e geçilir.
docker run -d --name "$SUNUCU" --privileged --cgroupns=private --tmpfs /run --tmpfs /run/lock -v "$PWD:/depo:ro" "$UBUNTU" sh -c '
  export DEBIAN_FRONTEND=noninteractive
  apt-get -qq update && apt-get -qq install -y --no-install-recommends systemd systemd-sysv dbus tzdata python3 python3-venv git ca-certificates \
    && exec /sbin/init' >/dev/null
hazir=''
for _ in {1..90}; do
  hazir=$(kap systemctl is-system-running 2>/dev/null || true)
  [[ $hazir != running && $hazir != degraded ]] || break
  sleep 2
done
[[ $hazir == running || $hazir == degraded ]] || { docker logs "$SUNUCU" 2>&1 | tail -20 >&2; dur "kapta systemd açılmadı: $hazir"; }
kap /depo/ci/ansible.sh kur "$KURULUM"
kap mkdir "$DEPO"; kap cp -r /depo/ansible "$OYUN"
CGO_ENABLED=0 go test -c -o "$d/motor.test" ./agent/motor/ansible
docker cp -q "$d/motor.test" "$SUNUCU:/opt/motor.test"
kap mkdir -p "$DINAMIK"

[[ $(kosul_ornegi | kacis ayarsiz) == koşar ]] || dur 'koşul örneği varsayılan ayarda komut koşturmadı; örnek artık bir şey göstermiyor'
[[ $(kosul_ornegi | kacis ayarli) == koşmaz ]] || dur 'koşuldaki kaçışlı şablon deponun ayarıyla da komut koşturdu'
tamam 'koşuldaki kaçışlı şablon varsayılan ayarda komut koşturur, deponun ayarıyla koşturmaz'
[[ $(yaml_ornegi from_yaml | kacis ayarli) == koşar ]] || dur 'YAML örneği komut koşturmadı; örnek artık bir şey göstermiyor'
[[ $(yaml_ornegi 'b64encode | b64decode | from_yaml' | kacis ayarli) == koşmaz ]] || dur 'b64decode ardından gelen from_yaml komut koşturdu'
tamam 'from_yaml tek başına komut koşturur, b64decode ardından koşturmaz'

durmali degersiz 'Depo dışı değer dosyası yok'
tamam 'depo dışı değer dosyası olmadan durur'

kap install -d -m 0700 /etc/skylab-infra/ansible
kap install -m 0600 /depo/ansible/deneme/depo-disi.yml /etc/skylab-infra/ansible/depo-disi.yml

# Betikler depoda değildir; kapta yerlerine boş birer betik konur. Envanterdeki özet tutmadığı için oyun önce durmalı.
# shellcheck disable=SC2016 # değişkeni kabın kabuğu açar
kap sh -c 'for a in erisim-kaydi imaj-tarama traefik-bekci erasure-alarm retention-alarm skynotify-mask-alarm; do
  printf "#!/bin/sh\nexit 0\n" >/usr/local/sbin/skylab-$a && chmod 0755 /usr/local/sbin/skylab-$a; done'
durmali betik 'envanterdeki sürüm değil'
tamam 'betik envanterdeki sürüm değilse durur'

# Sonrası için özetler boş betiğinkiyle değiştirilir (yalnız kaptaki kopyada).
ozet=$(kap sha256sum /usr/local/sbin/skylab-traefik-bekci | cut -d' ' -f1)
kap sed -i -E "s/^( +ozet: ).*/\\1$ozet/" "$OYUN/envanter/group_vars/all/birimler.yml"

basarili denetim1 --check
basarili denetim2 --check
(( $(degisen denetim1) > 0 )) || dur 'boş sistemde fark görünmedi'
[[ -z $(kap ls -A "$DINAMIK") && -z $(kap find /etc/systemd/system -name 'skylab-*') ]] || dur 'denetim kipi dosya yazdı'
ayni_plan denetim1 denetim2
motor "$(degisen denetim1)"
tamam "denetim kipi $(degisen denetim1) fark gösterir, dosya yazmaz, iki koşu aynı"

basarili yarim
! kap test -e "$DINAMIK/cors.yml" || dur 'CORS listesi tamamlanmamışken cors.yml yazıldı'
tamam 'CORS listesi tamamlanmamışken cors.yml yazılmaz'

kap sed -i 's/^traefik_cors_ice_aktarildi: false$/traefik_cors_ice_aktarildi: true/' "$OYUN/envanter/group_vars/all/traefik.yml"
basarili uygulama
basarili denetim3 --check
[[ $(degisen denetim3) == 0 ]] || { plan denetim3 >&2; dur 'uygulamadan sonra fark kaldı'; }
tamam 'uygulamadan sonra denetim kipi 0 değişiklik'

for z in "${ZAMANLAYICILAR[@]}"; do
  kap systemctl is-enabled --quiet "skylab-$z.timer" || dur "skylab-$z.timer açılışta başlamıyor"
  kap systemctl is-active --quiet "skylab-$z.timer" || dur "skylab-$z.timer çalışmıyor"
  kap systemctl start "skylab-$z.service" || { kap systemctl status --no-pager "skylab-$z.service" >&2; dur "skylab-$z.service koşmadı"; }
done
kap sed -i 's/^OnCalendar=.*:11:00$/OnCalendar=*-*-* *:59:00/' /etc/systemd/system/skylab-traefik-bekci.timer
kap systemctl daemon-reload
kap systemctl disable --quiet --now skylab-imaj-tarama.timer
basarili sapma1 --check
sleep 2 # birim durumundaki saatler ilerlesin
basarili sapma2 --check
ayni_plan sapma1 sapma2
motor 2
[[ $(degisen sapma1) == 2 ]] || { plan sapma1 >&2; dur 'değiştirilen dosya ve kapatılan zamanlayıcı iki fark olmalı'; }
tamam 'zamanlayıcı kapalıyken ve dosyası değişmişken iki plan aynı'
basarili duzeltme
kap systemctl show -p TimersCalendar skylab-traefik-bekci.timer | grep -qF '*:11:00' || dur 'systemd düzeltilen zamanı yüklemedi'
kap systemctl is-enabled --quiet skylab-imaj-tarama.timer || dur 'kapatılan zamanlayıcı yeniden açılmadı'
kap systemctl is-active --quiet skylab-imaj-tarama.timer || dur 'kapatılan zamanlayıcı yeniden başlamadı'
basarili denetim4 --check
[[ $(degisen denetim4) == 0 ]] || { plan denetim4 >&2; dur 'düzeltmeden sonra fark kaldı'; }
motor 0
tamam 'zamanlayıcılar açık, servisler koşuyor, sapma bulunup düzeltiliyor'

# Bu rolde olmayanlar dahil bütün şablonlar (şablon ifadesi taşımazlar, dosya olduğu gibi birimdir).
# shellcheck disable=SC2016 # değişkeni kabın kabuğu açar
kap sh -c 'mkdir /tmp/birim && for f in /depo/ansible/roller/birimler/templates/*.j2; do cp "$f" "/tmp/birim/$(basename "$f" .j2)"; done
  systemd-analyze verify --man=no /tmp/birim/*' >&2 || dur 'birim dosyası systemd denetiminden geçmedi'
tamam 'bütün birim dosyaları systemd denetiminden geçer'

# deneme/depo-disi.yml'deki belge örneği adresler.
! grep -lE '192\.0\.2\.|2001:db8' "$d"/*.json "$d"/*.hata >&2 || dur 'depo dışı değer çıktıda göründü'
kap grep -q '192\.0\.2\.0/24' "$DINAMIK/skylab-cf-kilit.yml" || dur 'köken kilidi dosyasında aralık yok'
tamam 'depo dışı değerler çıktıda yok'

docker cp -q "$SUNUCU:$DINAMIK" "$d/dinamik"
cp ansible/deneme/traefik.yml "$d/dinamik/deneme.yml"
chmod -R a+rX "$d"
docker run -d --name "$VEKIL" -p 127.0.0.1::8080 -v "$d/dinamik:/dinamik:ro" "$TRAEFIK" \
  --entryPoints.web.address=:8080 --providers.file.directory=/dinamik --log.level=ERROR --ping=true --ping.entryPoint=web >/dev/null

# izin ORTAM KÖKEN: ön-isteğe dönen Access-Control-Allow-Origin değeri (yoksa boş).
izin() {
  curl -sS -o /dev/null -D - -X OPTIONS -H "Host: $1.example" -H "Origin: $2" -H 'Access-Control-Request-Method: GET' \
    "http://$(docker port "$VEKIL" 8080/tcp | head -1)/" 2>/dev/null | tr -d '\r' | sed -n 's/^[Aa]ccess-[Cc]ontrol-[Aa]llow-[Oo]rigin: //p' || true
}
bekle() { local _; for _ in {1..30}; do [[ -z $(izin production https://app.yildizskylab.com) ]] || return 0; sleep 1; done; return 1; }
bekle || { docker logs "$VEKIL" >&2; dur 'Traefik dosyaları yüklemedi'; }
docker logs "$VEKIL" >"$d/traefik.log" 2>&1
! grep -q ERR "$d/traefik.log" || { docker logs "$VEKIL" >&2; dur 'Traefik dosyalarda hata buldu'; }

beklenen() { # ORTAM KÖKEN evet|hayir
  local a; a=$(izin "$1" "$2")
  case $3 in
    evet) [[ $a == "$2" ]] || dur "$1 listesi $2 kökenine izin vermedi" ;;
    hayir) [[ -z $a ]] || dur "$1 listesi $2 kökenine izin verdi" ;;
  esac
}
app=https://app.yildizskylab.com sandbox=https://sandbox.yildizskylab.com
beklenen production "$app" evet
beklenen production "$sandbox" hayir
beklenen production http://localhost:3000 hayir
beklenen production http://127.0.0.1:8080 hayir
beklenen sandbox "$sandbox" evet
beklenen sandbox "$app" hayir
beklenen sandbox http://localhost evet
beklenen sandbox http://localhost:3000 evet
beklenen sandbox http://127.0.0.1:8080 evet
beklenen sandbox https://localhost:3000 hayir
beklenen sandbox http://localhost.kotu.example hayir
beklenen ortak "$app" evet
beklenen ortak "$sandbox" evet
beklenen ortak http://localhost:3000 hayir
tamam 'Traefik dosyaları yükler, ön-istek cevapları ortamına uyar'

# ornek AD İÇERİK gecer|durur: aynı dosyayı hem Traefik'e hem role gösterir. Traefik'in öbür dosyaları bıraktığı her yerde
# rol durmalı; rol daha sıkı olabilir.
ornek() {
  local ad=$1 vekil=birakir rol=gecer
  printf '%b' "$2" >"$d/dinamik/ornek.yml"; chmod a+r "$d/dinamik/ornek.yml"
  docker cp -q "$d/dinamik/ornek.yml" "$SUNUCU:$DINAMIK/ornek.yml"
  docker restart -t 1 "$VEKIL" >/dev/null
  curl -fsS -o /dev/null --retry 20 --retry-delay 1 --retry-all-errors "http://$(docker port "$VEKIL" 8080/tcp | head -1)/ping" 2>/dev/null \
    || dur 'Traefik yeniden açılmadı'
  for _ in 1 2 3; do [[ -z $(izin production "$app") ]] || { vekil=yukler; break; }; sleep 1; done
  oyna ornek --check || rol=durur
  printf 'örnek: %-34s Traefik %-8s rol %s\n' "$ad" "$vekil" "$rol"
  [[ $rol == "$3" ]] || { ileti ornek >&2; dur "$ad: rol $3 olmalıydı"; }
  [[ $vekil == yukler || $rol == durur ]] || dur "$ad: Traefik dosyaları bıraktı ama rol durmadı"
  [[ $rol == gecer ]] || ileti ornek | grep -qF 'Boş bölüm: ornek.yml içinde ' || dur "$ad: duruş nedeni boş bölüm değil"
}
ornek 'routers: {}' 'http:\n  routers: {}\n' durur
ornek 'değersiz http' 'http:\n' durur
ornek 'değersiz routers' 'http:\n  routers:\n' durur
ornek 'middleware altında headers: {}' 'http:\n  middlewares:\n    a:\n      headers: {}\n' durur
ornek 'middleware altında değersiz headers' 'http:\n  middlewares:\n    a:\n      headers:\n' durur
ornek 'boş middleware' 'http:\n  middlewares:\n    a: {}\n' durur
ornek 'headers: ""' 'http:\n  middlewares:\n    a:\n      headers: ""\n' durur
ornek 'headers: []' 'http:\n  middlewares:\n    a:\n      headers: []\n' durur
ornek 'forwardAuth altında tls: {}' 'http:\n  middlewares:\n    a:\n      forwardAuth:\n        address: http://a.example\n        tls: {}\n' durur
ornek 'servis altında healthCheck: {}' 'http:\n  services:\n    a:\n      loadBalancer:\n        healthCheck: {}\n        servers:\n          - url: http://a.example\n' durur
ornek 'weighted altında sticky: {}' 'http:\n  services:\n    a:\n      weighted:\n        sticky: {}\n        services:\n          - name: b\n' durur
ornek 'üst düzeyde tls: {}' 'tls: {}\n' durur
ornek 'yönlendirmede tls: {}' 'http:\n  routers:\n    a:\n      rule: Path("/a")\n      service: yok\n      tls: {}\n' gecer
ornek 'boş kalabilen ara katmanlar' 'http:\n  middlewares:\n    a:\n      compress: {}\n    b:\n      ipAllowList:\n        sourceRange: [127.0.0.1]\n        ipStrategy: {}\n' gecer
ornek 'boş kalabilen servis bölümleri' 'http:\n  services:\n    a:\n      loadBalancer:\n        sticky: {}\n        servers:\n          - url: http://a.example\n    b:\n      weighted:\n        healthCheck: {}\n        sticky:\n          cookie: {}\n        services:\n          - name: a\n' gecer
ornek 'silinen başlık ve boş liste' 'http:\n  middlewares:\n    a:\n      headers:\n        customResponseHeaders:\n          X-Powered-By: ""\n        accessControlExposeHeaders: []\n' gecer
ornek 'yalnız yorum' '# yorum\n' gecer
kap rm "$DINAMIK/ornek.yml"
tamam 'Traefik dosyaları bırakıyorsa oyun da durur'

kap mkdir "$DINAMIK/alt"; kap cp "$DINAMIK/cors.yml" "$DINAMIK/alt/cors.yml"
durmali altdizin 'denetlenemeyen dosya'
kap rm -r "$DINAMIK/alt"; kap touch "$DINAMIK/a.toml"
durmali toml 'denetlenemeyen dosya'
tamam 'denetlenemeyen dosya varken oyun durur'
