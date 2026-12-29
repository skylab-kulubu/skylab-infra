# Tek seferlik görevler

Etkileşimsiz ve bir kez koşan işler: önbellek temizliği, bir sayıma bakma. Her görev bir dizindir ve main'e PR ile girer.
Koşması için ayrıca `production-config` onayı gerekir; yayın ajanı onu sunucuda onaylı commit'ten alıp koşar.

Bugün kapalı: hiçbir görev koşmaz.

## Koşturma

1. GitHub → Actions → **Tek seferlik görev** → Run workflow, görevi seç.
2. Onay ekranı görevin ne yaptığını, hangi sırları kullandığını ve koşacak dosyanın tamamını gösterir. Onay 12 saat geçerli.
3. Sonuç aynı commit'in `skylab-deployer-gorev` denetiminde görünür. Teşhisin verdiği sayılar ve hata metinleri yalnız
   sunucudaki tam günlüktedir.

Yarıda kesilen betik kendiliğinden yeniden koşmaz. Bir kısmını yapmış olabilir; bakıp yeni bir koşu açın.

## Yeni görev

`gorevler/<ad>/` altında yalnız iki dosya olur (`<ad>`: küçük harf, rakam, tire; en çok 24 karakter):

| Dosya | |
|---|---|
| `gorev.json` | tanım |
| `sorgu.sql` ya da `betik.sh` | koşacak dosya |

Adını `.github/workflows/gorev.yml`'deki seçeneklere de ekleyin; ikisi tutmazsa `Go` denetimi düşer.

`gorev.json`:

| Alan | |
|---|---|
| `surum` | 1 |
| `aciklama` | Onaylayanın okuyacağı bir iki cümle: ne yapar, geri alınabilir mi |
| `kip` | `teshis` ya da `betik` |
| `veritabani` | yalnız teşhiste: yayın hattındaki bir ürünün veritabanı |
| `sirlar` | yalnız betikte: en çok 5 ad. Değer OpenBao'da `kv/ops` → `gorev/<sır adı>`, alan `value` |
| `sure_dk` | yalnız betikte: 1–30. Bu süre boyunca ürün yayınları bekler |
| `cikti` | görevin yazabileceği değerler. `sinif` yoksa en çok dokuz haneli bir sayı, varsa listedeki adlardan biri |

**Çıktı** GitHub'da herkese görünür (teşhisin sayıları dışında). Her satır `<ad> <değer>` biçimindedir; tanımdaki her ad bir kez yazılmalıdır. Başka bir
şey yazılırsa görev düşer ve yazılan gösterilmez. Kişi, adres ya da sır yazmayın.

**`teshis`**: tek bir `SELECT`. İki sütun döndürür: ad ve değer. Salt okur koşar, 60 saniyede kesilir. Veri değiştirmez.

- Yalnız ürünün `public` şemasını okuyabilen `skylab_teshis` rolüyle koşar. Rol o veritabanında kurulu değilse görev düşer
  ([`teshis-rolu.sql`](../agent/veritabani/teshis-rolu.sql)). Sonradan eklenen tablo için dosya yeniden koşulur.
- Sistem tablolarından yalnız `pg_class`, `pg_namespace`, `pg_index`, `pg_stat_user_tables`, `pg_stat_user_indexes`
  kullanılır. İzinli işlevler `agent/gorev/sorgu.go`'da yazılıdır.
- Çift tırnaklı ad, `$$` ya da `E''` ile dize, ters bölü, noktalı virgül, `/* */` açıklaması ve `AS x(a, b)` biçimi kabul
  edilmez. Açıklamayı `--` ile yazın.
- GitHub'da görünmesini istediğiniz sonucu sınıfa çevirin: `CASE WHEN count(*) = 0 THEN 'temiz' ELSE 'bozuk' END`.

**`betik`**: `bash -euo pipefail` ile, yetkisiz bir kullanıcıyla, yalıtılmış koşar.

- Sırrı `$CREDENTIALS_DIRECTORY/<sır adı>` dosyasından okur. Bir komutun argümanı yapmayın (süreç listesinde görünür).
- İnternete çıkabilir. Sunucunun kendi servislerine, veritabanlarına ve Docker'a ulaşamaz; yalnız `/tmp`'ye yazabilir.
- Hata metnini stderr'e yazın; yalnız sunucuda kalır.

Bu türe girmeyenler: tarayıcıda giriş ya da parola isteyen işler, veritabanına yazan düzeltmeler (göçle yapılır), sunucuda
root isteyen işler.
