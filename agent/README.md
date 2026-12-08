# Yayın ajanı (`skylab-deployer`)

Production sunucusunda çalışacak küçük bir servis. Yusuf GitHub'da bir yayını onaylayınca bu onaylı işi GitHub'dan
kendisi çeker ve sunucuda uygular; sunucuya dışarıdan gelen bir bağlantı açılmaz, kimse SSH ile komut koşmaz. Kararın
gerekçesi ve sektörle karşılaştırması: [ADR 0105](https://github.com/skylab-kulubu/e-skylab/blob/main/docs/adr/0105-production-changes-go-through-an-approved-github-pipeline-and-a-pull-agent-applies-them-on-the-server.md).

Bugün **gölge kip**: ajan doğrular, hesaplar ve raporlar, hiçbir şeye yazmaz. Yayınları hâlâ sihirbazlar yapar; ajanın
sonucu onlarınkiyle karşılaştırılır (bilet 06, 12).

## Paketler

| Paket | Ne yapar |
|---|---|
| `politika` | Ajanın koduna gömülü kurallar: kim onaylayabilir, hangi GitHub kayıtları ajanın işidir, hangi ürünler otomatik hatta |
| `github` | GitHub App kimliğiyle bir saatlik token alır (yalnız bellekte) ve platform deposunu okur |
| `plan` | Onaylanan plan dosyası (`plan.json`): katı okuma ve özet |
| `kayit` | Bir dağıtım kaydının ajanın işi ve onaylı olduğunu doğrulama |
| `internal/sahtegithub` | Testlerdeki sahte GitHub (yazım çağrılarını sayar) |

Kurallar depodaki bir dosyadan okunmaz. Depoda bir dosyayı değiştiren biri onaylayıcıyı, iş akışını ya da ürün
listesini değiştiremez; değişiklik incelenmiş yeni bir ajan sürümüyle gelir.

## İş akışlarının uyması gereken sözleşme

Toplu yayın ve ayar iş akışları ajana işi bir GitHub dağıtım kaydıyla (Deployment) verir. Ajan bir kaydı yalnız
aşağıdaki satırlardan birine bire bir uyuyorsa işler. GitHub, ortam onayı bekleyen her iş için kendisi de bir kayıt açar
(görev adı `deploy`); ajan onlara ve tabloya uymayan her şeye dokunmaz.

| Tür | Ne | Ortam | Görev adı (task) | İş akışı | Tetikleyici | Kaydı açan | Onay | Kaydı açan iş | Plan |
|---|---|---|---|---|---|---|---|---|---|
| toplu | Ürün yayını | `production`, `production-keycloak` | `deploy:toplu` | `toplu-yayin.yml` | elle başlatma | `skylab-release[bot]` | var | `yayin` | yapıt `plan-<deneme>` |
| plan | Ayar değişikliğinin planı | `plan` | `plan` | `ayar-uygula.yml` | main'e push | `github-actions[bot]` | yok | `plan` | ajan hesaplar |
| ayar | Onaylı planın uygulanması | `production-config` | `deploy:ayar` | `ayar-uygula.yml` | main'e push | `github-actions[bot]` | var | `uygula` | ajanın günlüğündeki plan |
| gorev | Tek seferlik görev | `production-config` | `deploy:gorev` | `gorev.yml` | elle başlatma | `github-actions[bot]` | var | `gorev` | yapıt `plan-<deneme>` |

Kayıt nasıl açılır:

- `ref` koşunun tam commit'idir (`ref: ${{ github.sha }}`); dal adı verilmez. `auto_merge: false`, `required_contexts: []`.
- Yük (`payload`) bir JSON nesnesidir, dize değil: `{"surum": 1, "kosu": <run_id>, "deneme": <run_attempt>, "plan_sha256": "<64 onaltılık>"}`.
  Onaysız plan kaydında `plan_sha256` yoktur. Anahtarlar küçük harf ve tekil; bilinmeyen alan reddedilir.
- Onaylı türlerde kaydı, ortam onayını bekleyen iş açar ve onaydan sonraki **ilk** adımda açar. Bir denetim düşerse kayıt
  hiç açılmaz.
- Plan dosyası bu iş onay beklemeye başlamadan önce, aynı denemede yüklenir: yapıtın adı `plan-<deneme>`, içinde yalnız
  `plan.json`, zip'li (`archive: false` kullanılmaz). Yusuf onayı bu dosyayı görerek verir; ajan yalnız onu uygular.
- Yalnız tam yeniden koşu desteklenir. "Yalnız başarısız işleri yeniden koştur" eski denemenin planını taşır; ajan reddeder.
- Ayar ve plan kayıtları iş akışının main'deki en yeni koşusundan ve onun son denemesinden olmalı. Eski bir ayar
  koşusunu onaylamak, ondan sonra main'e girmiş ayarların üstüne eski durumu yazardı.

## Ajan bir kaydı nasıl doğrular

Sıra her türde aynıdır; ilk tutmayan kural kaydı reddeder:

1. Ortam ve görev adı tablodaki bir satır; kaydı açan beklenen App (`[bot]`); yük biçimi; `ref` = `sha`.
2. Ajanın günlüğünde bu kayıt ya da aynı onay (koşu + deneme) daha önce işlenmemiş: bir onay tek kayıt açar.
3. Koşu platform deposunun (çatal değil), beklenen iş akışının ve tetikleyicinin, dalı `main`, commit'i kaydın commit'i.
4. Commit main'in doğrudan geçmişinde (her birleşmenin main tarafı, en çok 1000 commit geride). Birleşmemiş bir dalın
   içeriği hiçbir zaman planlanmaz ya da uygulanmaz.
5. Kaydı açan iş o denemede tek ve gerçekten koşmuş (bir koşucuya atanmış, adımları var); kayıt o iş koşarken açılmış.
   Reddedilen bir onayın işi koşmaz; bu yüzden önceki denemenin onayı yeni denemenin kaydını geçirmez.
6. Onay geçmişinde bu ortam için en az bir onay var ve bu ortamı onaylayan her kişi ajanın listesinde (ad ve değişmez
   GitHub kimlik numarasıyla). Bekleyen bir dağıtım hiçbir zaman API ile onaylanmaz; bu kodda o çağrı yoktur.
7. Plan: yapıt tek, süresi dolmamış, bu koşunun ve commit'in, en çok 1 MiB, onay beklemesinden önce yüklenmiş;
   `plan.json`'un sha256'sı yükteki özet; dosya katı okunur ve kayıtla tutarlı (tür, ortam, koşu, deneme, commit), bu
   ajan sürümü için yazılmış, süresi dolmamış (en çok 24 saat).

Red kısa ve sabit bir neden kodudur (değer, ad ya da adres taşımaz). Ağ ve GitHub hataları geçicidir; kayıt sonraki
yoklamada yeniden denenir. GitHub'a giden özetlere hata metni değil yalnız sabit hata sınıfı (`github.HataSinifi`)
yazılır: ağ hatası metni sunucunun yerel adresini taşıyabilir.

## `plan.json` (sürüm 1)

```json
{
  "surum": 1, "tur": "toplu", "ortam": "production", "kosu": 0, "deneme": 1,
  "kaynak_commit": "<platform deposu commit'i, 40 karakter>", "ajan_surumu": "vX.Y.Z",
  "olusturma": "RFC 3339", "son_gecerlilik": "RFC 3339, oluşturmadan en çok 24 saat sonra",
  "urunler": [{"ad": "skymail-frontend", "kaynak_sha": "<40>", "agac": "<40>",
               "hedef_ozet": "sha256:<64>", "onceki_ozet": "sha256:<64>", "onceki_production": "<40>"}],
  "sonra": [{"urun": "skymail-frontend", "denetim": "dis-saglik", "saat": 6}]
}
```

- `hedef_ozet`: main'de test edilmiş imajın özeti; production'a yalnız bu dağıtılır. `onceki_ozet` ve
  `onceki_production`: yayından önceki durum (arada başka bir yayın girdiyse durmak ve geri dönmek için).
- `sonra`: yayından birkaç saat sonra yeniden koşulacak salt okur denetimler.
- Ürünün Dokploy uygulaması, imajı ve sağlık adresi plandan değil, ajanın gömülü kataloğundan gelir. İlk aşamada
  katalogda yalnız `skymail-frontend` var; öbürleri hatta girdikçe eklenir.
- Görev planı (`"tur": "gorev"`) yalnız bir `gorev` nesnesi taşır; biçimi bilet 25'te.

## Kimlik

Ajanın GitHub App'i `skylab-deployer`'dır; anahtarı OpenBao'da `kv/ops` → `deployer/github-app` kaydındadır. Ajan bu
anahtarla yalnız `skylab-infra` deposuna ve o anki kipin izinlerine daraltılmış bir saatlik token ister. Gölge kipin
izinleri yalnız okumadır (`actions`, `contents`, `deployments`, `metadata`), yani gölge kipte GitHub'a yazmak token
düzeyinde de olanaksızdır. Token yalnız bellekte durur, bitmeden 5 dakika önce yenilenir ve basıldığında `[gizli]`
yazar. GitHub'ın verdiği token'ın izinleri ya da depoları istenenden farklıysa token kullanılmaz.

## Bilinen sınırlar

- Ayar, plan ve görev kayıtlarını iş akışının kendi token'ı açar. Depoya yazma izni olan biri kendi dalındaki bir iş
  akışından da aynı kimlikle kayıt açabilir. Bu kayıt yalnız Yusuf'un onayladığı ve henüz işlenmemiş bir planı
  gösterebilir: planın içeriği değiştirilemez. Ayar uygulamasında ajan onaydan sonra planı yeniden hesaplar ve
  onaylananla aynı değilse durur. Kalan etki erken tetikleme ya da asıl kaydı "işlendi" diye düşürmektir.
- Onay anı GitHub API'sinde yok. "Plan onaydan önce hazırdı" kanıtı, onay bekleyen işin oluşturulma anıdır (GitHub bir işi
  beklediği işler bitince oluşturur).
- Yoklama ile çalışır (webhook yok): sunucuya gelen bağlantı açılmaz.
