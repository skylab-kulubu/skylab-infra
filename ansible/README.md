# Sunucu ayarları (Ansible)

Sunucudaki ayar dosyalarının istenen hâli burada tutulur. Şu an **yalnız denetim kipi** vardır (`--check --diff`):
hiçbir iş akışı sunucuya bağlanmaz ve hiçbir yer bu ayarları uygulamaz.

| Yer | İçerik |
|---|---|
| `sunucu.yml` | Tek oyun; rollerin sırası |
| `envanter/` | Tek makine, yerel bağlantı; herkese açık değerler `group_vars/all/` altında |
| `roller/on_kosul/` | Depo dışı değer dosyasını denetler ve yükler; koşul tutmazsa hiçbir rol koşmaz |
| `roller/traefik/` | Traefik'in dinamik dosyaları: CORS listeleri ve köken kilidi |
| `roller/birimler/` | systemd zamanlayıcıları ve servisleri (`envanter/group_vars/all/birimler.yml` listesi) |
| `deneme/` | CI'ın deneme kabı için örnek değerler; sunucuda okunmaz |
| `denetim/` | Güvenlik kuralları (Go) |
| `gereksinimler.txt`, `lint/` | Özetle sabit Python paketleri; `ci/ansible.sh kilitle` üretir |
| `koleksiyonlar.liste` | Commit'le sabit koleksiyonlar |

## Depo dışı değerler

Depo herkese açıktır. IP adresi, e-posta alıcısı, iç adres ve sunucunun iç yolları buraya yazılmaz. Bu değerler
sunucuda `/etc/skylab-infra/ansible/depo-disi.yml` dosyasında durur (sahibi root, kipi 0600) ve `depo_disi` adıyla
yüklenir. Onu kullanan her görevde `no_log: true` bulunur ve sonucu saklanmaz. Dosyada bulunması gereken adlar
`roller/on_kosul/defaults/main.yml` içindedir.

## Güvenlik kuralları

`go run ./ansible/denetim/komut .` komutu CI-5'te zorunlu olarak koşar. İzin listesiyle çalışır; listede olmayan modül,
anahtar, dosya ve yazma yeri reddedilir. Komut çalıştıran modüller, dosya ya da adres okuyan ifadeler, depoda
`host_vars`, eklentiler ve açık değerler yasaktır. Yeni bir rol yeni bir modül ya da yol isterse liste aynı PR'da genişler.

## Traefik

- `cors.yml` üç orta katman yazar: bugünkü ortak liste (`cors-pub`), `cors-production` ve `cors-sandbox`. Yerel
  geliştirme kökenleri (`http://localhost` ve `http://127.0.0.1`, her port) yalnız `cors-sandbox`'tadır.
- `cors-pub` girişin varsayılanı olduğu sürece ön-isteği o cevaplar; ortam listeleri ancak `cors-pub` girişten kaldırılıp
  her yönlendirmeye kendi ortamının listesi bağlanınca etkili olur. O geçiş bu rolde yoktur.
- Canlıdaki `cors.yml` henüz içe aktarılmadı; eksikler `envanter/group_vars/all/traefik.yml` başında yazar.
- Traefik, bir dosyada `routers: {}` gibi boş bir bölüm görünce bütün dinamik dosyaları birden bırakır. Denetim paketi
  şablonlarda, rol de dizindeki bütün dosyalarda bunu arar.

## systemd birimleri

- Birim dosyaları şablon dizininde olduğu gibi durur. Denetim paketi yönergeleri izin listesiyle sınırlar; birim yalnız
  sunucudaki bir `skylab-*` betiğini çalıştırabilir.
- Betikler bu depoda değildir ve rol onları kurmaz. Envanterde betiğin SHA-256 özeti yazar; sunucudaki betik bu sürüm
  değilse oyun durur.
- Canlıdaki hâli doğrulanmayanlar `birimler_ice_aktarilacak` listesindedir; rol onlara dokunmaz. Özeti yazmayan betik de
  içe aktarılmayı bekler.

## Ajan için sözleşme

- Çıktı `ansible.posix.json` biçimindedir. Plan yalnız `changed` görünen görevlerin adı ve sonucudur; sonuçtan
  `after_header` ve `before_header` (geçici dosya yolu) çıkarılır. Okuma görevlerinin çıktısı plana girmez: dosya
  zamanları ve dizin listesi kendiliğinden değişir. `ci/ansible-kap.sh` aynı durumda iki planın aynı olduğunu sınar.
- `no_log` yüzünden depo dışı bir değerin değişmesi çıktıda görünmez. Bu yüzden plan, `depo-disi.yml` dosyasının SHA-256
  özetini de içermelidir; yoksa onaydan sonra değişen değer fark edilmez.
- Bir commit Ansible'a verilmeden önce `denetim` paketi sunucuda yeniden koşar.
