# RabbitMQ tanımları

Bu dizin olay omurgasının istenen durumudur: hangi exchange, kuyruk, bağ ve policy'nin olacağı ve hangi servisin nereye
yazıp nereden okuyacağı. Hedeflenen akış OpenTofu ayarlarınınkiyle aynıdır: değişiklik PR ile gelir, ajan planı hesaplar,
onaydan sonra önce sandbox'a, sonra production'a uygular.

**Bugün hiçbir broker'a uygulanmıyor.** Tanımlar canlıdakiyle aynıdır ama canlıyı hâlâ sihirbaz değiştirir. Motor
(`agent/motor/rabbitmq`) yazılı ve kapalıdır: ajan onu yalnız `-rabbitmq` seçeneğiyle ve yalnız plan için kullanır.

| Dosya | İçeriği |
|---|---|
| `topology.json` | exchange, kuyruk, bağ ve policy'ler (RabbitMQ'nun kendi tanım biçimi), bir de `silinecek` listesi |
| `users.json` | servislerin yazma, okuma ve konu izinleri |

- Bağ anahtarındaki `{keycloak_realm}` ortama göre `ortam_degiskenleri`'nden doldurulur. Başka yer tutucu yoktur.
- `users.json`'daki her ad broker'da iki giriştir (`<ad>_a`, `<ad>_b`); parola gece dönerken biri hep çalışır. İkisi de aynı
  izni alır. Hiçbir servis broker'da nesne açamaz, silemez; dosyada bunun alanı yoktur.
- Parola, bağlantı adresi, sunucu uygulamalarının adı ve yönetim kullanıcıları bu dizine girmez. Bilinmeyen alan reddedilir.

## Kuyruk düzeni

Tüketicisi olan her `<servis>.<kaynak>` kuyruğu için:

- `x-delivery-limit: 5`; bu sınır aşılınca mesaj `dlx` üzerinden `<kuyruk>.dlq`'ya gider.
- Bekleterek yeniden deneyen servisin `<kuyruk>.retry.<süre>` kuyrukları vardır (`10s`, `1m`, `10m`, `1h`). Süre dolunca
  mesaj `<servis>.retry` exchange'i üzerinden ana kuyruğa döner.
- Hiçbir kuyruğa uymayan olay `unrouted` kuyruğuna düşer.

`go test ./agent/motor/rabbitmq/` bu düzeni denetler: eksik bir bağ mesajı hata vermeden kaybettirir, broker bunu söylemez.

## Motorun kuralları

- **Yalnız ekler ve genişletir.** Eksik nesneyi ve izni ekler. Policy ve izin deseninin yenisi, eskisinin eşlediği her adı
  eşlemelidir.
- **Başka her farkta durur,** hiçbir şey yazmaz: var olan nesnenin özelliği farklıysa, tanımda olmayan bir nesne, kullanıcı,
  izin ya da operator policy varsa, var olan bir nesnede geçerli policy değişecekse. Fark elle düzeltilir.
- **Bir nesneyi dosyadan çıkarmak onu silmez,** motoru durdurur. Silmek için kuyruk ve bütün bağları ayrıca `silinecek`
  listesine yazılır (bağ, `bindings` bölümündeki biçimiyle). Önce bağlar silinir; kuyruk, broker'ın sayımı
  tazelendikten sonra hâlâ boşsa ve tüketicisi yoksa silinir. Exchange ve policy silmek elle yapılır.
- **Önce sandbox.** Production'a yazmak için aynı commit'in sandbox'a başarıyla uygulanmış olması gerekir.
- **Broker yeniden başlamaz.** Motor çalışan kabın içinde `rabbitmqctl` koşar; sonunda kabın ve başlangıç zamanının aynı
  olduğuna bakar.
- **Kullanıcı açmaz, parola bilmez.** Yeni servisin girişlerini kurulum sihirbazı açar. Girişler açılana kadar izinleri
  planda "bekliyor" görünür; açıldıktan sonraki planda eklenir.

Planın herkese açık satırları yalnız depodaki adları ve sayıları taşır. 24 karakterden uzun adlar boşlukla bölünür, `*`
yerine `[her]` yazar. Broker'da bulunan yabancı bir adın kendisi yalnız sunucu günlüğündedir.

## Değişiklik yaparken

- Yeni bir bağdan önce onu okuyacak servisin yeni sürümü yayında olmalı: eski sürüm tanımadığı olayı onaylayıp geçer ve
  olay kaybolur. Motor bunu bilmez.
- Yeni bir servis: exchange, kuyruk ve bağları `topology.json`'a, desenlere servisin adı, izinleri `users.json`'a. Hepsi tek
  PR'da olabilir.

## Canlıyla karşılaştırma (salt okur)

Sunucuda, deponun bir kopyasıyla:

    sudo skylab-deployer rabbitmq-plan -ortam sandbox -dizin <depo>

Hiçbir şey yazmaz. Çıkış kodu 0: fark yok. 3: eklenecek nesne var, satırlarda yazar. 1: motorun durduğu bir fark var ya da
broker okunamadı.

Broker'ın yönetim kullanıcıları (servis olmayan girişler) depoya yazılmaz. Adları yalnız root'un yazabildiği
`/etc/skylab-infra/rabbitmq-yerel.json` dosyasındadır; dosya yoksa bu kullanıcılar tanınmaz ve motor durur:

    {"yonetim_kullanicilari": ["<ad>"]}

## Açmak için

Sırayla:

1. İki ortamda da `rabbitmq-plan` farksız bitmeli.
2. Ajan `-rabbitmq sandbox,production` ile başlatılır; ayar planı RabbitMQ'yu da kapsar. Bundan sonra RabbitMQ motoru
   durursa aynı commit'in OpenTofu planı da çıkmaz (plan bir bütündür).
3. `ayar-uygula.yml` `rabbitmq/**` değişikliğinde de koşar.
4. Ajan onaydan sonra motorların `Uygula`'sını çağırır (bugün ayar uygulaması yok): sırayla, önce sandbox; planı boş olan
   motorda da, çünkü production sandbox'ın kaydını arar; biri düşerse sonrakine geçmeden. Motorun `Yaz` ve `Kapi` alanları
   o zaman verilir.
5. Sandbox'ta bir deneme kuyruğu eklenip silinerek bütün akış bir kez denenir.
