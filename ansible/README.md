# Sunucu ayarları (Ansible)

Sunucudaki ayar dosyalarının istenen hâli burada tutulur. Şu an **yalnız denetim kipi** vardır (`--check --diff`):
hiçbir iş akışı sunucuya bağlanmaz ve hiçbir yer bu ayarları uygulamaz.

| Yer | İçerik |
|---|---|
| `sunucu.yml` | Tek oyun; rollerin sırası |
| `envanter/` | Tek makine, yerel bağlantı; herkese açık değerler `group_vars/sunucu/` altında |
| `roller/on_kosul/` | Depo dışı değer dosyasını denetler ve yükler; koşul tutmazsa hiçbir rol koşmaz |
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

## Ajan için sözleşme

- Çıktı `ansible.posix.json` biçimindedir. Zaman, süre ve görev kimlikleri her koşuda değişir; plan karşılaştırılmadan
  önce çıkarılır.
- `no_log` yüzünden depo dışı bir değerin değişmesi çıktıda görünmez. Bu yüzden plan, `depo-disi.yml` dosyasının SHA-256
  özetini de içermelidir; yoksa onaydan sonra değişen değer fark edilmez.
- Bir commit Ansible'a verilmeden önce `denetim` paketi sunucuda yeniden koşar.
