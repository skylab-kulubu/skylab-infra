# RabbitMQ tanımları

Bu dizin olay omurgasının istenen durumudur: hangi exchange, kuyruk, bağ ve policy'nin olacağı ve hangi servisin nereye
yazıp nereden okuyacağı. Hedeflenen akış OpenTofu ayarlarınınkiyle aynıdır: değişiklik PR ile gelir, ajan planı hesaplar,
onaydan sonra önce sandbox'a, sonra production'a uygular.

**Bugün hiçbir broker'a uygulanmıyor.** Tanımlar canlıdakiyle aynıdır ama canlıyı hâlâ sihirbaz değiştirir.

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
