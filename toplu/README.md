# Toplu yayın

[Toplu yayın iş akışı](../.github/workflows/toplu-yayin.yml) seçilen tek bir
ürün için bir plan hazırlar. Bugün göçsüz `skymail-frontend` ve
`skynotify-frontend` ile [göç taşıyan](#göçlü-ürün) `skynotify-backend`, `core-backend` ve `account-center` seçilebilir. İnsan onayından sonra aynı kaynağı yeniden denetler. Yazma açıksa ardından [yayımlar](#gerçek-yayın), kapalıysa
(gölge) dağıtım kaydının taslağını bellekte kurup durur.

## Anahtarlar

İki depo değişkeni de varsayılan kapalıdır. İş akışı onları veya ortam
kurallarını değiştirmez.

| `CD_ACIK` | `CD_YAZ` | Sonuç |
|---|---|---|
| `true` değil | ne olursa olsun | Hiçbir iş koşmaz, plan ve onay yoktur. |
| `true` | seçilen ürünü saymıyor (ya da boş) | Gölge: plan, onay ve yeniden doğrulama. GitHub'a ve sunucuya hiçbir şey yazılmaz, uygulama anahtarı işe verilmez. |
| `true` | seçilen ürünü sayıyor | Onaydan sonra gerçek yayın. |
| `true` | tabloda olmayan bir ad da taşıyor | Plan işi durur. |

`CD_YAZ` yazması açık ürünlerin boşlukla ayrılmış adlarıdır, örneğin
`skymail-frontend`. Hatta yeni giren bir ürün adı oraya yazılana kadar gölgedir.

Kip onaya bağlıdır. Onay metni gerçek yayında "Onay verilince bu plan canlıya
çıkar" der ve kip ikinci SHA-256 değerine girer. Değişken onay beklenirken
değişirse koşu durur, gölge koşunun onayıyla yayın yapılamaz.

## Başlatma ve onay

Yayını GitHub web arayüzünden başlatın. Actions bölümünde **Toplu yayın** için
**Run workflow** seçilir. Dal `main` olmalıdır. Aynı
ortamın koşuları sırayla çalışır. İş akışının denetlediği `workflow_dispatch`
olayı tek başına başlatma yöntemini kanıtlamaz. Ortam onayını yalnız yetkili
kişi GitHub arayüzünden verir.

| Girdi | Anlamı |
|---|---|
| `urunler` | [Ürün tablosundan](urun/urun.go) tek bir ad. |
| `kaynak_sha` | İsteğe bağlı, 40 küçük onaltılık karakter. Boşsa main'in ilk ebeveyn zincirindeki uygun son kaynak aranır. Açık hedef verilmişse başka bir commit seçilmez. |
| `yasak_goc` | Göçlü üründe, main'e girmiş ama bu yayında gitmemesi gereken göçlerin sürümleri, boşlukla ayrılmış: `account-center`da 4, öbürlerinde 14 hane. Başka uzunluktaki sürüm reddedilir. Seçilen kaynakta ya da production'da olan bir göç yasaklanamaz, plan durur. Göçsüz üründe boş bırakılır. |
| `geri_al` | Varsayılan kapalıdır. Açıkken daha eski bir kaynak için tam SHA zorunludur. O kaynağın ağacı ve imajı yeniden yayımlanır, sürüm etiketi açılmaz. Sandbox'ın şu anki hali yalnız bilgi olarak onay metnine yazılır, geri almayı durdurmaz. |
| `duzeltme` | Varsayılan kapalıdır. Site şu an sağlıksızsa ve yayın onu düzeltiyorsa açılır. Plana ve onay metnine yazılır. Ajan yayından önce sağlığı ölçer: görevler ve site sağlıklıysa durur, değilse yayını yapar ama tutmazsa önceki imaja kendiliğinden dönmez. |

Main ile production dallarının uçları aynı ağacı taşıyorsa ve seçilen kaynak
da bu ağaçtaysa `plan` işi "Ana dal ile production dalı aynı, yayınlanacak
değişiklik yok." yazıp başarıyla biter. Plan yüklenmez ve onay istenmez. Burada
iki dalın Git ağaçları karşılaştırılır, sunucuda çalışan imaja bakılmaz.
Geri almada ağacı farklı, daha eski bir kaynak için plan yine hazırlanır.
Main ilerlemişken production ile aynı ağacı taşıyan bir kaynak seçilirse iş
hatayla durur. İki ileti de yarıda kalmış bir yayından nasıl çıkılacağını söyler.

İlk yayın ve production ile aynı ağacı hedefleyen plan desteklenmez. Kaynak
commit'i ile production ağacı, main dalının son 600 ilk ebeveyn kaydında
bulunmalıdır. Bağımlı olunan PR aynı kapsamda daha önce yer almalıdır.
Dış bağımlılık, ayar gereksinimi veya zorunlu Keycloak rolü varsa iş durur.
İsteğe bağlı rol denetlenemediği için yalnız uyarı sayısına yansır.

1. `plan` işi kapsamı, etiketleri, göç ve bağımlılık denetimlerini, testleri,
   imaj kanıtını ve sandbox'ı değerlendirir. Sandbox sağlıklı olmalı ve kaynağı
   ya da main'de ondan sonraki bir commit'i çalıştırmalıdır (sayfasındaki
   `dpl=<commit>` işareti). İşaretli sayfası olmayan üründe yalnız sağlık okunur. Sandbox'ı olmayan üründe (`account-center`) hiçbir şeye bakılmaz, kanıt testler ve imajdır. Onay metni ikisini de söyler. Koşunun özetinde kaynak, kapsam dışında kalan PR'lar,
   açılacak sürüm ve notunun tam metni, geçerlilik süresi ve iki SHA-256 değeri
   görünür.
2. Özet ve yapıt incelendikten sonra `production` ortamının onayı GitHub'da
   verilir veya reddedilir.
   [Ortamın zorunlu onayı korunur ve dağıtım kaydı açılmaz](https://docs.github.com/en/actions/how-tos/deploy/configure-and-manage-deployments/control-deployments#using-environments-without-deployments).
   Dağıtım kaydını bu ortam değil, gerçek yayında yayın uygulaması açar.
3. `yayin` işi, izinli onaylayıcının GitHub kullanıcı adını ve değişmez kimlik
   numarasını denetler. Yapıtı indirir ve sabit kaynaktan yeniden kanıt toplar.
   Production başı, imaj özetleri, onaylanan kapsam veya sürüm notu değişmişse
   durur.
   Kaynak sınırından sonra birleşen PR'lar ikinci özette de kapsam dışında kalır.
   Dağıtım kaydı yalnız koşu ve deneme numaralarını ve doğrulanan `plan.json`
   dosyasının SHA-256 değerini taşır. Gölge koşuda bu gövde gönderilmez.

Bir denetim geçmezse günlükteki iletinin sonunda duran kapının adı yazar:
`kaynak`, `kapsam`, `etiket`, `test`, `imaj`, `imza`, `sandbox`, `göç` veya
`sürüm` (önceki sürüm ya da ondan beri main'e girenler okunamadı).
Onaydan sonraki yeniden okuma da aynı adları kullanır. Ham hata metni
yanıt veya adres içerebileceği için günlüğe yazılmaz. Göç kapısı ek olarak bu depoda yazılmış sabit bir neden cümlesi verir.

Eksik veri veya erişim hatası başarı sayılmaz. Plan en çok 24 saat geçerlidir.
Yeniden denemek için bütün işleri yeniden çalıştırmak gerekir. Tek başına
`yayin` işi eski bir denemenin planıyla ilerleyemez.

## Gerçek yayın

Yazımlar `skylab-release` uygulamasının bir saatlik belirteciyle yapılır: biri
yalnız bu depoda dağıtım kaydı yazar, öteki yalnız ürünün deposuna. Anahtarı
`production` ortamının sırrıdır, yani ancak onaydan sonra okunabilir.

1. **Dağıtım kaydı** açılır. Sunucudaki ajan planı kendisi doğrular, imajı
   indirir ve "hazırlık tamam" yazar. Bu ana kadar hiçbir şey değişmez.
2. **Yayın PR'ı** açılır: main'de test edilen ağaç, production ucunun üstünde
   tek commit. Denetimler geçince plan, imaj kanıtı, production dalı ve hazırlık
   bir kez daha doğrulanır ve PR squash ile birleşir.
3. **Terfi.** Ürünün imaj akışı test edilmiş imaja `production` etiketini
   koyar. Yeniden derleme görülürse yayın durur.
4. Kayda **"terfi tamam"** yazılır. Ajan sunucuyu yeni özete geçirir, doğrular,
   tutmazsa önceki özete döner ve sonucu kayda yazar. Ajan ortak sunucu kilidini
   beklerken kayıtta `queued` görünür, bu bir hata değildir.
5. **Sürüm.** Main commit'ine `vX.Y.Z` etiketi ve Release açılır, ürünün sürüm
   akışı aynı imaja sürüm etiketlerini ekler. Not, onay metninde görünen nottur,
   yalnız production commit'i eklenir. Yayın sürerken sürümün adı ya da notu
   onaydakinden farklı hale geldiyse Release açılmaz. Geri almada bu adım yoktur.

`plan` işinin okuma belirteci taslak Release'leri göremez. Aynı sürüm adını
taşıyan bir taslak ancak yayından sonra, sürüm açılırken fark edilir ve sürüm
adımı orada durur.

Her bekleme sınırlıdır ve toplamı işin altı saatlik sınırının altında kalır.

### Göçlü ürün

| Ürün | Göç dosyaları | Kayıt | Göçü kim uygular |
|---|---|---|---|
| `skynotify-backend` | `db/migrations/<14 hane>_<ad>.up.sql` | son sürüm | açılan imaj |
| `core-backend` | aynı | sürüm başına satır | açılan imaj |
| `account-center` | `migrations/<4 hane>_<ad>.sql`, geri göç yok | dosya adı başına satır | dağıtımdan önce ajanın ayrı işi |

Plan, ajanın veritabanında ne bekleyeceğini yazar:

- **Yeni göçler** production dalının ağacı ile kaynağın ağacının farkıdır, PR listesinden çıkarılmaz. Production'daki
  bir göç dosyası kaynakta silinmiş ya da değişmişse plan durur. Göç dizininde ürünün adlarına uymayan bir `.sql` de durdurur.
- **Göç başına satır tutan üründe** araç kayıtta olmayan her göçü uygular, eski numaralı olsa da. Plan bu yüzden
  production'daki bütün göçleri de listeler (`onceki`): biri kayıtta yoksa ya da kayıtta planın bilmediği bir göç varsa
  ajan durur. Yeni göçler numara sırasıyla yayınlanır: production'daki son göçten küçük numaralı yeni göç planı durdurur.
- **Son doğrulanmış yayından beri dala giren göçler** ayrıca listelenir. Önceki yayın yarıda kaldıysa veritabanı onları
  almış da almamış da olabilir. Hangi yayının sunucuda doğrulandığı dağıtım kayıtlarından okunur (en çok 20 yayın
  geriye). Aynı koşu yeniden denendiyse son denemesine bakılır. Geçmişte bir geri alma varsa ondan önceki yayının göçleri de
  sayılır, çünkü geri alma göçleri veritabanından silmez. Hattın dışında yapılan yayın doğrulanmış sayılır, veritabanı planın
  beklediği sürümde değilse ajan durur.
- **Göç denetimi.** Kaynağın `Migrations` koşusu yeşil olmalı. Koşunun `goc-denetimi` raporu bu commit'in olmalı ve
  her göçün dosya özetini, kilit kuralları sonucunu ve doğrulama sorgusunu taşımalı. Rapor yalnız koştuğu anda production'da
  olmayan göçleri yazar. Kaynağın raporunda olmayan göç son 20 yayının kaynaklarının raporlarında da aranır. Orada da
  yoksa plan durur ve ileti hangi `Migrations` koşusunun yeniden çalıştırılacağını söyler. GitHub bir koşuyu ilk koşudan sonra
  [30 gün içinde](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/re-run-workflows-and-jobs) yeniden
  çalıştırır, rapor 90 gün saklanır. Süreler geçtiyse main'in daha yeni bir commit'i seçilir.
- **Doğrulama sorgusu.** Her göçün yanında `<sürüm>.verify.sql` bulunur, `account-center`da `migrations/verify/` içinde
  ([sözleşmesi](../agent/README.md)). Metin plana ancak raporda aynı SHA-256 ile "geçti" yazıyorsa girer.
- **Önceki imajın yeni şemayla açılması.** Ürünün kendi belgesi (tablodaki `Belge` ve `Cumle`) bunu production'daki
  sürümünde söylemiyorsa göç taşıyan plan durur. Kaynağın tanımadığı göçler veritabanında olabilecekse (geri alma)
  aynı cümle kaynakta da aranır. Cümle imajın açıldığını söyler, sorgularının çalıştığını söylemez: sütun, tablo ya da işlev
  kaldıran bir göçten sonra önceki imaj hata verebilir. Onay metni bunu yazar.

Göç dosyası değiştiren her PR `goc-incelendi` etiketi taşımalı. Etiket son göç değişikliğinden sonra konmuş olmalı. Geri
almada etiket ve kaynağın raporu aranmaz, çünkü geri alma göç uygulamaz ve göçleri geri almaz. Yarıda kalmış bir yayından
geri alınıyorsa o yayının göçleri için onun raporu yine okunur.

Onay metni göçleri, dokundukları tabloları, kilit kurallarından muafiyetleri ve gerekçelerini gösterir. Göç taşıyan yayın
tutmazsa ajan önceki imaja kendiliğinden dönmez, adımları yazıp durur. Göçü ayrı işte uygulanan üründe (`account-center`) iş
tutmazsa yeni imaj hiç dağıtılmaz; göçler bittikten sonra yeni imaj tutmazsa ajan önceki imaja kendiliğinden döner.

Göç bilgisi taşıyan planı yalnız onu tanıyan ajan sürümü kabul eder. Bugünkü `v0.6.0` böyle bir planı reddeder ve hiçbir
şey değişmeden yayın durur. Göçlü ürünü açmadan önce ajanın yeni sürümü kurulur ve `akis.AjanSurumu` ona çekilir.

`CD_YAZ`'a yazılmadan önce `core-backend` ve `account-center` için ayrıca şunlar gerekir:

- Tablodaki `Cumle` ürünün `Belge` dosyasına girmiş ve göç taşımayan bir yayınla production'a çıkmış olmalı.
- `account-center`da veritabanı rolleri ayrılmış, ürünün `ci.yml` akışındaki `deploy` işi kaldırılmış olmalı: o iş production
  dalı ilerler ilerlemez, göçler uygulanmadan dağıtım ister. Yayınlanan kaynağın main koşusunda bu iş duruyorsa plan durur.
- Kurtarma aracı iki ürünü de tanımalı; kataloğu satır satır okur.

### Yarıda kalan yayın

İş özetinin sonunda yayının nerede durduğu yazar.

| Nerede durdu | Canlının hali | Ne yapılır |
|---|---|---|
| Birleşmeden önce | Hiçbir şey değişmedi. Kayıt ve PR kapatılır. | İş akışı baştan başlatılır. |
| Birleşti, ajana bildirilmedi | Production dalı yeni ağaçta, sunucu eski imajda. | Hat aynı kaynağı ikinci kez yayımlamaz. Kurtarma sihirbazı çalıştırılır, main'e yeni bir commit birleştirilir ya da `geri_al` ile eski bir kaynağa dönülür. |
| Ajana bildirildi | Sonucu ajan belirler. | Dağıtım kaydındaki son duruma bakılır. |
| Yayın doğrulandı, sürüm açılamadı | Yeni sürüm canlıda. | Yalnız sürüm etiketi elle tamamlanır. |

Ürünün production imaj koşusu (terfi) kırmızı olursa yayın orada biter. O
koşuyu sonradan elle yinelemek hattı sürdürmez: etiket ilerler ama ajana haber
gitmez, sunucu eski imajda kalır. Tablodaki ikinci satır geçerlidir.

Göç taşıyan yayın yarıda kaldıysa iki hal ayrıca ele alınır:

- **Doğrulama sorgusu yanlış yazılmış.** Sorguyu main'de düzeltmek tek başına yetmez: dosya production dalında da
  olduğu için değişikliği `Migrations`ı kırmızı yapar. Sıra şudur: `geri_al` ile önceki kaynağa dönülür (o kaynakta
  bulunmayan göçün sorgusu koşulmaz), düzeltme main'e girer, main'in `Migrations` koşusu yeşil olur, yeniden
  yayımlanır. Göç veritabanında kaldığı için ikinci kez uygulanmaz, yalnız sorgusu koşar.
- **Yarım yayının göç denetimi raporu artık yok** (90 gün geçti). Plan "Bu yayın elle yapılır" diye durur: göç production
  dalında olduğu için yeni koşunun raporuna girmez. Yarım yayını sunucuda tamamlamak da yetmez, çünkü ajanın dağıtım
  kaydına yazdığı `failure` değişmez ve sonraki plan yine o raporu arar. Elle yapılan yayının dağıtım kaydı yoktur, hat onu
  doğrulanmış sayar ve sonraki yayından sürer.

Koşu iptal edilirse komut aynı temizliği yapmaya çalışır, ama GitHub süreci on
saniye içinde kapatır. Terfi bildirilmeden kesilen koşunun kaydında ajan yalnız
hazırlık yapmıştır, hazırlık üç saatte eskir ve sunucu değişmez.

### Production'a doğrudan düzeltme yok

Hattaki ürünün production dalına elle PR birleştirilmez. Birleştirilirse
production ağacı main'in geçmişinde bulunmaz ve plan `kaynak` kapısında durur.
Acil düzeltme de main'e girer ve hatla çıkar. Yine de doğrudan birleştirme
gerekirse ürün `CD_YAZ` değişkeninden çıkarılır ve hattın dışında yayımlanır.

## Ürün tablosu

Ürünün GitHub ve sandbox tarafı [`toplu/urun`](urun/urun.go) tablosundadır: test ve imaj akışlarının adları, dal
korumasının istediği iş, sandbox'ın sağlık adresi ve varsa derleme işaretli sayfası, göçlü üründe göç dizini, dosya adları
ve denetimi. Çoğu ürün `checks.yml` ve `ghcr.yml` ile ortak imaj akışını kullanır; `account-center` testini ve imajını kendi
`ci.yml` akışında yapar, imaj kanıtında imzalayan da o akıştır. `core-backend` aynı yayında iki imaj daha terfi ettirir
(`YanImajlar`); ajan onları sunucuya koymaz, onay metni adlarını yazar.
Production'daki yerini [ajanın kataloğu](../agent/politika/politika.go) söyler. Ad
iki tabloda ve iş akışının `urunler` seçeneklerinde aynıdır.

`skynotify-frontend`in iki işi hattın dışındadır: yönetim panelindeki modülü ayrı imajdır ve
[kendi kaydıyla](../panelmodul/README.md) terfi eder, bildirim şablonlarını ürünün `seed-templates.yml` akışı yazar. Şablon
değiştiren bir yayından sonra o akış elle başlatılır.

`skymail-frontend` ile göçlü üç ürünün planı, kanıt özeti ve onay metni bütünüyle `toplu/kaynak/testdata` altında sabittir. Yeni bir ürün eklemek onları
değiştirmemeli. Ajan sürümü ya da onay metni bilerek değiştiyse dosyalar
`go test ./toplu/kaynak -run Altin -altin-yaz` ile yeniden yazılır.

## Planın bütünlüğü

`plan-<deneme>` yapıtı yalnız [ajanın okuyabildiği](../agent/README.md)
sürüm 1 `plan.json` dosyasını içeren bir ZIP arşividir. Arşiv ve dosya ayrı
ayrı en çok 1 MiB olabilir. Birinci SHA-256 değeri dosyanın ham baytlarına
aittir. İkinci değer aynı plana, geri alma seçimine, gerçek yayın olup
olmadığına, ekip listesine, kapsam kanıtlarına ve sürüm notuna bağlıdır. Bu ayrıntılar ajanın dosyasına eklenmez.

İşler arasında yapıt kimliği ve özetler doğrudan plan işinin çıktılarıyla
aktarılır. Yapıtın bu koşuya, bu denemeye ve iş akışının çalıştığı commit'e
ait olması gerekir. Onay bekleyişi başladıktan sonra üretilen yapıt reddedilir.
Kanıtlar salt okuma izinli koşu belirteciyle toplanır. Ürün deposunun gerekli
verileri bu belirteçle okunamıyorsa işlem durur. İmaj kanıtını doğrulayan
[GitHub CLI 2.100.0](https://github.com/cli/cli/releases/tag/v2.100.0)
Linux amd64 paketinin [SHA-256 değeri](https://github.com/cli/cli/releases/download/v2.100.0/gh_2.100.0_checksums.txt)
iş akışında sabittir.

## Yerel denetim

Depo kökünde aşağıdaki testler sahte GitHub yanıtları ve geçici dosyalar
kullanır. Bir iş akışı başlatmaz.

```bash
go test -mod=readonly -p 1 ./toplu/...
```
