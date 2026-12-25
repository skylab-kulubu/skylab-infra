# Panel modülleri

Yönetim paneli bazı ürünlerin ekranlarını çalışma anında modül olarak yükler. Modülün dosyaları panelin kendi adresinde, değişmeyen bir yolda durur: `/_mf/<modül>/<sürüm>/`. Hangi sürümün yükleneceğini modül kaydı söyler; panel kaydı core'dan okur.

Bugün yalnız sandbox ve SkyNotify'ın modülü (`notify`) tanımlıdır.

| Dosya | İçerik |
| --- | --- |
| `sandbox/surumler.json` | Barındırılan sürümler, yeniden eskiye: imajın özeti ve giriş dosyasının SHA-384 özeti |
| `sandbox/modules.sandbox.json` | Kayıt: modül başına yüklenen tek sürüm. core'un okuduğu dosya budur |
| `sandbox/compose.yml` | Bu ikisinden üretilir: servisler, kenar kuralları, kaydı sunucuya yazan iş. Elle düzenlenmez |
| `modules.schema.json` | Kaydın şeması; araç desenleri buradan okur |

## Sürüm başına bir imaj

Her imaj yalnız kendi sürümünün dosyalarını taşır. Kayıttaki sürüm ve ondan önce kayıtta olan sürüm yan yana iki servis olarak durur; kenar kuralı istenen sürümün yolunu o sürümün servisine yollar.

Önceki sürümü yeni imajın içine kopyalamak da olurdu. Seçilmedi: önceki sürüm her ortamda ve geri almadan sonra başkadır, imaj ona göre yeniden derlenirdi ve yayımlanmış imajın kaynak kanıtı artık bütün dosyalarını anlatmazdı. Bu yolla geri alma hiçbir şey derlemez ve indirmez.

## Kenar kuralları

| Yol | Öncelik | Yanıt |
| --- | --- | --- |
| `/_mf/<modül>/<sürüm>/…` | 1100 | O sürümün imajı: dosyalar 200 ve bir yıl `immutable`, olmayan dosya 404 `no-cache` |
| `/_mf/` altında kalan her yol | 1000 | 404 `no-store`; barındırılmayan sürüm panele düşmez |
| Panelin geri kalanı | Dokploy'un verdiği (düşük) | Panel |

Kurallar servislerin etiketlerindedir. Servis kalkınca kural da kalkar; Traefik'in dosya ayarına dokunulmaz, orada boş bir bölüm kalamaz. Yalnız Traefik 3.6.7 ve 3.8.2'nin ikisinin de bildiği seçenekler kullanılır; CI ikisiyle de dener.

## Terfi, geri alma, kapatma

[**Panel modül kaydı**](../.github/workflows/panel-modul-kayit.yml) iş akışı elle başlatılır, değişikliği bir dala iter ve PR bağlantısını iş özetine yazar. PR'ı bir kişi açar ve birleştirir.

1. `terfi` ve SkyNotify'ın Release etiketi. İş akışı o Release'in modül derlemesini bulur, imajın kaynak kanıtını doğrular, sürümü ve özetleri imajdan alır. Özet elle yazılmaz. Release'ten önce denemek için etiketin yerine `main`'deki commit'in tam SHA'sı verilir.
2. PR birleşince Dokploy'da sandbox'ın `panel-modul` Compose'u dağıtılır. Önce sürümler ayağa kalkar, sonra kayıt yazılır. core dosyayı birkaç saniye içinde yeniden okur.

- `geri`: kayıt önceki sürüme döner; o sürüm zaten ayakta. Önceki sürüm, terfi anında kayıtta olan sürümdür. İlk terfiden (ya da `kapat`tan sonraki terfiden) sonra önceki sürüm yoktur, `geri` hatayla durur.
- `kapat`: modül kayıttan çıkar, panel onu yüklemez.

Terfinin etkili olması için o modülün core kataloğunda da (`config/shell-apps.json`) `module` satırı olmalı ve o core yayında olmalı. Yoksa core kaydı günlüğe bir uyarı yazarak atar, panelde hiçbir şey değişmez. Günlük denetim core'un `main`'indeki kataloğa bakar ve bu durumda kırmızı olur; `main`'deki core'un sandbox'a dağıtılmış olduğuna ayrıca bakılır.

Panel bugün sandbox'ta içerik güvenliği politikasını (CSP) yalnız raporluyor, uygulamıyor. Modülün sandbox'ta çalışması, politikanın uygulandığı bir panelde de çalışacağını göstermez.

`surumler.json`'daki her imajın kaynak kanıtını ve satırının imajla aynı olduğunu PR denetler; elle yazılmış bir özet geçmez.

## Kayıt sunucuda

Dağıtım kaydı `/etc/skylab/modules/sandbox/modules.json` dosyasına yazar. core'a dosya değil **dizin** bağlanır: dosya her seferinde yenisiyle değiştirilir, tek dosya bağlansaydı core eskisini okumaya devam ederdi. Dizin `0755`, dosya `0644` ve root'undur; core uid 10001 ile okur, yazamaz.

## Elle değişiklik

Sunucudaki kayıt `/_mf/modules.json` olarak da görünür. Günlük denetim (`ci/panel-modul-denetimi.sh`) onu ve sunulan dosyaları depodakiyle karşılaştırır; fark varsa iş kırmızı olur. Yeniden dağıtmak kaydı depodakine döndürür.

## Sandbox'ta ilk kurulum

1. Dokploy'da sandbox projesinde `panel-modul` adıyla bir Compose oluştur. Kaynak: Git, `https://github.com/skylab-kulubu/skylab-infra.git`, dal `main`, dosya `./panelmodul/sandbox/compose.yml`. Otomatik dağıtım kapalı. Alan adı ekleme. Dağıt.
2. `ci/panel-modul-denetimi.sh sandbox` temiz olmalı.
3. Sandbox core'una bind ekle: `/etc/skylab/modules/sandbox` → `/etc/skylab/modules`. Ortama `MODULES_FILE=/etc/skylab/modules/modules.json` ekle, dağıt. Dizin 1. adımda oluşur; önce o koşmalı.
4. Depo değişkeni `PANEL_MODUL_SANDBOX` değerini `true` yap; günlük denetim başlar.
5. core kataloğundaki modül satırı sandbox'ta yayında olunca ilk `terfi`. Kayıt o zamana kadar boştur, panelde hiçbir şey değişmez.
