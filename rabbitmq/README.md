# RabbitMQ tanımları

Bu dizin olay omurgasının istenen durumudur: hangi exchange, kuyruk, bağ ve policy'nin olacağı ve hangi servisin nereye
yazıp nereden okuyacağı. Hedeflenen akış OpenTofu ayarlarınınkiyle aynıdır: değişiklik PR ile gelir, ajan planı hesaplar,
onaydan sonra önce sandbox'a, sonra production'a uygular.

**Bugün hiçbir broker'a uygulanmıyor.** Tanımlar canlıdakiyle aynıdır ama canlıyı hâlâ sihirbaz değiştirir. Motor
(`agent/motor/rabbitmq`) yazılı ve kapalıdır: ajan onu yalnız `-rabbitmq` seçeneğiyle kullanır.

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
  izin ya da operator policy varsa, var olan bir nesnede geçerli policy değişecekse. Nedeni plana yazılır, fark elle
  düzeltilir; aynı commit'in öteki ayar motorları (OpenTofu) etkilenmez.
- **Bir nesneyi dosyadan çıkarmak onu silmez,** motoru durdurur. Silmek için kuyruk ve bütün bağları ayrıca `silinecek`
  listesine yazılır (bağ, `bindings` bölümündeki biçimiyle). Önce bağlar silinir. Broker'ın sayımı tazelendikten
  sonra listedeki bütün kuyruklar birlikte sayılır; biri bile boş değilse, tüketicisi varsa ya da ölçülemiyorsa hiçbiri
  silinmez. Silmeler planın en başında, hiç kesilmeden yazar. Exchange ve policy silmek elle yapılır.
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
- **Kuyruğun özelliği yerinde değişmez** (RabbitMQ izin vermez). Yeni özellikle yeni adlı bir kuyruk açılır, servis ona
  geçer, eskisi boşalınca `silinecek` listesine yazılır.
- Desenlerde `{` ve `(?` kullanılmaz: broker ile bu denetim onları farklı anlayabilir.
- Yeni bir servis: exchange, kuyruk ve bağları `topology.json`'a, desenlere servisin adı, izinleri `users.json`'a. Hepsi tek
  PR'da olabilir.

## Uygulama yarıda kesilirse

Yeni plan kalanı tamamlar. Bir durum dışında: yeni kuyruk ya da exchange açılmış ama policy'si yazılmamışsa, sonraki plan
"var olan … üzerinde geçerli policy değişir" diyerek durur; motor var olan bir nesnenin davranışını değiştirmez. Düzeltmek
için eksik policy, `topology.json`'daki deseni, önceliği ve tanımıyla broker'a elle yazılır (`rabbitmqctl set_policy`).
Sonraki plan yine kalanı tamamlar.

## Canlıyla karşılaştırma (salt okur)

Sunucuda, deponun bir kopyasıyla:

    sudo skylab-deployer rabbitmq-plan -ortam sandbox -dizin <depo>

Hiçbir şey yazmaz. Çıkış kodu 0: fark yok. 3: eklenecek ya da silinecek nesne var, satırlarda yazar. 1: motorun durduğu bir
fark var ya da broker okunamadı.

Broker'ın yönetim kullanıcıları (servis olmayan girişler) depoya yazılmaz. Adları yalnız root'un yazabildiği
`/etc/skylab-infra/rabbitmq-yerel.json` dosyasındadır; dosya yoksa bu kullanıcılar tanınmaz ve motor durur:

    {"yonetim_kullanicilari": ["<ad>"]}

## Açmak için

Sırayla:

1. İki ortamda da `rabbitmq-plan` farksız bitmeli.
2. Ajan `-rabbitmq sandbox,production` ile başlatılır; ayar planı RabbitMQ'yu da kapsar. Uygulama ajanın ayar anahtarını bekler
   ([agent/README.md](../agent/README.md), "Ayar değişikliği").
3. Sandbox'ta bir deneme kuyruğu eklenip silinerek bütün akış bir kez denenir.

Broker okunamazsa plan bir bütün olarak çıkmaz; OpenTofu'nunki de beklemiş olur. Beklemeyecek bir ayar değişikliği varsa ajan
`-rabbitmq` olmadan yeniden başlatılır ve iş akışı yeniden koşturulur; broker düzelince seçenek geri konur. Verilmeyen ortam
planda ve sonuçta "kapalı" görünür; commit bu dizindeki tanımları da değiştiriyorsa iş KALDI ile biter.
