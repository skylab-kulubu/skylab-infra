# OpenTofu ile platform ayarları

Bu dizin platformun Dokploy (ve ileride Cloudflare) ayarlarının istenen durumudur. Hedeflenen akış: bir değişiklik PR
ile gelir, main'e birleşince sunucudaki yayın ajanı planı (ne değişecek) hesaplar; onaylayıcı GitHub'da
`production-config` onayını verince ajan planı yeniden hesaplar ve onaylananla değerleri dahil aynıysa uygular.
Uygulamadan sonra plan boş olmalı. Akış: `.github/workflows/ayar-uygula.yml`; ajan tarafı: `agent/motor/tofu`.
Ajan bugün gölge kipte: planı sunucuda hesaplar ve günlüğe yazar, uygulamaz; uygulama canlı kiple açılır.

Bugün `tofu/dokploy` tek bir kaynak taşır: sandbox'taki `skymail-frontend`. Yalnız içe aktarılır, henüz hiçbir ortamda
uygulanmadı. Yazma uçları kapalıdır: ajan, içe aktarmadan başka bir şey içeren planı uygulamaz ve vekili Dokploy'a yazma
isteği geçirmez. Topluluk sağlayıcısının 0.8.0 sürümü var olan uygulamaları sıfır farkla içe aktaramadığı için kulübün
çatalı kullanılır.

**Ajanın yeni sürümü çıkarken ya da ajan bir yayını yürütürken `tofu/**` değişikliği birleştirilmez.** Birleştirme hemen
bir plan kaydı açar; kayıt, o an kurulu olan ajanın gömülü kurallarıyla okunur ve süren işin arasına girer. Önce ajan
sürümü sunucuya kurulur ve süren yayın biter, sonra ayar PR'ı birleşir.

## Kök modüller

Her kök modül ayrı bir state ve ayrı bir şifreleme anahtarı demektir. Kökler, sağlayıcılar (sürüm ve dosya özetiyle) ve
anahtar adları ajanın kodunda sabittir (`agent/motor/tofu/sabitler`); bu dizine yeni bir kök klasörü eklemek tek başına
bir şey açmaz, CI reddeder.

| Kök | Sağlayıcı | State |
|---|---|---|
| `tofu/dokploy` | `skylab-kulubu/dokploy` 0.8.1-skylab.2 (topluluk sağlayıcısının çatalı, [skylab dalı](https://github.com/skylab-kulubu/terraform-provider-dokploy/tree/skylab)) | sunucuda, şifreli |

Paylaşılan modüller yalnız `tofu/moduller/<ad>` altında olur ve yerel yoldan çağrılır.

## State ve şifreleme

- State sunucuda, ajanın durum dizininde (yalnız root ve OpenTofu'nun yalıtımlı kullanıcısı okur). Her başarılı
  uygulamadan sonra şifreli kopyası gece yedeğinin nesne deposuna ayrı bir önek altında konur; kopya kova kilidi
  süresince silinemez. State değişmese de haftada bir yeni kopya konur.
- State ve plan dosyası OpenTofu'nun istemci tarafı şifrelemesiyle yazılır (AES-GCM). Ana anahtar OpenBao transit
  motorunda durur ve dışarı çıkmaz; her yazımda yeni bir veri anahtarı üretilir. Her kökün kendi anahtarı vardır.
- Şifreleme ayarını ajan verir. Kökteki `encryption` bloğu yalnız "zorunlu" der: ayar gelmezse OpenTofu state ve planı
  şifresiz yazmayı reddeder.

## Kurallar (CI ve sunucu aynı denetimi koşar)

`agent/motor/tofu/denetim` hem PR'da hem sunucuda, ajan bir commit'i OpenTofu'ya vermeden önce koşar:

- Yalnız `.tf`, `.md` ve `.terraform.lock.hcl` dosyaları. `.tofu`, `.tf.json`, override dosyaları, `.tfvars`, state,
  sembolik bağlantı ve OpenTofu'nun yok saydığı adlar (`.` ile başlayan, `~` ile biten, `#…#`) yok; aynı değişken iki
  kez bildirilemez.
- `backend "local" {}` boş (yolu ajan verir); `encryption` yalnız `state { enforced = true }` ve
  `plan { enforced = true }`; `cloud` ve başka backend yok.
- Sağlayıcılar yalnız izinli listeden, tam sürümle (`= x.y.z`); kilit dosyası sabit özetlerle aynı.
- Sağlayıcı ayarında yalnız ajanın tanıdığı öznitelikler olur ve her biri tam olarak ajanın verdiği değişkendir
  (`host = var.dokploy_adresi`; ifade, işlev ya da sabit değer yok). Bu değişkenler `sensitive = true` ve
  `ephemeral = true`: plan ve state dosyasına girmez.
- Kaynak ve veri kaynağı türleri kök başına ajanın listesinden; Dokploy kökünde bugün yalnız
  `dokploy_application` izinli.
- Veritabanı kaynakları (Postgres, Redis, MySQL, MariaDB, Mongo) ile proje ve kuruluş (`dokploy_project`,
  `dokploy_organization`; silinince içindeki veritabanları da gider) `lifecycle { prevent_destroy = true }` taşır: silip
  yeniden kurmayı içeren bir plan verisini de götürürdü. Kaynağın bloğu bütünüyle silinirse bu koruma da gider; bu
  yüzden ajan, bu türlerden birini silen (ya da silip yeniden kuran) her planı ayrıca reddeder; hangi kaynak olduğu
  sunucu günlüğündedir. Böyle bir silme ajanla yapılmaz; kaynak yalnız yönetimden çıkarılacaksa `removed` bloğu
  `lifecycle { destroy = false }` ile yazılır.
- `dokploy_compose` ve `dokploy_mount` bu korumanın dışındadır: compose'un kendi birimleri ve bağlanan dosyanın içeriği
  silinmeyle gidebilir. Planda bunlardan birinin silinmesi görünüyorsa önce veri taşıyıp taşımadığına bakılır.
- Docker uygulamasında (`dokploy_application`) `docker_image` her zaman yazılır ve
  `lifecycle { ignore_changes = [docker_image] }` konur: imajı yayın değiştirir. `docker_image` yazılmazsa `tofu apply`
  boş imaj gönderir; `ignore_changes` olmazsa plan yayının koyduğu imajı geri alır. `source_type` yazılmamışsa uygulama
  Docker sayılır.
- Yasak: provisioner ve connection, `external`, `http`, `local`, `null` gibi sağlayıcılar, `terraform_remote_state`,
  `templatefile`, `templatestring`, `fileset` ve `pathexpand`, sağlayıcı tanımlı işlevler; dosya okuyan işlevlerde mutlak
  yol, `..` ve değişkenli yol;
  uzak modül kaynağı.
- Public depoya yazılmayan değerler (köken adresi, IP aralığı, kişi e-postası gibi) `sensitive` değişkendir; değeri
  sunucudaki yerel değişken dosyasında durur (`/etc/skylab-infra/yerel.tfvars`). Dokploy kimlikleri de böyledir: `import`
  bloğunun `id` alanı ile Dokploy kaynaklarının ve modül çağrılarının `…_id`, `…_ids` alanları düz yazılamaz, `var.<ad>`
  olur; belgede ve yorumda da kimlik bulunmaz. OAuth istemcisinin herkese açık adı (`client_id = "forms"`) düz yazılabilir:
  Dokploy kaynağı ve modül çağrısı dışında, yalnız küçük harfli sözcüklerden oluşuyorsa. Dosyada değeri olmayan
  değişken varken plan düşer.

## Yerelde denetim

```bash
go run ./agent/cmd/tofu-arac denetle .
ci/tofu.sh denetim   # Linux'ta: OpenTofu'yu sabit sürümle kurar; fmt, init (yalnız yerel aynadan), validate, tflint
```

Sağlayıcı sürümü değişince kilit dosyası `go run ./agent/cmd/tofu-arac kilit skylab-kulubu/dokploy` ile üretilir; özetler
ajanın kodunda değişir ve CI yayımcının imzalı özet listesiyle karşılaştırır.
