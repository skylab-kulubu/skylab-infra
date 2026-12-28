# Yayın ölçütleri

[Haftalık iş akışı](../../.github/workflows/yayin-olcutleri.yml) onaylı yayın hattının dağıtım kayıtlarını okur ve
[DORA'nın yazılım teslim ölçütlerinden](https://dora.dev/guides/dora-metrics/) dördünü hesaplar. Sonuç tek bir
issue'da durur ("Yayın ölçütleri"). Her pazartesi aynı issue'nun metni son sekiz tam haftayla yeniden yazılır, yeni
issue açılmaz. Issue kapatılmışsa yeniden açılır. Metin yalnız sayı, süre ve tarih taşır.

## Açma ve kapatma

| Koşu | Ne yazar |
|---|---|
| Zamanlanmış, `OLCUT_ACIK` depo değişkeni `true` değil (varsayılan) | Hiçbir şey, iş atlanır. |
| Zamanlanmış, `OLCUT_ACIK` = `true` | Koşu özeti ve issue. |
| Elle başlatılan | Yalnız koşu özeti. |

İşin kendi belirteci yeter: dağıtım kayıtlarının hepsi bu depodadır, ürün depolarından yalnız herkese açık PR'lar
okunur. Ek gizli değer yoktur.

## Hangi kayıt sayılır

Yalnız [toplu yayının](../README.md) açtığı kayıtlar okunur: ortam `production` ya da `production-keycloak`, görev
`deploy:toplu`, açan `skylab-release[bot]`. Sihirbazla yapılan yayınların böyle bir kaydı yoktur. Platform ayarları
(`production-config`) ürün yayını olmadığı için sayılmaz.

| Kayıttaki durumlar | Sayılışı |
|---|---|
| Ajan hiç durum yazmamış | Gölge deneme sayılır, hiçbir yerde görünmez. Canlı kipte hiç yanıt vermeyen ajanın kaydı da buraya düşer. |
| "terfi tamam" yok, kayıt kapanmış | Terfiden önce durdu. Dağıtım değildir, ayrı sütunda sayılır. Sihirbazla tamamlanmış olsa da böyledir. |
| "terfi tamam" yok, ajandan "elle kurtarıldı" dışında bir `success` | Kayıt tanınmadı, iş hatayla durur. |
| "terfi tamam" var, sonuç yok | Bekliyor. Hiçbir sayıya girmez, raporun altında yazar. |
| "terfi tamam", sonra ajandan `success` | Başarılı dağıtım. |
| "terfi tamam", sonra `failure`, açıklaması "geri alındı" ile başlar | Başarısız. Ajan önceki imaja döndü ve onu doğruladı, düzelme anı bu durumdur. |
| "terfi tamam", sonra "elle kurtarıldı" | Başarısız. Kurtarma sihirbazı bitirdi, düzelme anı bu durumdur. |
| "terfi tamam", sonra başka bir `failure` | Başarısız ve düzelmedi. Ürünün sonraki başarılı dağıtımı düzeltir. |

"terfi tamam" toplu yayının imajı terfi ettirip sunucudaki ajana bildirdiği andır. Ajan sunucuya ancak ondan sonra
yazar.

Kayıtlar bu sabit metinlerle tanınır. Durum metni değişirse `github.go` eskisini de tanımaya devam etmelidir, çünkü
son haftaların kayıtları eski metni taşır.

## Ölçütler

Bir dağıtım ve ona bağlı bütün sayılar, dağıtımın sonuçlandığı haftaya yazılır. Hafta pazartesi 00.00'da başlar
(İstanbul). Bitmemiş hafta "sürüyor" diye işaretlenir ve toplama girmez.

- **Dağıtım sıklığı:** o hafta "terfi tamam"dan sonra sonuçlanan dağıtımların sayısı. Başarısızlar ve geri almalar
  da dağıtımdır.
- **Değişiklik süresi:** her PR için ürünün `main` dalına birleştiği andan, onu taşıyan ilk başarılı dağıtımın sonucuna
  kadar geçen süre. Haftanın değeri PR'ların ortancasıdır. Tutmayan bir yayının PR'ları, onları gerçekten çalıştıran
  sonraki yayında ölçülür. Geri almanın değişiklik süresi yoktur.
- **Başarısız değişiklik oranı:** başarısız dağıtımlar / bütün dağıtımlar. Tablodaki başarısızlara ek olarak, onaylı
  bir geri alma çıktığında o an production'da duran yayın da başarısız sayılır ve kendi haftasının sayısı değişir.
- **Geri dönüş süresi:** başarısız dağıtımın "terfi tamam" anından düzelme anına kadar geçen süre, ortanca. Hâlâ
  düzelmeyen dağıtım süreye katılmaz, sayısı ayrıca yazılır.

Hesaplanacak kayıt yoksa "ölçüm yok" yazar. Hattın ilk dağıtımından önceki haftalar da böyledir. İlk dağıtımdan
sonraki boş bir haftanın sıfırı ise gerçek bir ölçümdür. İlk dağıtım yalnız okunan son 12 haftada aranır: hat o kadar
uzun durursa boş haftalar sıfır yerine "ölçüm yok" yazar.

## DORA'dan sapmalar

[DORA'nın tanımları](https://dora.dev/guides/dora-metrics/) (28.12.2026'da okundu) ile farklar:

1. DORA değişiklik süresini commit'ten başlatır, burada PR'ın birleşmesinden başlar. İnceleme süresi görünmez, sayı
   DORA'nınkinden küçük çıkar.
2. DORA başarısızlığı "hemen müdahale gerektiren dağıtım" diye tanımlar. Kayıtlar yalnız hattın gördüğü müdahaleyi
   bilir. Yeni bir sürümle ya da `duzeltme` seçeneğiyle giderilen, ama ajanın başarılı saydığı bir yayın başarısız
   görünmez. Bu seçenek kalıcı bir kayda yazılmıyor.
3. Bozulmanın başladığı an kayıtlarda yoktur. Geri dönüş süresi terfiden başladığı için bir üst sınırdır.
4. Tatbikat için yapılan onaylı geri alma gerçeğinden ayırt edilemez ve başarısızlık sayılır.
5. DORA production'a yapılan dağıtımları sayar. Burada terfi edilen yayın, ajan sunucuya hiç yazamadan durduysa da
   (süre doldu, dağıtım başlatılamadı) başarısız bir dağıtım sayılır. Production dalı ve imaj etiketi ilerlemiştir,
   müdahale gerekir.
6. DORA'nın beşinci ölçütü (plansız düzeltme dağıtımlarının oranı) hesaplanmaz. İkinci maddedeki kayıt eksik.

Ayrıca bilinmesi gerekenler:

- Yayın yarıda kalıp ajan kaydı kapattıktan sonra sihirbazla kurtarılırsa kurtarma GitHub'a yazılmaz. Dağıtım, ürünün
  sonraki başarılı yayınına kadar "düzelmedi" görünür.
- Ajan açıklamayı herkese açık metin kuralına uymadığı için gizlerse kendi geri dönüşü de "düzelmedi" görünür.
- Son 12 haftanın kayıtları okunur. Daha eski bir yayının geri alınması hiçbir haftaya yazılmaz.
- Bir kayıt anlaşılamazsa iş hatayla durur ve issue eski haliyle kalır.

## Yeni ürün

Kaydın kendisi ürün adını taşımaz, ürün yayın PR'ının bulunduğu depodan anlaşılır. Hatta giren her ürün `github.go`
içindeki `urunler` listesine eklenir. Eklenmezse o ürünün ilk yayınından sonra iş "yayın PR'ı bulunamadı" diye durur.
Bir kayıt tek ürün taşır, birden çok üründe de iş durur.

## Yerel deneme

Yalnız okur, sonucu ekrana yazar:

```bash
GH_TOKEN=$(gh auth token) go run ./toplu/cmd/yayin-olcutleri
```
