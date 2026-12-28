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
anahtar, dosya, yazma yeri, Jinja süzgeci ve işlevi reddedilir. Komut çalıştıran modüller, dosya ya da adres okuyan
ifadeler, depoda `host_vars`, eklentiler ve açık değerler yasaktır. Değişken adı rolünün adıyla başlar; her rol yalnız
kendi yerine yazar. Yeni bir rol yeni bir modül ya da yer isterse liste aynı PR'da genişler.

**Neyi korur, neyi korumaz.** Bu depoya yalnız incelenip `main` dalına birleşmiş içerik girer, plan da yalnız `main`
üzerindeki bir commit'te koşar. Denetim hatayı ve dikkatsizliği yakalar. Kötü niyetli bir bakımcıya karşı tek savunma
değildir; o iş incelemenin ve dal korumasınındır.

Jinja kuralları metnin tamamına bakar. Bu yüzden şablonların yorumlarında da parantez ve boru kullanılmaz. Makro adları
`makro_` ile başlar. `when` ve `that` içinde `{{ }}` ve ters bölü olmaz; `from_yaml` yalnız `b64decode`'un hemen ardından
gelir.

## Traefik

- Hedef: her yönlendirme kendi ortamının listesini kullanır (`cors-production`, `cors-sandbox`). `cors-pub` iki ortamın
  ortak listesidir. Listeleri yönlendirmelere bağlamak bu rolün işi değildir.
- Yerel geliştirme kökenleri (`http://localhost` ve `http://127.0.0.1`, her port) yalnız `cors-sandbox`'tadır. Bu listeye
  çerez izni (`accessControlAllowCredentials`) verilmez.
- `traefik_cors_ice_aktarildi` doğru yapılana kadar `cors.yml` yazılmaz, yalnız karşılaştırılır.
- Traefik, bir dosyada `routers: {}` ya da `headers: ""` gibi boş bir bölüm görünce bütün dinamik dosyaları birden bırakır.
  Güvenlik denetimi şablonlarda, rol de dizindeki bütün dosyalarda bunu arar; boş kalabilen yerler rolün
  `defaults/main.yml` dosyasındadır. Başka hatalara, örneğin sayı beklenen yerdeki metne, bakmaz. Dizinde alt dizin,
  `.toml`, `.yaml` ya da sembolik bağlantı varsa rol durur; onları denetleyemez.

## systemd birimleri

- Birim dosyaları şablon dizininde olduğu gibi durur. Güvenlik denetimi yönergeleri izin listesiyle sınırlar; birim yalnız
  sunucudaki bir `skylab-*` betiğini çalıştırabilir.
- Betikler bu depoda değildir ve rol onları kurmaz. Envanterde betiğin SHA-256 özeti yazar; sunucudaki betik bu sürüm
  değilse oyun durur.
- `birimler_sirada` listesindekiler henüz bu rolde değildir.
- systemd'nin döndürdüğü birim durumu (`status`) saatler ve sayaçlar taşır; plana girmez.

## Ajan için sözleşme

Ajanın motoru (`agent/motor/ansible`) yalnız denetim kipinde koşar: gece farkını ölçer, uygulayan bir yolu yoktur. Ölçüm ve
ileride yazılacak uygulama şunlara uyar:

- **Yalnız main.** Motor, koşacağı commit'in `main`'de olduğunu GitHub'dan kendisi doğrular; çağıranın verdiği commit'e
  güvenmez. Oyun root olarak koşar.
- **Ansible yükseltmesi.** `gereksinimler.txt` ya da `koleksiyonlar.liste` değişen PR, `kap` işi yeşil olmadan birleşmez: çıktının
  biçimini ve iki planın aynı kaldığını yalnız o iş sınar. İş zorunlu denetim değildir, birleştiren bakar.
- **Kurulum yeri.** `ci/ansible.sh kur /var/lib/skylab-deployer/ansible`: Python ortamı `venv/`, koleksiyonlar
  `koleksiyonlar/` altında. Araçlar denetlenen commit'ten değil, ajanın kendi sürümündeki kilit dosyalarından kurulur:
  commit root olarak koşacak bir paket getiremez. Kurulum PyPI'ye (`pypi.org`, `files.pythonhosted.org`) ve koleksiyon için
  `github.com` adresine çıkar. Ajanın çıkış izinleri bunları kapsamalı ya da paketler sunucuya başka yolla konmalıdır.
  Kurulan kilit dosyalarının özeti `surum` dosyasında durur; motor kendi özetinden başkasıyla koşmaz.
- **Komut.** Commit'in `ansible/` dizininde, temizlenmiş ortamla:

  ```sh
  ev=$(mktemp -d)
  env -i PATH=/usr/bin:/bin LC_ALL=C.UTF-8 HOME="$ev" ANSIBLE_HOME="$ev" ANSIBLE_REMOTE_TMP="$ev/tmp" \
    ANSIBLE_COLLECTIONS_PATH=/var/lib/skylab-deployer/ansible/koleksiyonlar \
    /var/lib/skylab-deployer/ansible/venv/bin/ansible-playbook --check --diff sunucu.yml
  ```

  Geçici dosyaların hepsi `$ev` altındadır, çünkü ajanın biriminde root'un ev dizini kapalıdır. `ANSIBLE_REMOTE_TMP` ayrıca
  verilir: modüllerin geçici dizini `HOME`'u izlemez. Dizin her koşuda ayrıdır ve sonunda silinir; yarıda kesilen koşunun dosyalarında depo dışı değer kalabilir. Uygularken `--check` kalkar.
  Başka bağımsız değişken ya da ortam değişkeni verilmez.
- **Süre dolunca** ana sürece SIGTERM gönderilir, SIGKILL değil: Ansible'ın işçileri kendi oturumlarında koşar ve sinyali
  onlara ana süreç iletir.
- **Denetim önce.** Güvenlik denetimi ajana gömülü sürümden koşar, denetlenen commit'inkinden değil: commit kendi
  kurallarını gevşetemez. İzin listesi genişleyince yeni liste ancak ajanın yeni sürümüyle geçerli olur.
- **Düşen görev plan hatasıdır.** Çıkış kodu 0 değilse ya da bir görev düştüyse plan yoktur; o ana kadarki farklar plan
  diye gösterilmez.
- **Planın içeriği.** Çıktı `ansible.posix.json` biçimindedir. Plan yalnız `changed` görünen görevlerin adı, değişen
  öğeleri ve `diff` içindeki `before` ile `after` metinlerinden kurulur. Başka alan girmez: dosya zamanları, dizin listesi ve
  geçici dosya yolları kendiliğinden değişir. `ci/ansible-kap.sh` aynı durumda iki planın aynı olduğunu sınar.
- **Uygulama kipinin ön koşulu.** `traefik_cors_ice_aktarildi` doğru yapılmadan motor uygulama kipinde açılmaz: `cors.yml`
  planda görünür ama yazılmaz, yani uygulanan plandan farklı olur.
- **Fark metni sunucuda kalır.** Dışarıya yalnız değişen görevlerin adı ve sayısı çıkar.
- **Plan özeti.** Plana `depo-disi.yml` dosyasının SHA-256'sı ve kurulu araçların sürümü (`gereksinimler.txt` ve
  `koleksiyonlar.liste` özetleri) de girer. `no_log` depo dışı değerin değişimini çıktıda göstermez; araç sürümü de aynı
  girdiden başka sonuç çıkarabilir.
- **Görünmeyen fark.** `depo-disi.yml`'de köken kilidinin aralıkları yoksa kilit dosyasına hiç bakılmaz; dosya silinmiş olsa da
  fark çıkmaz. `no_log` yüzünden kilit dosyasındaki farkın kendisi değil, yalnız varlığı görünür: süren bir farkın üstüne
  gelen ikinci değişiklik ayrı haber olmaz.
- **Yedek.** Uygulamadan önce değişecek dosyaların kopyası ajanın kendi dizinine 0600 kipiyle alınır.
