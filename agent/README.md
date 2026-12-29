# Yayın ajanı (`skylab-deployer`)

Production sunucusunda çalışacak küçük bir servis. Onaylayıcı GitHub'da bir yayını onaylayınca bu onaylı işi GitHub'dan
kendisi çeker ve sunucuda uygular; sunucuya dışarıdan gelen bir bağlantı açılmaz, kimse SSH ile komut koşmaz. Kararın
gerekçesi ve sektörle karşılaştırması: [ADR 0105](https://github.com/skylab-kulubu/e-skylab/blob/main/docs/adr/0105-production-changes-go-through-an-approved-github-pipeline-and-a-pull-agent-applies-them-on-the-server.md).

Sunucuda bugün **gölge kip** koşar: ajan doğrular, hesaplar ve raporlar, hiçbir şeye yazmaz. Yayınları hâlâ sihirbazlar
yapar; ajanın sonucu onlarınkiyle karşılaştırılır. **Canlı kip** kodda vardır ve iki anahtarla kapalıdır.

## Paketler

| Paket | Ne yapar |
|---|---|
| `politika` | Ajanın koduna gömülü kurallar: kim onaylayabilir, hangi GitHub kayıtları ajanın işidir, hangi ürünler otomatik hatta |
| `github` | GitHub App kimliğiyle bir saatlik token alır (yalnız bellekte) ve platform deposunu okur |
| `plan` | Onaylanan plan dosyası (`plan.json`): katı okuma ve özet |
| `kayit` | Bir dağıtım kaydının ajanın işi ve onaylı olduğunu doğrulama |
| `kilit` | Sihirbazlarla ortak yayın kilidi ve "şu an başka bir iş koşuyor, bekle" denetimleri |
| `gunluk` | Sunucudaki kalıcı günlük: kayıtlar, adım sonuçları, plan, sonra denetimleri, yarım yayın ve kurtarma işaretleri |
| `adim` | İşi adım adım koşturma ve ajan yeniden başlarsa kaldığı yerden sürme |
| `rapor` | GitHub'a giden izinli özet satırları, sunucudaki tam günlük, hata postası |
| `motor` | Ayar motorlarının ortak arayüzü (plan, uygula, drift) |
| `motor/tofu` | OpenTofu motoru: her kök modül (`tofu/<kök>`) bir motor; şifreli state, yerel vekiller, yalıtımlı birim |
| `motor/tofu/denetim`, `arac`, `sabitler` | Yapılandırmanın güvenlik kuralları (CI ve sunucu), OpenTofu ve sağlayıcının özet doğrulamalı kurulumu, gömülü sürüm ve özetler |
| `motor/rabbitmq` | RabbitMQ motoru: `rabbitmq/` dizinindeki topoloji ve servis izinleri; kapalı ([anlatımı](../rabbitmq/README.md)) |
| `gorev` | Onaylı tek seferlik görev: tanımını okur ve denetler, betiğini yalıtımlı birimde koşar ([anlatımı](../gorevler/README.md)) |
| `fark` | Her sabah canlı ayarların depodan ayrılıp ayrılmadığını toplar; yalnız okur, farkı bir kez postalar |
| `icerik` | Onaylı commit'in ayar ya da görev dizinlerini GitHub arşivinden alıp salt okur açar |
| `sunucu` | Bir ürün için yayından önceki ve sonraki salt okur denetimler; doğrulama düşerse geri dönüş kararı |
| `uygula` | Canlı kipte yayını yazan yer: ürünü onaylı özete getirir, doğrular, tutmazsa önceki özete döndürür |
| `dokploy` | Dokploy API'si: okuma ve yalnız iki yazma (imaj alanı, dağıtım) |
| `veritabani` | Production Postgres'ine bakış: göç kaydı, doğrulama sorguları, göçü bekletecek işler, rollerin denetimi, yayın öncesi şifreli döküm. Yazdığı tek şey sahip rolünün girişidir (açar, kapatır) |
| `veritabani/rol` | Uygulama ve sahip rollerini ayıran, geri alan ve denetleyen SQL; provası ve CI'ı. Ajan yalnız denetimi koşar |
| `gocisi` | Göçü ayrı işte uygulanan ürünün göç kabı: imajı çeker, kabı açar, bitmesini bekler, sonucunu okur, siler |
| `docker`, `ghcr`, `openbao` | Docker (Swarm), GHCR ve OpenBao'yu okuyan istemciler (yalnız GET; OpenBao'ya giriş) |
| `ajan` | Ana döngü: yoklama, doğrulama, günlüğe alma, adımlar, sürme, sonra denetimleri |
| `cmd/skylab-deployer` | Komut (servis) |
| `internal/sahtegithub` | Testlerdeki sahte GitHub (yazım çağrılarını sayar) |

Kurallar depodaki bir dosyadan okunmaz. Depoda bir dosyayı değiştiren biri onaylayıcıyı, iş akışını ya da ürün
listesini değiştiremez; değişiklik incelenmiş yeni bir ajan sürümüyle gelir.

## İş akışlarının uyması gereken sözleşme

Toplu yayın ve ayar iş akışları ajana işi bir GitHub dağıtım kaydıyla (Deployment) verir. Ajan bir kaydı yalnız
aşağıdaki satırlardan birine bire bir uyuyorsa işler. GitHub, ortam onayı bekleyen her iş için kendisi de bir kayıt açar
(görev adı `deploy`); ajan onlara ve tabloya uymayan her şeye dokunmaz.

| Tür | Ne | Ortam | Görev adı (task) | İş akışı | Tetikleyici | Kaydı açan | Onay | Kaydı açan iş | Plan |
|---|---|---|---|---|---|---|---|---|---|
| toplu | Ürün yayını | `production`, `production-keycloak` | `deploy:toplu` | `toplu-yayin.yml` | elle başlatma | `skylab-release[bot]` | var | `yayin` | yapıt `plan-<deneme>` |
| plan | Ayar değişikliğinin planı | `plan` | `plan` | `ayar-uygula.yml` | main'e push | `github-actions[bot]` | yok | `plan` | ajan hesaplar |
| ayar | Onaylı planın uygulanması | `production-config` | `deploy:ayar` | `ayar-uygula.yml` | main'e push | `github-actions[bot]` | var | `uygula` | ajanın günlüğündeki plan |
| gorev | Tek seferlik görev | `production-config` | `deploy:gorev` | `gorev.yml` | elle başlatma | `github-actions[bot]` | var | `gorev` | yapıt `plan-<deneme>` |

Kayıt nasıl açılır:

- `ref` koşunun tam commit'idir (`ref: ${{ github.sha }}`); dal adı verilmez. `auto_merge: false`, `required_contexts: []`.
- Yük (`payload`) bir JSON nesnesidir, dize değil: `{"surum": 1, "kosu": <run_id>, "deneme": <run_attempt>, "plan_sha256": "<64 onaltılık>"}`.
  Onaysız plan kaydında `plan_sha256` yoktur. Anahtarlar küçük harf ve tekil; bilinmeyen alan reddedilir.
- Onaylı türlerde kaydı, ortam onayını bekleyen iş açar ve onaydan sonraki **ilk** adımda açar. Bir denetim düşerse kayıt
  hiç açılmaz.
- Plan dosyası bu iş onay beklemeye başlamadan önce, aynı denemede yüklenir: yapıtın adı `plan-<deneme>`, içinde yalnız
  `plan.json`, zip'li (`archive: false` kullanılmaz). Onaylayıcı onayı bu dosyayı görerek verir; ajan yalnız onu uygular.
- Yalnız tam yeniden koşu desteklenir. "Yalnız başarısız işleri yeniden koştur" eski denemenin planını taşır; ajan reddeder.
- Ayar ve plan kayıtları iş akışının main'deki en yeni koşusundan ve onun son denemesinden olmalı. Eski bir ayar
  koşusunu onaylamak, ondan sonra main'e girmiş ayarların üstüne eski durumu yazardı.

## Ajan bir kaydı nasıl doğrular

Sıra her türde aynıdır; ilk tutmayan kural kaydı reddeder:

1. Ortam ve görev adı tablodaki bir satır; kaydı açan beklenen App (`[bot]`); yük biçimi; `ref` = `sha`.
2. Ajanın günlüğünde bu kayıt ya da aynı onay (koşu + deneme) daha önce işlenmemiş: bir onay tek kayıt açar.
3. Koşu platform deposunun (çatal değil), beklenen iş akışının ve tetikleyicinin, dalı `main`, commit'i kaydın commit'i.
4. Commit main'in doğrudan geçmişinde (her birleşmenin main tarafı, en çok 1000 commit geride). Birleşmemiş bir dalın
   içeriği hiçbir zaman planlanmaz ya da uygulanmaz.
5. Kaydı açan iş o denemede tek ve gerçekten koşmuş (bir koşucuya atanmış, adımları var); kayıt o iş koşarken açılmış.
   Reddedilen bir onayın işi koşmaz; bu yüzden önceki denemenin onayı yeni denemenin kaydını geçirmez.
6. Onay geçmişinde bu ortam için en az bir onay var ve bu ortamı onaylayan her kişi ajanın listesinde (ad ve değişmez
   GitHub kimlik numarasıyla). Bekleyen bir dağıtım hiçbir zaman API ile onaylanmaz; bu kodda o çağrı yoktur.
7. Plan: yapıt tek, süresi dolmamış, bu koşunun ve commit'in, en çok 1 MiB, onay beklemesinden önce yüklenmiş;
   `plan.json`'un sha256'sı yükteki özet; dosya katı okunur ve kayıtla tutarlı (tür, ortam, koşu, deneme, commit), bu
   ajan sürümü için yazılmış, süresi dolmamış (en çok 24 saat).

Red kısa ve sabit bir neden kodudur (değer, ad ya da adres taşımaz). Ağ ve GitHub hataları geçicidir; kayıt sonraki
yoklamada yeniden denenir. GitHub'a giden özetlere hata metni değil yalnız sabit hata sınıfı (`github.HataSinifi`)
yazılır: ağ hatası metni sunucunun yerel adresini taşıyabilir.

## `plan.json` (sürüm 1)

```json
{
  "surum": 1, "tur": "toplu", "ortam": "production", "kosu": 0, "deneme": 1,
  "kaynak_commit": "<platform deposu commit'i, 40 karakter>", "ajan_surumu": "vX.Y.Z",
  "olusturma": "RFC 3339", "son_gecerlilik": "RFC 3339, oluşturmadan en çok 24 saat sonra",
  "urunler": [{"ad": "skymail-frontend", "kaynak_sha": "<40>", "agac": "<40>",
               "hedef_ozet": "sha256:<64>", "onceki_ozet": "sha256:<64>", "onceki_production": "<40>"}],
  "sonra": [{"urun": "skymail-frontend", "denetim": "dis-saglik", "saat": 6}]
}
```

- `hedef_ozet`: main'de test edilmiş imajın özeti; production'a yalnız bu dağıtılır. `onceki_ozet` ve
  `onceki_production`: yayından önceki durum (arada başka bir yayın girdiyse durmak ve geri dönmek için).
- Üründe isteğe bağlı `"duzeltme": true`: site yayından önce zaten sağlıksız, yayın onu düzeltiyor (aşağıda "Düzeltme
  yayını"). Yazılmamışsa yanlıştır. İşareti yayını başlatan kişi koyar, onay metninde görünür; ajan kendisi koymaz.
- `sonra`: yayından birkaç saat sonra yeniden koşulacak salt okur denetimler.
- Üründe `gocler`: yayının veritabanı göçleri. Veritabanı olan üründe her zaman vardır, olmayanda yoktur:

  ```json
  "gocler": {
    "production_son": "<production dalındaki son göç, 14 hane>",
    "onceki": ["<14 hane>"],
    "yeni": [{"surum": "<14 hane>", "sha256": "<göç dosyası, 64>", "kilit": ["mail_queue"], "agir": true,
              "dogrulama": "SELECT CASE WHEN … THEN 1 ELSE 0 END;"}],
    "onceki_acilir": true,
    "taban": "<14 hane>",
    "arada": [{"surum": "<14 hane>", "sha256": "…", "dogrulama": "…", "kaynakta_yok": true}],
    "yasak": [{"surum": "<14 hane>", "dogrulama": "…"}]
  }
  ```

  Sürümün hane sayısı ürünün göç kaydından gelir: `account-center`da 4, öbürlerinde 14. `onceki`
  yalnız göç aracı uyguladığı her göçü ayrı satırda tutan üründe yazılır ve orada zorunludur (aşağıda "Göç kaydının üç
  biçimi"): kaynaktaki eski göçlerin hepsi, sırayla; sonuncusu `taban`dır, yoksa `production_son`.

  `yeni`, kaynakta olup production dalında olmayan göçlerdir. `onceki_acilir`: production'daki imajın kendisinden yeni
  şemayla açıldığı kaynağından doğrulandı; yazılmamışsa geri alma metni bunu güvence olarak yazmaz.

  `arada` ve `taban` yalnız yarım kalmış bir yayından sonra gerekir. Production dalı ilerlemiş ama sunucuya yazılmamış,
  yarım kalan göçün kaydı bir öncekine onarılmış ya da dal geri alınmış olabilir; göçler geri alınmadığı için veritabanı o
  sırada production dalının gerisinde ya da ilerisindedir. `arada`, son doğrulanmış yayından bu yana araya giren ve `yeni`de
  olmayan göçleri, `taban` onlardan önceki son göçü taşır. Göç kaydı `taban`da (yoksa `production_son`da) ya da `arada` ve
  `yeni`deki göçlerden birinde olmalıdır; yayın, kayıttan sonraki ve kaynakta olan göçleri uygular. Kayıt `kaynakta_yok`
  işaretli bir göçteyken ondan yeni bir göç yayınlanamaz: göç aracı kaldığı yeri kaynakta bulamaz. (Her göçü ayrı satırda
  tutan araç kaldığı yeri aramaz, o üründe bu sınır yoktur.)

  Öbür alanlar her listede aynıdır. `kilit` dosyanın kilit başlığındaki tablolardır; yoksa ajan veritabanının tamamına
  bakar. `agir` göç, kilit kurallarından gerekçeyle muaf tutulmuş ya da o denetimden geçmemiştir. `yasak` bu yayında
  gitmemesi gereken göçlerdir. `dogrulama` göçün `<sürüm>.verify.sql` dosyasının metnidir ve zorunludur; blok yorum,
  ters bölü ve satır sonu ile sekme dışında denetim karakteri taşıyamaz.
- Ürünün Dokploy uygulaması, imajı, sağlık adresi ve veritabanı plandan değil, ajanın gömülü kataloğundan gelir.
  Katalogda canlı kipe açılabilen tek ürün `skymail-frontend`; göçsüz `skynotify-frontend` ile göçlü dört ürün
  (`skynotify-backend`, `skymail-backend`, `core-backend`, `account-center`) kapalıdır. Öbürleri hatta girdikçe eklenir.
  `skymail-backend` dışarıya açık değildir, sağlık adresi yoktur; toplu yayının tablosunda da yer almaz, bugün yayınlanamaz.
- Görev planı (`"tur": "gorev"`) yalnız bir `gorev` nesnesi taşır: `{"ad": "<görev>", "ozet": "<64 onaltılık>"}`. `ad`,
  `kaynak_commit`'teki `gorevler/<ad>/` dizini; `ozet`, oradaki iki dosyanın sha256'larının (`gorev.json`, sonra koşacak
  dosya; ham 32 bayt) art arda sha256'sıdır. Ne koşacağı planda yazmaz: ajan dosyaları kendisi alır, özet tutmazsa koşmaz.

## Göçlü ürünün kapıları

Göçü ajan yazmaz: yeni imaj açılırken bekleyen göçleri kendisi uygular. Ajan önce uygulanabileceğine, sonra
uygulandığına bakar. Kapılar hazırlıkta ve ilk yazımdan hemen önce koşar.

| Kapı | Tutmazsa |
|---|---|
| Göç kaydı temiz ve planın bildiği sürümlerden birinde (`production_son`, `yeni`, varsa `taban` ve `arada`) | durur |
| Kayda göre uygulanmış göçlerin doğrulama sorgusu 1, ötekilerin 0; yasak göçlerin 0 | durur |
| Önceki imajın yeni şemayla açıldığı kaynağından doğrulanmış (`onceki_acilir`) | durur |
| Göç kipi (`DATABASE_MIGRATIONS_MODE`) hem koşan serviste hem Dokploy kaydında `apply`; `core-backend`te yazılı olmaması da olur, uygulama onu `apply` sayar | durur |
| Docker'ın diskinde ve dökümlerin diskinde en az 15 GB boş | durur |
| Döküm alınabilir: `age` kurulu, alıcı dosyasında tek bir açık anahtar var | durur |
| Beş dakikadan uzun açık işlem, göçün tablolarında ve göç kaydında beş saniyeden eski kilit, o an kurulan indeks yok | bekler |
| Tamamlanmamış indeks yok | durur |
| Göçlerin tahmini süresinin iki katı, sağlık denetiminin yeni göreve tanıdığı süreye sığıyor | durur |
| Kilit kurallarından muaf göç 64 MB'tan büyük tabloya dokunmuyor | durur |

Kayıt production dalından iki yönde ayrılabilir. Önceki bir deneme göçleri uygulayıp düşmüşse veritabanı ileridedir (göçler
geri alınmaz); dal ilerleyip sunucuya yazılmamışsa geridedir. Yayın kayıttan sonraki göçleri uygular; uygulanacak göç yoksa
yalnız ilk iki kapı koşar. Bozuk bir doğrulama sorgusu beklemekle düzelmez, yayını durdurur.

Gölge kipte ortak kilit ajanda değildir ve bir okuma sihirbazın koşan göçünü bekletebilir: ajan her sorgudan önce kilidin
boş olduğuna bakar, doluysa sorguyu göndermez.

Göçü ayrı işte uygulanan üründe (bugün yalnız kapalı `account-center`, aşağıda) dört kapı başkadır: göç kipi `off` olmalı
ve bekleyen göç olmasa da bakılır (`account-center`da böyle bir ayar yoktur, aranmaz); tahmini sürenin iki katı sağlık
denetiminin payına değil göç işinin 15 dakikasına sığmalı; veritabanı rolleri ayrılmış düzende olmalı; koşan uygulamanın
veritabanı adresi ve sertifikası göç işinin kullanabileceği biçimde olmalı.

Dağıtımdan sonra kayıt planın son göçünde ve temiz olmalı, her göçün doğrulama sorgusu 1 vermeli, tamamlanmamış indeks
kalmamalı. Göç yarıda kalırsa (kayıt "dirty", aracın kilidi boş) ajan sürenin dolmasını beklemeden durur.

### Göç kaydının üç biçimi

Kaydın biçimi, tablosu ve araç kilidi katalogdadır; ajan yalnız okur, kaydı hiçbir üründe değiştirmez.

| Biçim | Ürün | Kayıt | Eksik eski göç | Düşen göç |
|---|---|---|---|---|
| `golang-migrate` | `skynotify-backend`, `skymail-backend` | tek satır: son sürüm ve `dirty` | araç atlar | kayıt `dirty` kalır, onarılmadan imaj açılmaz |
| `surum-satiri` | `core-backend` | göç başına satır, 14 haneli sürüm | araç uygular | kayda yazılmaz, sonraki açılışta baştan denenir |
| `dosya-adi` | `account-center` | göç başına satır, dosya adı; sürüm ilk 4 hane | araç uygular | aynı |

Göç başına satır tutan üründe kayıt küme olarak okunur: planın `onceki` göçlerinden biri kayıtta yoksa ya da planda olmayan
bir göç kayıttaysa yayın durur; yeni göçler arasındaki boşluk durdurmaz, araç onu da uygular ve ajan bunu yazar. Tanınmayan
tek bir satır bütün kaydı okunamaz yapar.

Bu iki biçimde düşen göç kayda bakarak anlaşılmaz. Göçler başlamış (kilit tutulmuş, kayıt ilerlemiş ya da geçersiz indeks
kalmış), kilit boş, göç eksik ve kayıt art arda üç okumada aynıysa ajan durur; hiçbir iz yoksa süre son emniyettir. Kayıt
onarımı yoktur. Yarım kalan indeks, yeni imaj göçü yeniden denerken düşürülmez: bir deneme onu tamamlamış olabilir ve
kayıtlı göç onu bir daha kurmaz. `core-backend` onu sonraki denemede kendisi temizler; önceki imaja dönüldüyse, hâlâ geçersiz
olduğu görülünce elle düşürülür.

## Veritabanı rolleri

Göçü ayrı işte uygulanan üründe (katalogda `ayri-is`) uygulama şemayı değiştiremez: `<uygulama>` grubu ve iki girişi yalnız
okur ve yazar, her şeyin sahibi girişi kapalı `<uygulama>_owner` rolüdür. Bugün bu düzende yalnız `account-center` var ve
kapalı: rolleri ayrılmadan yayınlanamaz. Öbür ürünlerde bu bölümün hiçbir şeyi koşmaz.

- Katalogda üç ad daha zorunludur: uygulama rolü, sahip rolü, göç kayıt tablosu. Sahip rolü uygulama rolünün `_owner`
  adlısı değilse ajan veritabanına gitmez.
- `veritabani/rol/denetim.sql` ajana gömülüdür; yayından önce ve dağıtımdan sonra salt okur koşar. Bir kural tutmazsa ya da
  dosyanın son satırındaki işaret görülmezse (dosya boş ya da yarım) ürün yayınlanmaz.
- Ayrımı ajan yapmaz. Ayıran ve geri alan SQL `veritabani/rol` dizinindedir; her değişiklikte ürünlerin göç dosyaları ve
  yayınlanmış imajlarıyla iki PostgreSQL sürümünde sınanır (`veritabani-rolleri.yml`).

**Sahip girişi.** Göç işi sahip rolüyle bağlanır; rolün girişi yalnız o iş sürerken açıktır. Sıra sabittir: rol denetimi, aç,
göç işi (en çok 15 dakika), kapat, rol denetimi. Açmanın bu sıradan başka yolu yoktur; tek çağıranı göç işidir.

- Parola 32 rastgele bayttır ve sunucunun saatiyle 20 dakika geçerlidir. Ajanın belleğinden yalnız göç işine geçer;
  Postgres'e parolanın kendisi değil, SCRAM doğrulayıcısı standart girdiden gider ve o oturumda deyim günlüğü kapalıdır.
- Kapatma girişi kapatır, parolayı siler, rolün açık oturumlarını sonlandırır. Göç işi hata verse, iptal edilse ya da ajan
  dursa da koşar; veritabanına ulaşılamazsa 45 saniye boyunca yeniden dener.
- Rol adı ürünün katalogdaki kaydından gelir. Rol süper kullanıcıysa, rol yönetebiliyorsa ya da uygulamanın rolüyse
  veritabanı deyimi yazmadan reddeder. Giriş zaten açıksa ajan ona dokunmaz, yayın durur.
- Ajan girişe açılınca, bir buçuk dakika sonra ve ardından on dakikada bir bakar; açık görürse ya da bakamazsa her turda.
  Göç işi koşmazken açık kalmış girişi kapatır ve postayla bildirir. Göç kabı yaşıyorsa, ortak kilit başkasındaysa ya da
  durum okunamıyorsa bekler; 25 dakikayı geçen bekleme ve kapatılamayan giriş postayla bildirilir, aynı neden altı saatte bir
  yinelenir. Gölge kipte ve ürünün anahtarı kapalıyken ajan girişe dokunmaz: göç işi koşmuyorsa elle kapatılması gerektiğini
  yazar. O durumda sahip rolü daha hiç görülmediyse (roller ayrılmamış, veritabanı yok ya da ulaşılamıyor) bu bir hata
  sayılmaz: bir kez yazılır, on dakikada bir en çok 15 saniye yeniden bakılır.

**Göç işi.** Yayın kapıları geçince, dağıtımdan önce koşar. Bekleyen göç yoksa hiçbiri olmaz: imaj çekilmez, giriş açılmaz.

1. Yeni imaj çekilir ve uygulamanın veritabanı adresine bakılır (giriş daha kapalıdır). Çekme dakikalar sürebilir;
   yayının bütün kapıları ondan sonra okunur.
2. Dokploy imaj alanı eski özete sabitlenir. İş yarıda kalırsa araya giren bir dağıtım yeni imajı açmasın.
3. Sahip girişi açılır, ürünün göç komutu (katalogda) yeni imajın `skylab-goc-<ürün>` adlı kabında koşar: koşan uygulama
   görevinin ağ alanında, salt okur dosya sistemiyle, yetkisiz. Adres kaba 0600 bir ortam dosyasıyla geçer, dosya kap açılınca
   silinir. Sandbox'ın dışarıdan kap kabul etmeyen ağında da production'da da aynı yol çalışır.
4. İş ancak komut 0 ile çıkar ve son satırında `{"event":"migrations","ok":true}` derse tutmuş sayılır. Giriş kapanır; göç
   kaydına, göçlerin nesnelerine ve rollere yeniden bakılır.
5. Yayın kapıları (GHCR özeti, Dokploy imaj alanı, koşan görevler, production dalının izi) yeniden okunur: iş dakikalar
   sürebilir ve ortak kilit elle yapılan bir yayını durdurmaz. Hepsi yerindeyse yeni özet yazılır ve dağıtım istenir.

| Olan | Sonuç |
|---|---|
| Komut hata verdi ya da 15 dakikada bitmedi, kayıt işten önceki sürümde ve temiz | hiçbir göç uygulanmadı: yayın baştan denenir, üç denemede durur. Önceki imajın görevi o sırada yeniden başlıyorsa sağlıklı olması 2 dakika beklenir |
| Kayıt yarıda (dirty), başka bir sürümde ya da okunamıyor; komut göç uygulayıp hata verdi; roller bozuk | durur, dağıtım istenmez, onarım adımları yazılır |
| Ajan iş sürerken durdu ya da öldü | kap koşmayı sürdürür; açılan ajan aynı kabın bitmesini bekler, girişi kapatır. Sonuç yukarıdaki iki satırdaki gibidir; iş tutmuşsa ya da nasıl bittiği bilinmiyorsa yayın baştan denenir, uygulanmış göç yeniden koşmaz |
| İş sürerken GHCR özeti ya da production dalı değişti | dağıtım istenmez; yayın baştan denenir ve ilk kapıda durur |
| İş sürerken imaj alanını başkası değiştirdi, planda olmayan bir imaj koşmaya başladı; önceki imaj 2 dakikada sağlıklı olmadı ya da ürün okunamıyor | durur; başkasının yazdığı alana dokunmaz, dağıtım istemez, sıradaki işi silmez. Ajan bu denetim sırasında ölürse yeniden başlayınca aynısını yapar |
| İş tuttu, dağıtım tutmadı | önceki imaj yeni şemayla açılabildiği için ajan kendiliğinden döner; ağır göç taşıyan yayında ve düzeltme yayınında dönmez |

Kap ajanın birimine bağlı değildir (`docker run -d`, bitişi Docker API'sinden okunur). Bu yüzden birimin `KillMode` ya da
durma süresi göçü kesmez. `--rm` de yoktur: kendini silen kabın çıkış kodu, ajan o an bakmıyorsa kaybolurdu. Bitmiş kabı,
sonucunu okuyan siler.

## Göçün doğrulama dosyası

Yeni her göçün yanında, uygulanıp uygulanmadığını söyleyen küçük bir sorgu durur. Ajan onu yayından önce ve sonra koşar.
Dosyası olmayan yeni göç yayınlanmaz; production'da zaten uygulanmış eski göçlerden istenmez.

- **Ad ve yer:** ileri göçle aynı dizinde `<sürüm>.verify.sql`. Örnek: `db/migrations/20261228100000_add_mail_notes.up.sql`
  için `db/migrations/20261228100000.verify.sql`. golang-migrate yalnız `<sayı>_<ad>.up.*` ve `.down.*` adlarını göç sayar;
  bu dosyayı atlar.
- **Biçim:** tek deyim, `SELECT CASE WHEN <koşul> THEN 1 ELSE 0 END;`. `FROM` ve `WHERE` yalnız parantez içinde
  geçebilir, böylece yanıt her zaman tek satırdır. Ters bölü, dolar tırnağı, tırnaklı ad ve blok yorum (`/* */`) yok;
  satır yorumu (`--`) olur. Satır sonları LF. En çok 8 KiB.
- **Sözleşme:** göç uygulanmadan önce `0`, uygulandıktan sonra `1`. Aynı yayındaki sonraki göçlerden sonra da `1` kalmalı.
  Göçün bıraktığı her kalıcı nesneyi sorar; eşzamanlı kurulan indekste yalnız varlık yetmez, `indisvalid` de sorulur:
  yarıda kalan kurulum geçersiz bir indeks bırakır.
- **Salt okur:** ajan metni Postgres'e bir değer olarak verir ve tek deyimlik bir imleç olarak, salt okur bir işlemde açar.
  İkinci bir deyim koşmadan reddedilir. Sorgu 15 saniyede kesilir, kilit için en çok 5 saniye bekler.
- **CI:** biçimi ve yazan sözcükleri ürün deposundaki ortak göç denetimi arar
  ([goc-denetimi.yml](https://github.com/skylab-kulubu/e-skylab/blob/main/.github/workflows/goc-denetimi.yml)). Denetim
  dosyasız bir göçü geçirse bile yayın onu durdurur.

```sql
-- 20261228100000: mail_notes tablosu ve süre indeksi
SELECT CASE WHEN
  to_regclass('public.mail_notes') IS NOT NULL
  AND EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('public.idx_mail_notes_due') AND indisvalid)
THEN 1 ELSE 0 END;
```

Göç dosyasındaki `-- kilit: tablo1, tablo2` başlığı, göçün dokunduğu var olan tabloları söyler. Ajan uzun işlem ve kilit
denetimini o tablolarla sınırlar; başlık yoksa ya da başlıktaki bir tablo veritabanında yoksa bütün tablolara bakar.

## Yayın öncesi döküm

Göç taşıyan yayından önce ajan ürünün veritabanının dökümünü alır: hazırlığın sonunda, imaj terfi etmeden. İlk yazım
başlarken döküm bir saatten eskiyse ya da dosyası değişmişse yenisi alınır. Üç denemede alınamazsa ajan durur. Döküm diske açık inmez: `pg_dump` çıktısı doğrudan
`age`'e akar, alıcı gece yedeğininkidir (`/etc/skylab-db-backup/age-recipient.txt`) ve özel anahtar sunucuda yoktur. Aynı
akış `pg_restore -l`'ye de verilir; ürünün tablolarının verisi listede yoksa ya da üç programdan biri düşerse dosya silinir
ve yayın başlamaz. Dosyalar `/var/lib/skylab-deployer/dokum` altındadır (0600, özeti kayıtta), 14 gün sonra ajan siler.
Ajan döküm sırasında ölürse kaptaki `pg_dump` bir süre daha koşabilir. Tuttuğu okuma kilidini göç öncesi kilit denetimi görür
ve o bitene dek yayın bekler.

Döküm bir geri alma yolu değildir: göçler geri alınmaz, önceki imaj yeni şemayla koşar. Son çaredir ve yayından sonra
yazılmış veriyi içermez.

## Aynı anda tek yazıcı

Ajan ve sihirbazlar sunucuya aynı anda yazmasın diye ikisi de aynı kilidi alır. Sözleşmenin tamamı bilet 27'de
("Ortak kilit sözleşmesi v1"); ajan tarafı `kilit` paketindedir:

- Dosya `/run/skylab-yayin.lock` (adı burada sabit), `flock` özel kilit. Dosya yoksa ilk alan oluşturur: 0644 (root
  olmayan sihirbaz da salt okur açıp kilitleyebilsin), içine yazılmaz, kesilmez.
- Ajan kilidi yalnız bir yazım evresi boyunca tutar (hazırlık, uygulama ya da geri alma; her biri ayrı) ve evre bitince
  bırakır (`kilit.Evre`). Kilit tutuluyorsa 30 saniye arayla yeniden dener; 60 dakikada alamazsa hiçbir şey yazmadan
  "ortak kilit boşalmadı" der. Beklerken durum "ortak kilit bekleniyor"dur.
- Kilidi aldıktan sonra çakışan işlere bakar; biri koşuyorsa kilidi bırakır ve aynı biçimde bekler (araya başka bir yazım
  girmiş olabilir, her alışta yeniden bakılır). Sonra `/run/skylab-yayin.sahip` dosyasına bilgi satırı yazar:
  `ajan|<ortam>/<dağıtım> <ürün>|<pid>|<UTC>`.
- Sihirbaz tarafı beklemez: kilit tutuluysa "sonra" der.

Çakışan işler (saat penceresi yok; yalnız iş gerçekten koşarken beklenir):

| Ne | Nasıl anlaşılır |
|---|---|
| Gece OpenBao rotasyonu | `openbao-rotate.service` etkin ya da `/run/lock/openbao-rotate.lock` tutuluyor |
| Gece veritabanı yedeği | `skylab-db-backup.service` etkin |
| Yazan bir sihirbaz adımı | açıklaması `SKY LAB ` ile başlayan geçici bir systemd servisi ya da zamanlayıcısı etkin (kanonik kütüphanenin uzun adımları ve bağlantı koparsa ayarı geri alan zamanlayıcılar; ön plandaki sihirbaz ölse de birim sürer) |
| Aylık bakım (her ayın ilk pazartesi 22:00) | adı `skylab-aylik-bakim` ile başlayan bir servis etkin (zamanlayıcısı bekletmez) |

Birimler okunamazsa da beklenir. Ajanın kendi birimleri (`skylab-deployer` önekli) bekletmez. Ajanın uzun komut koşan
yazan işleri (ör. veritabanı göçü) `skylab-deployer-<iş>.service` birimlerinde, yalnız kilit tutulurken koşar. Dokploy'a
giden iki kısa istek ajanın kendi sürecinden çıkar: süreç ölürse kilidiyle birlikte ölür, kilitsiz bir yazıcı kalmaz.
Dağıtımın kendisi Dokploy'da sürdüğü için yarım yayın işareti ilk yazımdan önce diske yazılır. Rotator kilidinin ve ortak
kilidin durumu kilidi almadan, çekirdeğin kilit tablosundan (`/proc/locks`) okunur: bir anlığına almak bile o anda
başlayan bir sihirbazı ya da rotasyonu durdurabilirdi. Gölge kipte ajanın ana döngüsü ortak kilidi hiç almaz, yalnız
durumunu okur; sihirbazın yayını sırasında yanında koşabilsin. Veritabanındaki bir okuma sihirbazın o an koşan göçünü
bekletebilir: gölge kipte veritabanına yalnız ortak kilit boşken bakılır, döküm hiç alınmaz.

## Günlük ve kaldığı yerden sürme

Günlük `/var/lib/skylab-deployer/gunluk` altındadır (dizinler 0700, dosyalar 0600):

```text
<dağıtım>/kayit.json       kayıt ve durumu (sürüyor, bitti, kaldı, reddedildi, elle kurtarıldı)
<dağıtım>/plan.json        onaylanan plan
<dağıtım>/adimlar.jsonl    adım adım sonuç ve kanıt
<dağıtım>/sonra.json       yayından saatler sonra yapılacak denetimler
<dağıtım>/yarim-yazim.json ajan production'a yazmaya başladı, sonuç henüz doğrulanmadı (yalnız canlı kip)
<dağıtım>/geri-alma.txt    veritabanı olan üründe yarım kalan yayının elle izlenecek komutları
<dağıtım>/elle-kurtarildi  kurtarma sihirbazının işareti: "tamamlandi" ya da "geri-donuldu"
sahip/<tür>-<koşu>-<deneme>  bu onayın hangi kayda verildiği (içinde kayıt kimliği)
ayar-plan/<koşu>-<deneme>.json  ajanın o ayar koşusu için hesapladığı plan: özeti, anı, motor motor özetler, public satırlar
```

- Kayıt önce geçici bir dizinde kurulur, onay O_EXCL bir dosyayla sahiplenilir, sonra dizin yerine taşınır: aynı onay
  iki kayda verilemez, yarıda kalan bir sahiplenme yarım dizin bırakmaz, disk dolu gibi geçici bir hata kaydı
  reddedilmiş yazmaz. Okunamayan bir kayıt öbürlerini engellemez; ayrıca bildirilir.
- Kayıt gölge kipte alındıysa, ajan sonra canlı kipe geçse bile o kaydın yazan adımları koşmaz: o yayını sihirbaz yaptı.
- Ajan yeniden başlarsa geçmiş adımları yeniden koşmaz. Sunucuya yazan bir adımın sonucunu bir iki ucuz okumayla
  doğrular; tutmuyorsa (arada biri değiştirdi) durur. Yarıda kalmış, düşmüş ya da beklemiş bir yazan adımı da önce
  kanıtla dener; sonuç yerinde değilse yeniden koşar (adımlar yeniden koşmaya dayanıklı yazılır). Salt okur adımlar yeniden koşmaz; pahalı denetimleri yeniden koşmak
  yalnız açık istekle olur.
- Her adımdan önce kurtarma işaretine bakılır. Kurtarma sihirbazı işi elle tamamladıysa ya da geri döndüyse ajan o
  işte hiçbir şey yazmaz, yalnız kaydı "elle kurtarıldı" diye kapatır. İşaret düz, küçük, yalnız sahibinin yazabildiği
  bir dosya değilse ya da değeri bilinmiyorsa ajan o kayıtta durur.
- Sonra denetimleri: plan "yayından N saat sonra bak" diyebilir. Zamanı gelince ajan salt okur denetimi koşar ve
  sonucu aynı kayda yazar. Denetlenecek koşul henüz oluşmadıysa (ör. ilk gerçek olay gelmedi) bir gün sonra yeniden
  dener; yedi denemeden sonra düşmüş sayar.

## GitHub'a giden özetler

Depo herkese açık. GitHub'a (dağıtım durumu, check run) yalnız `adım ürün: SONUÇ — ileti` biçiminde satırlar gider.
İletiler koddaki sabit metinlerden, sayılardan ve kısaltılmış özetlerden kurulur; dışarıdan gelen hata metni iletiye
girmez. Yazılırken her satır ayrıca süzülür (son süzgeç): adım ve ürün adlarında yalnız küçük harf, rakam ve `-`;
iletide Latin harfleri (Türkçe dahil), 0–9 rakamları ve `.,:;()[]/_+-—→#'` işaretleri, en çok 200 karakter; IPv4 ve
IPv6 adresi, IP taşıyan makine adı, adres (`://`), e-posta (`@`), ayar değeri (`=`), bilinen token önekleri ve 24
karakterden uzun tek parça yok (commit ve özet yalnız 12 karakterlik kısaltmayla yazılır: tam bir onaltılık dize
rastgele üretilmiş bir sırla aynı görünür). Uymayan ileti
`[ayrıntı sunucu günlüğünde]` olur. Ayrıntı sunucuda `/var/log/skylab-deployer/` altındaki 0600 tam günlükte kalır.
Hata postası yalnız platform sorumlusuna, bugünkü uyarı yolundan (`openbao-rotate --send-alert`) gider; gölge kipte posta yoktur.

## Canlı kip

Genel anahtar ve öbür üçünden en az biri açılmadıkça ajan hiçbir şey yazmaz; dördü de varsayılan kapalıdır:

- **Genel anahtar:** `-kip canli` (varsayılan `golge`).
- **Ürün anahtarı:** `-canli-urunler <ad,ad>` (varsayılan boş). Yalnız katalogda `CanliOlabilir` olan ürün kabul edilir;
  bugün bir tane var: `skymail-frontend`.
- **Ayar anahtarı:** `-canli-ayar` (varsayılan kapalı). Ajan ayar planını GitHub'a yazar ve onaylanan planı uygular
  (aşağıda "Ayar değişikliği"). OpenTofu state'inin yedek hedefi (`-tofu-yedek-hedefi`) olmadan açılmaz.
- **Görev anahtarı:** `-canli-gorev` (varsayılan kapalı). Ajan onaylı tek seferlik görevi koşar (aşağıda "Tek seferlik
  görev").

Eksik ya da çelişen ayarda ajan gölgeye düşmez, başlamaz. Planında anahtarı kapalı tek bir ürün bile olan yayın bütünüyle
gölgede izlenir. Bir kaydın kipi alındığı anda günlüğe yazılır ve değişmez. Anahtar yayın sürerken kapatılırsa ajan o
kayda dokunmaz; kayıt "sürüyor" kalır. Görev anahtarı kapalıyken görev kaydı canlı kipte de yalnız doğrulanır.

Toplu yayın kaydı için adımlar:

1. **Hazırlık** (ortak kilit altında): planın süresi dolmamış, yarım kalmış bir yayın yok, Dokploy anahtarı kabul ediyor,
   ürün başına yayın öncesi denetimler geçiyor. O an okunamayan bir kaynak en çok bir saat beklenir. Kilit ilk kez
   beklenirse kayda bir kez `queued` yazılır ("ortak kilit bekleniyor"). Göç taşıyan yayında en sonda döküm alınır.
2. **"hazırlık tamam"**: kayda `in_progress` yazılır. Kilit bırakılır.
3. **Terfi**: toplu yayının imajı terfi ettirip aynı kayda "terfi tamam" yazması beklenir. Hazırlık üç saatten eskiyse ya
   da planın süresi dolduysa ajan yazmadan durur.
4. **Uygulama**, ürün başına (ortak kilit altında, doğrulama ya da geri dönüş bitene dek):
   GHCR `:production`, production dalının izi, imaj alanı ve koşan görevler plandakiler olsun; Dokploy'da süren ya da
   sırada bekleyen bir dağıtım olmasın; site dışarıdan zaten sağlıklı, sayfası da derleme işaretiyle açılıyor olsun;
   yarım yayın işareti diske yazılsın; imaj alanı özetle yazılıp geri okunsun; dağıtım istensin; görevler yeni özette ve
   sağlıklı olsun; son denetimler geçsin. Dokploy meşgulse ya da siteye o an bağlanılamıyorsa kilit bırakılır, sonra
   yeniden denenir. Site kötü yanıt veriyorsa da öyle, ama en çok 5 dakika: imaj terfi etmiştir, tek bir yanlış yanıt
   yüzünden sunucuya yazılmadan kalmasın. Beş dakika aralıksız kötüyse ajan yazmadan durur.
5. **Geri dönüş**: denetim tutmazsa ürün hazırlıkta koşan özete döner ve o da doğrulanır; yayın düşmüş sayılır. Araya
   başka bir yayın girdiyse geri dönülmez: imaj alanında ajanın yazmadığı bir değer varsa üstüne yazılmaz, sıradaki
   dağıtım da silinmez. Ajan kapalıyken ya da beklerken elle yapılmış yayın da böyle korunur: alan her yazımdan, dağıtım
   isteğinden ve kuyruktan silmeden hemen önce yeniden okunur. Tek istisna `:production` etiketidir. Alan ilk yayından önce
   de onu taşıdığı için ajanın kendi değeri sayılır: elle `:production` ile yapılan yayın bu yayın sanılır ve bazı
   durumlarda eski özete döndürülür. Etiket zaten bu yayının imajını gösterir. Yayının özeti önceden de koşuyorsa dönülecek yer yoktur; ajan durur. Göç
   taşıyan yayında da durur (aşağıda). Veritabanı olan üründe planda göç olmaması yetmez: göç kaydı dönüşten hemen önce
   okunur, yayından önceki sürümde ve temiz değilse ajan dönmez. Görevler zaten eski özette ve sağlıklıysa, servis tanımı
   da o özete sabitse yalnız imaj alanı döner. Tanım hâlâ `:production` diyorsa (Swarm kendisi geri dönmüş ya da dağıtım düşmüş olabilir) eski özet
   yeniden dağıtılır: yoksa sonradan yeniden başlayan bir görev düşen imajla gelirdi.
6. **Sonuç**: kayda bir `success` ya da `failure`, commit'e bir check run, düşmüşse platform sorumlusuna posta. GitHub'a
   ulaşılamazsa sonuç günlükte durur ve yeniden denenir (durum 24 saat, check run ve posta bir saat).

Kilit terfiden sonra da beklenirse kayda bir kez daha `queued` yazılır. Bu bir sonuç değildir: yayına bakan neyin
beklendiğini görür, toplu yayın `success` ya da `failure` gelene dek beklemeyi sürdürür.

**Süreler** ürün başınadır (`uygula.UrunSureleri`). Göçsüz üründe yeni özet için 10 dakika (dağıtım 4, yerleşme 4,
doğrulama 2), tutmazsa geri dönüş için ayrıca 10 dakika. Bu kesin bir sınır değildir: başlamış bir denetim ortasında
kesilmez, yanıt vermeyen bir sitede süre yaklaşık 3 dakika aşılabilir. Yanlış yanıt düşüştür; siteye bağlanılıp yanıt alınamaması da
öyle sayılır. Görevler yeni özette sağlıklıyken yalnız siteye dışarıdan bağlanılamıyorsa 10 dakikanın sonuna dek
yinelenir ve geri dönülmez: eski imaj da aynı kesintinin arkasında kalırdı. Süre dolarsa yayın yarım kalmış sayılır,
insan bakar. Süreler ajanın o işe başladığı andan sayılır, kapalı kaldığı zaman sayılmaz. Veritabanı olan üründe yeni
görev göçleri açılırken uygular: dağıtım ve yerleşme 12'şer dakika beklenir, yön başına 26 dakika eder. Göçü ayrı işte
uygulanan üründe süreler göçsüz üründeki gibidir; göç işi (en çok 15 dakika) ayrıca sürer.

Site kaydı ileride Cloudflare vekiline alınırsa "yanıt yok arızadır" kuralı yeniden düşünülmeli: bağlantıyı o zaman site
değil vekil kurar, vekil ile sunucu arasındaki kesinti de sitenin arızası gibi görünür.

**Dokploy kuyruğu** bütün uygulamalar için ortaktır ve dağıtımları tek tek işler. Ajan isteğinden sonra araya başka bir
uygulama girerse sırada geçen süre yukarıdaki sürelerden sayılmaz. Sıra 5 dakikada gelmezse ya da Dokploy isteği
kaybederse ajan isteği kuyruktan siler, imaj alanını eski özete döndürür ve yayını sonra yeniden dener; koşan görevlere
dokunulmamıştır, düşüş sayılmaz. Üç denemede başlamazsa durur. Geri dönüşte istek silinmez: sırası gelince eski imajı
dağıtır ve sonuç metni bunu söyler.

Dokploy sıradaki işin kimin olduğunu söylemez. Kuyruk 5 dakikadan uzun tıkalıyken aynı uygulama için imaj alanı
değiştirilmeden istenen bir dağıtım, ajanın isteğiyle birlikte silinebilir. Ajan bir ürünü yayınlarken o ürün Dokploy'dan elle dağıtılmaz.

**Önceki yayın geri alındıysa** GHCR `:production` düşen imajda, sunucu eski özette kalır. Sonraki yayın (düzeltme ya da
geri alma) yine de çıkabilir; tutmazsa düşen imaja değil koşan özete dönülür.

**Düzeltme yayını.** Site yayından önce zaten sağlıksızsa olağan bir yayın çıkmaz: hazırlık düşer. Düzeltme bu durumda
yayını başlatırken konan açık bir işaretle çıkar (`"duzeltme": true`); onaylayan kişi onu onay metninde görür. İşaretli
üründe yayından önceki görev ve site sağlığı yalnız bilgi olarak yazılır, hiç koşan görev olmaması da yayını durdurmaz.
İşaret yalnız ölçülen sağlık kötüyse geçerlidir: görevler ve site sağlıklıysa hazırlık düşer, siteye bağlanılamıyorsa
beklenir. Bağlantıyı kurup yanıt vermeyen site ölçülmüş sayılır ve kötüdür. Yeniden başlayan bir görev en çok bir dakika
boyunca yeniden okunur, ancak o sürede açılamazsa işareti geçerli kılar.
Yayın tutmazsa ajan kendiliğinden geri dönmez: eski imaj da bozuktu, durur ve insan bakar. Öbür kapılar (özetler, imaj
alanı, dalın izi, Dokploy kuyruğu) ve yayından sonraki denetimler aynen kalır. Toplu yayın sihirbazı hatta alınmış bir
ürünü yayımlamaz; bozuk siteyi düzeltmenin olağan yolu budur.

**Ajan arada ölürse** dağıtım Dokploy'da sürer. Yeniden başlayan ajan kilidi alır, yarım yayın işaretini görür, önce
Dokploy'daki dağıtımın durumunu ve koşan özeti okur; aynı dağıtımı ikinci kez istemez. Okunamayan bir kaynağı süresi
dolana dek yeniden okur. Geri dönüş sırasında öldüyse dönüşü sürdürür. Göç taşıyan yayında dağıtım daha istenmemişse
kaldığı yerden sürmez: göçü dağıtım başlatır ve kapılar ölmeden önceki an için geçerliydi. İmaj alanını eski özete
döndürür, yayını kapıları yeniden okuyarak baştan dener.

**Yayın yarım kaldıysa** (ne yeni ne eski özet doğrulanabildi ya da süre doldu) ajan durur, işaret yerinde kalır ve yeni
bir yayın başlatmaz. İmaj terfi edilmiş ama sunucuya hiç yazılmamışsa sonuç satırı ve posta bunu
ayrıca söyler. Kurtarma sihirbazı işi bitirip kendi işaretini koyunca ajan kaydı "elle kurtarıldı" diye kapatır.

**Göç taşıyan yayın tutmazsa** ajan geri dönmez ve veritabanına yazmaz. Göç yarıda kalmışsa önceki imaj da açılmaz; hangi
adımın gerektiğine veritabanına bakan bir kişi karar verir. Check run ve posta adımları kısaca söyler. Komutların tamamı
(göç kaydının onarımı, önceki imajın tam özeti, kaydı kapatan işaret, dökümün yeri) yalnız sunucudadır:
`/var/lib/skylab-deployer/gunluk/<dağıtım>/geri-alma.txt` (0600). Metin, durduğu anda göç kaydına, yarıda kalan göçün
doğrulama sorgusuna ve tamamlanmamış indekslere bakılarak yazılır. Kayıt temizse de uygulanmış göçlerin nesnelerine ve
yarım kalmış indekslere bakılır: göç aracı kaydı doğru görünen bir göçü yeniden uygulamaz. Önceki imaja dönmeyi yalnız
ajanın kendi kararı da buysa yazar. Düzeltme yayınında, aynı özetin yeniden dağıtıldığı yayında ve yeni imaj sağlıklıyken
siteye yalnız dışarıdan bağlanılamadığında imaj alanına dokunulmaz. Önceki imajın yeni şemayla açıldığını yalnız plan bunu
doğrulanmış olarak taşıyorsa söyler.

### Ayar değişikliği

Plan kaydında ajan bütün motorların planını hesaplar ve günlüğe yazar. Önce değişecek kaynakların satırlarını
`skylab-deployer-plan` check run'ına, sonra tam özeti dağıtım durumuna yazar: onay ekranı özet gelince açılır, onaylayıcının
bakacağı satırlar o anda yerindedir. Bir motor planlayamazsa, satırlar GitHub'a sığmazsa ya da bir saat boyunca yazılamazsa
kayıt `failure` olur, onay istenmez.

Onaydan sonra açılan ayar kaydında, her adım ortak kilit altında:

1. **Karşılaştırma:** bütün motorlar yeniden planlar; biri onaylanandan farklıysa hiçbir şey yazılmaz. Yarım kalmış bir ürün
   yayını varsa en çok bir saat beklenir; buna her motordan önce de bakılır.
2. **Uygulama:** motorlar tek tek, sabit sırayla: RabbitMQ sandbox, RabbitMQ production, OpenTofu. Her biri uygulanmadan hemen
   önce yeniden planlar ve özeti onaylananla karşılaştırılır. Planı boş olan motor da çağrılır: RabbitMQ sandbox'ı başarısını
   orada kaydeder (production bu kaydı arar), OpenTofu state'ini orada yazar. Biri düşerse sonrakiler başlamaz.
3. **Sonuç:** motor motor sonuç `skylab-deployer-ayar` check run'ındadır. İş durduysa posta gider.

- **Duran motor.** Motor kendisinin gidermeyeceği bir fark görürse durur ve hiçbir şey yazmaz. Yalnız o motor atlanır, öbürleri
  uygulanır; iş yine de KALDI ile biter. Onaya durmuş olarak sunulan motor, nedeni sonradan kalksa da uygulanmaz.
- **Kapalı motor.** Ajan RabbitMQ'yu (`-rabbitmq`) o ortam için açmadan başlatıldıysa planda ve sonuçta "kapalı" satırı çıkar,
  broker'a hiç bakılmaz. Commit `rabbitmq/` tanımlarını değiştiriyorsa iş KALDI ile biter, öbür motorlar yine uygulanır.
  Bekleyen bir onay varken `-rabbitmq` değiştirilmez: ajan "motor ayarı onaydan sonra değişti" deyip durur, yeni koşu açılır.
- **Yarıda kalan uygulama sürdürülmez.** Motor hata verirse ya da ajan o sırada ölürse kayıt KALDI ile kapanır: kalan iş artık
  onaylanan plan değildir. İş akışı yeniden koşturulur, yeni plan yeniden onaylanır. İki motorun arasında ya da kilit
  beklerken ölen ajan ise kaldığı yerden sürer.

### Tek seferlik görev

Görev tek adımdır, ortak kilit altında bir kez koşar. Ajan `gorevler/<ad>/` dizinini onaylı commit'ten alır ve özetini
onaylananla karşılaştırır. Yarım kalmış bir ürün yayını varsa en çok bir saat bekler, planın süresi dolduysa koşmaz.

- **Teşhis** (`sorgu.sql`): tek deyim, salt okur işlemde; süresi 60 saniye. İki kapısı vardır:
  - Sorgu kendi giriş rolüyle koşar (`skylab_teshis`, `veritabani/teshis-rolu.sql`): yalnız ürünün şemasını okur, parolası
    yoktur, hiçbir role üye değildir. Ajan rolü kurmaz; her sorgudan önce ona bakar, fazla yetkisi varsa sorguyu koşmaz.
  - Tanımın denetimi izin listesidir: ürünün tabloları, birkaç sistem tablosu ve istatistik görünümü, sayılı işlevler. Başka
    bir sistem adı ya da işlev çağrısı içeren görev onaya çıkmadan düşer. Ayraçsız işlev çağrısını (`x.ad`) sütundan
    ayıramaz; onu rol durdurur.
- **Betik** (`betik.sh`): systemd'nin o koşu için açtığı, root olmayan bir kullanıcıyla geçici bir birimde koşar
  (`skylab-deployer-gorev-<kayıt>.service`). Dosya sistemi salt okurdur; ajanın durum dizini, sunucunun sır dizinleri ve
  Docker görünmez. İnternete çıkar, sunucunun kendi adreslerine ve özel ağlara bağlanamaz.
- **Sırlar** `kv/ops` → `gorev/<ad>` kaydının `value` alanından okunur; görev ajanın öbür kayıtlarını isteyemez. Değer
  komut satırına, ortama, birim özelliğine ya da diske yazılmaz: systemd `LoadCredential` ile ajanın bir soketinden okur,
  betik `$CREDENTIALS_DIRECTORY/<ad>` dosyasında bulur.
- **Çıktı** yalnız `gorev.json`'da sayılan adlar ve değerlerdir (en çok dokuz haneli sayı ya da önceden yazılmış bir ad).
  Başka bir satır basılırsa iş KALDI ile biter ve o satır hiçbir yere, tam günlüğe de yazılmaz. Teşhis sorgusunun verdiği
  sayı GitHub'a yazılmaz, yalnız sunucudaki tam günlüğe girer; dışarıya sınıf adları çıkar. Betiğin hata metni sırları
  silinerek yalnız sunucudaki tam günlüğe yazılır.
- **Yarıda kesilme:** ajan betik koşarken ölürse yeni ajan ilk iş olarak kalan birimi durdurur ve kaydı KALDI ile kapatır;
  betik yeniden koşmaz. Teşhis bir şey yazmadığı için yeniden koşar.

Sonuç `skylab-deployer-gorev` check run'ındadır; görev durduysa posta gider.

## Gölge kipte ne yapar

Yayını sihirbaz yapar, ajan aynı yayını yanında izler ve sonucu sunucuda basar; çıktı sihirbazınkiyle karşılaştırılır.
Ajan sunucuya, Dokploy'a ya da GitHub'a hiçbir şey yazmaz; GitHub token'ı da yalnız okur.

Toplu yayın kaydı için adımlar:

1. **Doğrulama**: kayıt ajanın işi ve onaylı mı (yukarıda).
2. **Kapılar**: ortak kilidin ve çakışan işlerin durumu (gölge kipte kilit alınmaz, beklenmez; "canlı kipte beklerdi"
   diye yazılır) ve Dokploy API'sinin ajanın anahtarını kabul etmesi.
3. **Hazırlık**, ürün başına: GHCR'daki `:production` özeti plandaki yayın öncesi özetle aynı (arada başka bir yayın
   girmemiş); Dokploy uygulaması var, kaynağı docker, kayıt defteri kimliği boş; koşan görevler tek bir özette ve
   sağlıklı; imaj alanı `:production` ya da o özet. Koşan özet `:production`'dan farklıysa (önceki yayın terfi edip geri
   alınmış ya da sunucuya hiç yazılmamış) hazırlık bunu yazar ve geçer: düzeltme yayını da geri alma yayını da
   çıkabilmeli. Ajan kaydı en geç bir yoklama (30 sn) sonra alır; sihirbaz o arada terfi ettirdiyse yayın öncesi durum
   artık okunamaz, hazırlık "sihirbaz önde" bilgisiyle geçer.
4. **Uygulama**: gölge kipte koşmaz, günlüğe "gölge kip: yazılmadı" geçer.
5. **Doğrulama**, ürün başına: ajan koşan görevlerin plandaki hedef özete geçmesini bekler (yayını sihirbaz yapıyor;
   planın süresi dolarsa düşer). Swarm güncellemesi sürüyor, yeni görevin sağlık denetimi başlıyor ya da Dokploy
   dağıtımı koşuyorsa yine bekler (sihirbaz da Swarm güncellemesinin bitmesini bekler). Sonra: GHCR `:production` test
   edilmiş özet; Dokploy imaj alanı o özet; son Dokploy dağıtımı bitmiş; Swarm güncellemesi tamam; bütün görevler o
   özette ve sağlıklı; dış sağlık adresi üç kez art arda beklenen kodu veriyor; ön yüzde dışarıdan açılan sayfadaki
   derleme işareti (`dpl=<commit>`) plandaki kaynak commit; ürünün production dalının başı bu toplu
   yayının izini (`(toplu <koşu>)`) taşıyor. Düşerse geri dönüş kararı yazılır: yayın göç taşımıyorsa ajan önceki
   özete kendisi dönerdi, taşıyorsa durup geri alma adımlarını yazardı.
6. **Sonra**: planın istediği sonra denetimleri zamanlanır.

Sihirbazın kapılarıyla farklar (pilot karşılaştırmasında açıklanır): gölgede ürünün production dalındaki iz yalnız
bilgidir (birleştirmeyi sihirbaz yaptı, iz onun); düşmüş bir son Dokploy kaydı gölgede yalnız bilgidir (sihirbaz, koşan
özet zaten hedefteyse dağıtım istemez; canlı kipte ajan kendi dağıtımına bakar ve düşüş sayar); sihirbazda olmayan bir
denetim olarak son Dokploy dağıtımının bitmiş olması ve sayfadaki derleme işareti aranır. Görev özeti, sağlık ve GHCR okuması sihirbazla aynı yoldan
yapılır (görev → kap → imaj → kayıt defteri özeti; sağlık adresinde yönlendirme izlenmez).

Ayar planı kaydında ajan onaylı commit'in içeriğini alır, bütün motorların planını hesaplayıp özetini günlüğe yazar;
ayar kaydında planı yeniden hesaplayıp onaylananla karşılaştırır (uygulamaz). Görev kaydında tanımı onaylı commit'ten
alıp özetini onaylananla karşılaştırır (koşmaz).

## OpenTofu motoru

Ayar planı ve ayar kayıtlarında ajan şunları yapar (`motor/tofu`, `icerik`):

1. **İçerik**: kaydın commit'inin arşivini GitHub'dan alır. Arşivin taşıdığı commit kimliği kaydınkiyle aynı olmalı;
   yalnız ayar dizinleri (`tofu/`, `rabbitmq/`) açılır, yalnız düz dosya ve dizin, `..` ve mutlak yol yok, boyut sınırlı. Yarım açılmış
   içerik motora verilmez. GitHub'a o an ulaşılamazsa bir saat beklenir.
2. **Denetim**: CI'daki güvenlik kuralları (`motor/tofu/denetim`) aynı commit'te yeniden koşar; bulgu varsa OpenTofu hiç
   başlatılmaz.
3. **Araçlar**: OpenTofu ve sağlayıcı ilk kullanımda resmî sürüm adreslerinden indirilir ve ajanın kodundaki sha256
   özetleriyle doğrulanır; sağlayıcı yerel aynaya konur, OpenTofu yalnız oradan kurar (ağdan sağlayıcı kurulmaz, kilit
   dosyası salt okur).
4. **Kimlikler vekilde**: OpenTofu'ya gerçek OpenBao token'ı ya da Dokploy anahtarı verilmez. Ajan koşu başına iki yerel
   vekil açar (yalnız 127.0.0.1, koşuya özgü rastgele anahtarla): OpenBao vekili yalnız kökün transit anahtarıyla veri
   anahtarı üretme ve çözmeyi geçirir, kısa ömürlü token'ı kendisi ekler; Dokploy vekili yalnız kökün izin listesindeki
   API uçlarını geçirir (planda yalnız okuma uçlarına GET, uygulamada ek olarak yazma uçları; liste ajanın kodunda,
   bugün boş: Dokploy kökü hiçbir kaynak yönetmiyor).
5. **Yalıtım**: OpenTofu her çağrıda ayrı, geçici bir systemd biriminde, root olmayan `skylab-tofu` kullanıcısıyla koşar;
   ağı yalnız 127.0.0.1'e açık (vekiller), dosya sistemi salt okur, ajanın durum dizini ve sunucudaki sır dizinleri
   gizli, süreç listesi ve IPC ayrı, sistem çağrıları süzgeçli, bellek ve görev sayısı sınırlı. Birimde yalnız içerik
   ve araçlar (salt okur), koşunun çalışma dizini ve kökün OpenTofu state dizini (yazılabilir) görünür. Ortam
   değişkenleri birim özelliğine ya da diske yazılmaz: ajanın kendi ikilisi (`skylab-deployer tofu-sarmal`) ortamı
   standart girişten alıp OpenTofu'yu başlatır. Birim adları ortak kilit sözleşmesine uyar: planlar
   `skylab-ajan-okuma-tofu-*`, uygulama `skylab-deployer-tofu-*`.
6. **Dizinler**: kökün ajan dizini (yalnız root) onaya sunulan ve uygulanan planların şifreli kopyalarını, hata
   dökümlerini ve son yedek işaretini tutar ve birime hiç verilmez. OpenTofu'nun state'i onun altındaki `tofu/`
   dizinindedir; yalnız o dizin yalıtımlı kullanıcıya verilir. Ajan o dizinden ve çalışma dizininden okurken bağlantı
   izlemez, yalnız düz dosya kabul eder ve oraya yazmaz.
7. **Şifreleme**: state ve plan dosyası OpenTofu'nun istemci tarafı şifrelemesiyle (AES-GCM, OpenBao transit anahtar
   sağlayıcısı) yazılır. Ayarı ajan verir (`TF_ENCRYPTION`); kök yalnız "zorunlu" der, ayar gelmezse OpenTofu şifresiz
   yazmaz. Anahtar adları kök başına (`transit/prod` altında `tofu-<kök>`).
8. **Plan**: `tofu plan -detailed-exitcode -out` → `tofu show -json` → normal plan: değişecek kaynakların adresi, eylemi
   ve önceki/sonraki değerleri (değerler dahil, sayılar metin olarak), çıktı değişiklikleri ve OpenTofu sürümü; zaman
   damgası, değişken değerleri, dış değişiklik raporu ve değişmeyen kaynakların değerleri atılır. Özet bunun
   sha256'sıdır. Public satırlar kaynak türü, adı, eylemi ve değişen özniteliklerin adlarıdır (değer ve count/for_each
   anahtarı yok); OpenTofu dışında değişmiş bir kaynağın satırı bunu söyler (plan o değişikliği geri alıyor olabilir).
9. **Uygulama** (yalnız ayar anahtarı açıkken): motor onaydan sonra planı kendisi yeniden hesaplar; özet onaylananla
   aynı değilse hiçbir şey uygulamaz. Aynıysa o taze şifreli planı `tofu apply` ile uygular (OpenTofu, plandan sonra
   state değiştiyse reddeder). Uygulamadan önce planın kopyası (yenilenmiş canlı değerleri şifreli taşır) saklanır;
   uygulama düşerse OpenTofu'nun bütün hata çıktısı (kurtarma için basılan şifreli state dahil) ajan dizinine yazılır.
   Uygulamadan sonra plan boş olmalı. Yedekleyici verilen motor, değişen şifreli state'i
   uygulamadan hemen sonra kopyalar; uygulama düşse de. Yükleme düşerse ajan önce yirmi dakika, sonra bir saate dek
   uzayan aralıklarla yeniden dener; üçüncü düşüşte, sonra günde bir posta gönderir. Ürün yayınları bu denemeleri
   beklemez; yalnız ayar kaydı işlenirken yapılan yükleme en çok bir dakika bekletir.
   State değişmese de kopya yedi günde bir yenilenir.

**Ayar anahtarı kapalıyken uzak yedekleme de kapalıdır.** Ajan motora yedekleyici vermez ve `-tofu-yedek-ayari` dosyasını
okumaz. `-tofu-yedek-hedefi` varsayılan olarak boştur. Dolu bir hedef, istemciler kurulmadan reddedilir.
Bu kontrol `calis`, `bir-kez` ve `dokploy-olc` için `-tofu=false` verilse de geçerlidir.

Plan özetinin iş akışına dönüşü (canlı kip): ajan plan kaydına `success` durumu yazar, açıklaması
`plan <64 onaltılık özet>`; değişen kaynakların satırları check run'a gider. `ayar-uygula.yml` bu açıklamayı yalnız
ajanın App'inin yazdığı durumdan okur ve onaydan sonra ayar kaydının `plan_sha256` alanına koyar. Ayar anahtarı kapalıyken
özet yazılmaz; uygula işi koşmaz, onay istenmez.

### Dokploy sağlayıcısının salt okur ölçümü (`skylab-deployer dokploy-olc`)

Bu komut, Dokploy'un topluluk sağlayıcısının okuyabildiği kaynakları ve eksik kalan ayarları ölçer.
Dokploy'a yalnız okuma isteği gönderir. OpenTofu geçici bir dizinde içe aktarma planı üretir.
Plan uygulanmaz, state saklanmaz. Plan koşuya özel bir anahtarla şifrelenir. Aynı çalışma dizininde ikinci
ölçüm başlayamaz. İş bittiğinde geçici dosyalar silinir.

Komut yalnız `SKY LAB Production` ve `SKY LAB Sandbox` projelerinin varsayılan ortamlarını tarar. İki projenin
de ortam adı `production` olabilir. Bu yüzden her proje ve ortam için tekil kimlik aranır. Ayrıntı yanıtındaki
servis kimliği, ortam kimliği ve `appName` içindeki proje adı listeyle uyuşmazsa kaynak atlanır ve sayılır.
Yönetilmeyen Forms, Inscribed, Arge ve site uygulamaları ölçüme alınmaz. Katalogdaki site adı production'da
`main-frontend`, sandbox'ta `skylabsite` olarak geçer. `-olcum-haric` ek ad parçalarını virgülle ayırarak
dışarıda bırakır. Uygulamalar alan adları ve bağlarıyla ölçülür. Postgres ve Redis servislerinin kendisi
ölçülür. Compose, MariaDB, Mongo, MySQL ve libsql servisleri yalnız sayılır.

Raporda bulunan ve içe aktarma planına giren kaynakların sayıları ayrıdır. Her plan adresi tekil olmalı ve
beklenen bir içe aktarmayı göstermelidir. Sıfır fark, sağlayıcının kendi okuduğu durumdan üretilen planı
anlatır. Dokploy'da dolu olup içe aktarılan durumda boş kalan alanlar, sağlayıcıda karşılığı bulunmayan
uygulama alanları ve içeriği doğrulanamayan Swarm ayarları ayrıca sayılır. Okunamayan kaynaklar ile
okunup geçerli yapılandırma üretilemeyen kaynaklar ayrı gösterilir.

Ortam metinlerinde OpenBao referansı olmayan ve sır gibi görünen satırlar sayılır. JSON raporunda `sir_adlari` her birinin
yerini, alanını ve değişken adını verir. `durum` alanı `bak` ise satır düz sır olabilir. `ayar` ise adın eki ve değerin
biçimi bilinen bir ayara uyar (`…_MODE=log` gibi bir kip, `/run` ya da `/etc` altında `…_FILE`, `/token` ile biten
`…_TOKEN_URL`, sayı taşıyan `…_TTL`) ve sayıma girmez. Sınıflama izin listesiyledir (`agent/motor/tofu/sir`): adı ya da
biçimi ne sır ne de olağan bir ayar olarak tanınan satır `taninmayan` listesine girer. Bu liste boş değilse "düz sır yok"
sonucu o satırlar için geçerli değildir; satıra Dokploy'da bakılır. OpenBao başvurusu sır sayılmaz, yolu da yazılmaz;
yanında düz metin varsa o metin ayrıca sınıflanır. `#` ile kapatılmış satır da sınıflanır: düz sır görünürse `sir_adlari`
listesine `yorum: true` ile girer, görünmezse yalnız `atlanan_yorum` içinde sayılır. Biçimden anlaşılamayanlar bilinen
sınırdır: sıradan bir ada verilmiş sözcük gibi ya da kısa bir parola, en çok altı haneli bir sayı, okunabilir görünen
küçük harfli bir dizi ve tek harfli bayrağın değeri (`-p X`) temiz görünür. Sır adlı bir satırda `${{environment.X}}` gibi iç başvurular `bak` çıkar: asıl değer ortam satırındadır.
Değer hiçbir yere yazılmaz. Ortam düzeyindeki ortak metin proje listesinde yoktur, `environment.one` ile okunur. Okunamazsa rapor o düzeyi
“ölçülemedi” diye belirtir.
Rapora ve günlüğe ham sağlayıcı hataları yerine hata sınıfları yazılır. `-olcum-raporu` ile seçilen JSON
dosyası 0600 izniyle yazılır. Komut hata verirse önceki dosyayı güncel saymayın. `tamamlandi` ölçümün
bittiğini gösterir. Sonucu değerlendirirken atlanan, eksik ve ölçülemeyen alanlara da bakın.

Nasıl koşulur: sunucuda root olarak, servisle aynı OpenBao kimliğiyle (`LoadCredential=role_id:…`,
`LoadCredential=secret_id:…`) geçici bir systemd biriminde:
`systemd-run --wait --pipe --collect -p LoadCredential=role_id:<role_id dosyası> -p LoadCredential=secret_id:<secret_id dosyası> /usr/local/sbin/skylab-deployer dokploy-olc -bao-adresi <OpenBao geçidi>`.
OpenTofu ve sağlayıcı yalıtımlı birimde (`skylab-tofu` kullanıcısı) koşar.


## Gece farkı

`-gece-farki` ile ajan her sabah 07.00'de (İstanbul) canlı ayarların `main`'deki istenen hâlden ayrılıp ayrılmadığına
bakar (`fark`). Varsayılan kapalıdır. Yalnız okur: motorların salt okur `Drift` yarısını kullanır, hiçbir farkı düzeltmez.

| Kaynak | Nereden |
|---|---|
| `tofu-<kök>`, `rabbitmq-<ortam>` | ajanda açık olan motorun planı, `main`'in başına göre |
| `openbao-politika`, `keycloak-eslemeler` | sunucudaki gece denetimlerinin son sonucu; bunlar kendi postalarını gönderir |
| `github-ayarlari` | deponun dal kuralları ve ortamları, [`github/ayarlar.json`](../github/README.md) ile karşılaştırılır |
| `ansible` | ayrı anahtar, `-gece-farki-ansible` (varsayılan kapalı): sunucu ayarları, [Ansible'ın denetim kipiyle](../ansible/README.md); önce `ci/ansible.sh kur` |
| `tofu-cloudflare` | henüz yok; "kapalı" görünür |

- **Dört durum var:** fark yok, fark, okunamadı, kapalı. Okunamayan kaynak "fark yok" sayılmaz. Başka bir denetimin 24
  saatten eski sonucu okunamadı sayılır. Kurulmamış denetim ve açılmamış motor kapalıdır, hata değildir. Canlıda olmayan bir
  RabbitMQ servis girişi de farktır: motor, girişin henüz açılmadığını mı yoksa silindiğini mi bilemez.
- **Posta:** o sabah yeni ya da değişmiş bütün farklar tek postadır ve yalnız işletme alıcısına gider. Süren fark yeniden
  postalanmaz. Okunamayan kaynak öğleye kadar saat başı yeniden denenir; o sabah hiç okunamadıysa yazılır, sürerse haftada
  bir yinelenir. Kendi postasını gönderen denetimin okunamadığı da yazılır, çünkü hiç koşmadıysa kendi postası da gitmemiştir.
  Açık bir kaynağın kapanması bir kez yazılır.
- **Issue:** ayrı anahtar, `-gece-farki-issue` (yalnız canlı kipte). Kaynak başına tek issue vardır; fark değişince metni
  güncellenir, kapanınca issue kapanır, okunamayan ya da kapalı kaynağınki açık kalır. Elle kapatılan issue, fark değişmedikçe
  yeniden açılmaz. Depo herkese açık olduğu için metinde değer yoktur; OpenTofu kaynağının ya da kuyruğun adı yazılır,
  kullanıcı, izin, GitHub ayarı ve başka denetimlerin farkında yalnız kaynağın adı kalır.
- **Birleşmiş ama uygulanmamış değişiklik de farktır:** ajan iki durumu birbirinden ayıramaz.
- **Zaman:** gece işleri (yedek, parola değişimi, politika ve Keycloak denetimleri) 07.00'ye kadar biter. O sırada bir
  kayıt işleniyor ya da sunucuda başka bir iş koşuyorsa ölçüm bekler; sürerken başlarsa sonucu atılır. Posta gitmezse ya da
  ölçüm atılırsa saat başı yeniden denenir. Öğleden sonra yalnız o anda işlenen kayıt beklenir: takılı kalmış bir kayıt
  denetimi sessizce kapatmasın.
- Ölçüm, posta ve issue yazımı ayrı iş parçasında koşar; ürün yayınları onları beklemez, orada bir panik ajanı düşürmez.
  Aynı motorun ayar kaydı ölçümün bitmesini en çok 3 dakika bekler.
- Durum `/var/lib/skylab-deployer/gece-farki.json` dosyasındadır; silinirse süren farklar bir kez daha postalanır.

`skylab-deployer gece-farki` aynı kaynaklara bir kez bakar ve sonucu yazar; posta göndermez, durum dosyasına dokunmaz. Bir
kaynak okunamazsa 1 ile çıkar. Servis koşarken de kullanılabilir, ama ayar kaydı sürerken koşma: OpenTofu'nun
state kilidini tutar, uygulama düşebilir. Kimliği `dokploy-olc` gibi `systemd-run` ile alır.

## Kurulum için sözleşme (bilet 07)

- İkili: bu deponun `vX.Y.Z` Release'indeki `skylab-deployer-linux-amd64` (ya da arm64). `Yayın ajanı sürümü` iş akışı
  onu bir kez derler ve kaynak kanıtını imzalar. Kurulumda doğrulanır:
  `gh attestation verify skylab-deployer-linux-amd64 --repo skylab-kulubu/skylab-infra --signer-workflow skylab-kulubu/skylab-infra/.github/workflows/ajan-surum.yml --source-ref refs/heads/main --deny-self-hosted-runners`
  ve `sha256sum -c SHA256SUMS --ignore-missing`.
- Servis: `skylab-deployer calis -bao-adresi <OpenBao adresi>`, root, `StateDirectory=skylab-deployer` (günlük
  `/var/lib/skylab-deployer/gunluk`), `LogsDirectory=skylab-deployer` (tam günlük `/var/log/skylab-deployer`). Tek
  seferlik deneme: `skylab-deployer bir-kez …`. Sürüm: `skylab-deployer surum`.
- Ürünler: `skylab-deployer urunler`, katalog sırasıyla her ürün için `<ürün>|<ortam>|<yok|acilista|ayri-is>` yazar
  (son alan göç düzeni). Seçenek almaz, hiçbir ayar, sır ya da servis okumaz. Çıkış 0 listenin tamam olduğunu söyler; fazladan
  sözcükte 64, yazılamazsa 1. Sunucu betikleri satırı bütün olarak karşılaştırdığı için satıra alan eklenmez.
- OpenBao: ajanın AppRole kimliği systemd `LoadCredential=role_id:…` ve `LoadCredential=secret_id:…` ile gelir
  (`$CREDENTIALS_DIRECTORY`). Okuduğu kayıtlar (KV v2, bağlama `kv/ops`): `deployer/github-app` (App kimliği ve anahtarı;
  github-uygulamalari sihirbazı yazar) ve `deployer/dokploy` alanı `value` (ajanın kendi Dokploy API anahtarı; bilet 07
  yazar). Yollar `-bao-mount`, `-github-app-yolu`, `-dokploy-yolu`, `-dokploy-alani` ile değişebilir. Ajan her
  okumada AppRole ile yeniden giriş yapar (Dokploy anahtarı on dakikada bir, 401'de hemen) ve token'ı iptal etmez:
  AppRole `secret_id_num_uses=0`, token ömrü kısa (ör. `token_ttl=5m`, `token_max_ttl=15m`) olmalı. Politika yalnız
  okuma.
- Dokploy anahtarı gece dönerse ajan 401 alınca anahtarı OpenBao'dan yeniden okur ve bir kez yeniden dener; Dokploy'a
  ulaşılamazsa kayıt düşmez, planın süresince bekler.
- Ajan, Docker'daki `dokploy` servisinin 3000/TCP için yayınladığı tek yerel portu bulur ve anahtarı her
  kullanışında yeniden doğrular. Port bulunamazsa veya değişirse anahtar gönderilmez. Port değiştiyse yeni
  eşlemeyi doğrulayıp ajanı yeniden başlatın.
- Docker üzerinden keşif kullanmayan bir kurulumda yönetici, doğruladığı Dokploy API adresini
  `-dokploy-adresi` ile verebilir. Bu durumda Docker port denetimi yapılmaz.
- Ajan, Dokploy ve OpenBao isteklerinde HTTP yönlendirmelerini izlemez. Adresler doğrudan etkin
  hizmete ulaşmalıdır. Kurulumun yerel OpenBao geçidi bu koşulu sağlar.
- Ajan yoklama aralığı varsayılan 30 saniye (`-aralik`).

- Görev anahtarı açılacaksa AppRole politikasına `kv/ops` altında yalnız okuma için `gorev/*` eklenir; soket dizini
  `/run/skylab-deployer-gorev`'i ajan kendisi açar. Sıra: ajanda `-canli-gorev`, sonra depo değişkeni `GOREV_ACIK`. Tersi
  olursa iş akışı sonucu gelmeyecek bir kaydı bekler.

## Kimlik

Ajanın GitHub App'i `skylab-deployer`'dır; anahtarı OpenBao'da `kv/ops` → `deployer/github-app` kaydındadır. Ajan bu
anahtarla yalnız `skylab-infra` deposuna ve o anki kipin izinlerine daraltılmış bir saatlik token ister. Gölge kipin
izinleri yalnız okumadır (`actions`, `contents`, `deployments`, `metadata`), yani gölge kipte GitHub'a yazmak token
düzeyinde de olanaksızdır. Canlı kipte bunlara yalnız dağıtım durumu ve check run yazma eklenir (`deployments: write`,
`checks: write`). Gece farkının issue'ları için ayrı bir token istenir (`issues: write`): App'te bu izin yoksa yalnız issue
yazımı düşer. Token yalnız bellekte durur, bitmeden 5 dakika önce yenilenir ve basıldığında `[gizli]`
yazar. GitHub'ın verdiği token'ın izinleri ya da depoları istenenden farklıysa token kullanılmaz.

## Bilinen sınırlar

- Ayar, plan ve görev kayıtlarını iş akışının kendi token'ı açar. Depoya yazma izni olan biri kendi dalındaki bir iş
  akışından da aynı kimlikle kayıt açabilir. Bu kayıt yalnız onaylayıcının onayladığı ve henüz işlenmemiş bir planı
  gösterebilir: planın içeriği değiştirilemez. Ayar uygulamasında ajan onaydan sonra planı yeniden hesaplar ve
  onaylananla aynı değilse durur. Kalan etki erken tetikleme ya da asıl kaydı "işlendi" diye düşürmektir.
- Onay anı GitHub API'sinde yok. "Plan onaydan önce hazırdı" kanıtı, onay bekleyen işin oluşturulma anıdır (GitHub bir işi
  beklediği işler bitince oluşturur).
- Göçü bekleten kapılar yazımdan hemen önce koşar ama o an başlayan bir işlem göçün tablo kilidini almasını yine
  engelleyebilir. Ajan aynı imajı kendiliğinden yeniden dağıtmaz; görev kendisi yeniden denemezse durur.
- Göç işi koşan bir uygulama görevi ister (ağ alanı onundur). Görev iş sırasında yeniden başlarsa göç kabının veritabanına
  yolu kesilir, sunucu yeniden başlarsa kap da ölür. İkisinde de iş düşer; göç yarıda kaldıysa ajan durur.
- Göçü ayrı işte uygulanan üründe ajanın kendiliğinden dönmesi göçlerin yalnız genişlettiği varsayımına dayanır. Kilit
  kuralları tablo ve sütun düşürmeyi yakalar; işlev, görünüm, tetikleyici ya da kısıt düşürmeyi ve veri silmeyi yakalamaz.
  Önceki imajı çalışır bırakmak göçün yazarının ve incelemesinin işidir.
- Yoklama ile çalışır (webhook yok): sunucuya gelen bağlantı açılmaz.
- Görev betiğinin adları çözebilmesi için sunucuda systemd-resolved'ın yerel çözücüsü (127.0.0.53) kullanılmalı; başka bir
  yerel çözücüye bağlanamaz, betik düşer.
- Teşhis rolü ürünün bütün tablolarını okur, kişi verisi olanlar da içindedir. Sorgunun ne okuduğunu onaylayan denetler;
  dışarıya yalnız sınıf adları çıkar. Rol kurulduktan sonra eklenen tablo okunamaz, `teshis-rolu.sql` yeniden koşulur.
