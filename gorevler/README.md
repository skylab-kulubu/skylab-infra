# Tek seferlik görevler

Etkileşimsiz ve bir kez koşan işler: önbellek temizliği, bir sayıma bakma. Her görev bir dizindir ve main'e PR ile girer.
Koşması için ayrıca `production-config` onayı gerekir; yayın ajanı onu sunucuda onaylı commit'ten alıp koşar.

Bugün kapalı: hiçbir görev koşmaz.

## Koşturma

1. GitHub → Actions → **Tek seferlik görev** → Run workflow, görevi seç.
2. Onay ekranı görevin ne yaptığını, hangi sırları kullandığını ve koşacak dosyanın tamamını gösterir. Onay 12 saat geçerli.
3. Sonuç aynı commit'in `skylab-deployer-gorev` denetiminde görünür. Başarısızsa hata metni sunucudaki tam günlüktedir.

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
| `veritabani` | yalnız teşhiste: production veritabanının adı |
| `sirlar` | yalnız betikte: en çok 5 ad. Değer OpenBao'da `kv/ops` → `gorev/<sır adı>`, alan `value` |
| `sure_dk` | yalnız betikte: 1–30. Bu süre boyunca ürün yayınları bekler |
| `cikti` | görevin yazabileceği değerler. `sinif` yoksa en çok dokuz haneli bir sayı, varsa listedeki adlardan biri |

**Çıktı** GitHub'da herkese görünür. Her satır `<ad> <değer>` biçimindedir; tanımdaki her ad bir kez yazılmalıdır. Başka bir
şey yazılırsa görev düşer ve yazılan gösterilmez. Kişi, adres ya da sır yazmayın.

**`teshis`**: tek bir `SELECT`. İki sütun döndürür: ad ve değer. Salt okur koşar, 60 saniyede kesilir. Veri değiştirmez.

**`betik`**: `bash -euo pipefail` ile, yetkisiz bir kullanıcıyla, yalıtılmış koşar.

- Sırrı `$CREDENTIALS_DIRECTORY/<sır adı>` dosyasından okur. Bir komutun argümanı yapmayın (süreç listesinde görünür).
- İnternete çıkabilir. Sunucunun kendi servislerine, veritabanlarına ve Docker'a ulaşamaz; yalnız `/tmp`'ye yazabilir.
- Hata metnini stderr'e yazın; yalnız sunucuda kalır.

Bu türe girmeyenler: tarayıcıda giriş ya da parola isteyen işler, veritabanına yazan düzeltmeler (göçle yapılır), sunucuda
root isteyen işler.
