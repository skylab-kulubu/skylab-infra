# Toplu yayın · gölge doğrulama

[Toplu yayın iş akışı](../.github/workflows/toplu-yayin.yml) yalnız
`skymail-frontend` için bir plan hazırlar. İnsan onayından sonra aynı kaynağı
yeniden denetler ve dağıtım kaydının taslağını bellekte oluşturur.
**Taslak GitHub'a yazılmaz ve ajana teslim edilmez.**
Birleştirme, imaj terfisi, dağıtım, geri alma veya sürüm etiketi işlemi yoktur.

## Başlatma ve onay

Depo değişkeni `CD_ACIK` eksik veya kapalıysa plan hazırlanmaz ve onay istenmez.
Değerin tam olarak `true` olması gerekir. İş akışı bu değişkeni veya ortam
kurallarını değiştirmez.

Bu denemeyi GitHub web arayüzünden başlatın. Actions bölümünde **Toplu yayın
· gölge doğrulama** için **Run workflow** seçilir. Dal `main` olmalıdır. Aynı
ortamın koşuları sırayla çalışır. İş akışının denetlediği `workflow_dispatch`
olayı tek başına başlatma yöntemini kanıtlamaz. Ortam onayını yalnız yetkili
kişi GitHub arayüzünden verir.

| Girdi | Anlamı |
|---|---|
| `urunler` | Yalnız `skymail-frontend` kabul edilir. |
| `kaynak_sha` | İsteğe bağlı, 40 küçük onaltılık karakter. Boşsa main'in ilk ebeveyn zincirindeki uygun son kaynak aranır. Açık hedef verilmişse başka bir commit seçilmez. |
| `yasak_goc` | Boş bırakılır. Göçsüz üründe bir göç ya da dolu bir yasak listesi denemeyi durdurur. |
| `geri_al` | Varsayılan kapalıdır. Açıkken daha eski bir kaynak için tam SHA zorunludur. Yalnız geri alma planı doğrulanır. |
| `duzeltme` | Varsayılan kapalıdır. Site şu an sağlıksızsa ve yayın onu düzeltiyorsa açılır. Plana ve onay metnine yazılır. Ajan yayından önceki sağlığı yalnız bilgi olarak yazar ve yayın tutmazsa önceki imaja kendiliğinden dönmez. |

Main ile production dallarının uçları aynı ağacı taşıyorsa ve seçilen kaynak
da bu ağaçtaysa `plan` işi "Ana dal ile canlı aynı, yayınlanacak değişiklik
yok." yazıp başarıyla biter. Plan yüklenmez ve onay istenmez. Burada iki dalın
Git ağaçları karşılaştırılır, sunucuda çalışan imaja bakılmaz.
Geri almada ağacı farklı, daha eski bir kaynak için plan yine hazırlanır.
Seçilen kaynak production ile aynı ağacı taşıyorsa geri alma hatayla durur.

İlk yayın ve production ile aynı ağacı hedefleyen plan desteklenmez. Kaynak
commit'i ile production ağacı, main dalının son 600 ilk ebeveyn kaydında
bulunmalıdır. Bağımlı olunan PR aynı kapsamda daha önce yer almalıdır.
Dış bağımlılık, ayar gereksinimi veya zorunlu Keycloak rolü varsa iş durur.
İsteğe bağlı rol denetlenemediği için yalnız uyarı sayısına yansır.

1. `plan` işi kapsamı, etiketleri, göç ve bağımlılık denetimlerini, testleri,
   imaj kanıtını ve sandbox sağlığını değerlendirir. Koşunun özetinde kaynak,
   kapsam dışında kalan PR'lar, geçerlilik süresi ve iki SHA-256 değeri görünür.
2. Özet ve yapıt incelendikten sonra `production` ortamının onayı GitHub'da
   verilir veya reddedilir. Onay yalnız yeniden okumaya izin verir.
   [Ortamın zorunlu onayı korunur ve dağıtım kaydı açılmaz](https://docs.github.com/en/actions/how-tos/deploy/configure-and-manage-deployments/control-deployments#using-environments-without-deployments).
   Dağıtım kaydı isteyen özel bir koruma kuralı varsa iş durur.
3. `yayin` işi, izinli onaylayıcının GitHub kullanıcı adını ve değişmez kimlik
   numarasını denetler. Yapıtı indirir ve sabit kaynaktan yeniden kanıt toplar.
   Production başı, imaj özetleri veya onaylanan kapsam değişmişse durur.
   Kaynak sınırından sonra birleşen PR'lar ikinci özette de kapsam dışında kalır.
   Plan hâlâ geçerliyse komut, kayıt taslağına koşu ve deneme numaralarını
   ve doğrulanan `plan.json` dosyasının SHA-256 değerini koyar.
   Taslağın gövdesi iş çıktısına, özete veya yapıta eklenmez.

Bir denetim geçmezse günlükteki iletinin sonunda duran kapının adı yazar:
`kaynak`, `kapsam`, `etiket`, `test`, `imaj`, `imza`, `sandbox` veya `göç`.
Onaydan sonraki yeniden okuma da aynı adları kullanır. Ham hata metni
yanıt veya adres içerebileceği için günlüğe yazılmaz.

Eksik veri veya erişim hatası başarı sayılmaz. Plan en çok 24 saat geçerlidir.
Yeniden denemek için bütün işleri yeniden çalıştırmak gerekir. Tek başına
`yayin` işi eski bir denemenin planıyla ilerleyemez.

## Planın bütünlüğü

`plan-<deneme>` yapıtı yalnız [ajanın okuyabildiği](../agent/README.md)
sürüm 1 `plan.json` dosyasını içeren bir ZIP arşividir. Arşiv ve dosya ayrı
ayrı en çok 1 MiB olabilir. Birinci SHA-256 değeri dosyanın ham baytlarına
aittir. İkinci değer aynı plana, geri alma seçimine, ekip listesine ve
kapsam kanıtlarına bağlıdır. Bu ayrıntılar ajanın dosyasına eklenmez.

İşler arasında yapıt kimliği ve özetler doğrudan plan işinin çıktılarıyla
aktarılır. Yapıtın bu koşuya, bu denemeye ve iş akışının çalıştığı commit'e
ait olması gerekir. Onay bekleyişi başladıktan sonra üretilen yapıt reddedilir.
İşler salt okuma izinli koşu belirtecini kullanır. Ürün deposunun gerekli
verileri bu belirteçle okunamıyorsa işlem durur. İmaj kanıtını doğrulayan
[GitHub CLI 2.100.0](https://github.com/cli/cli/releases/tag/v2.100.0)
Linux amd64 paketinin [SHA-256 değeri](https://github.com/cli/cli/releases/download/v2.100.0/gh_2.100.0_checksums.txt)
iş akışında sabittir.

## Yerel denetim

Depo kökünde aşağıdaki test sahte GitHub yanıtları ve geçici dosyalar kullanır.
Bir iş akışı başlatmaz.

```bash
go test -mod=readonly -p 1 ./toplu/cmd/toplu-yayin
```
