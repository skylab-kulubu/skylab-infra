# Yayın ajanı (`skylab-deployer`)

ADR 0105 karar 4: sunucudaki yayın ajanı onaylı işi GitHub'dan çeker; sunucuya gelen bir yol açılmaz. Bu dizin ajanın
Go kodudur. Bugün **gölge kip**: ajan doğrular, hesaplar ve raporlar; hiçbir şeye yazmaz (bilet 06).

## Paketler

| Paket | Ne |
|---|---|
| `politika` | Ajan sürümüne gömülü kurallar: onaylayıcılar, güvenilir plan yazarları, kayıt türleri, ürün kataloğu, sınırlar |
| `github` | App JWT'si → kurulum token'ı (bellekte, depo ve izinle daraltılmış) ve platform deposunu okuyan çağrılar |
| `plan` | `plan.json` (sürüm 1): katı ayrıştırma ve özet |
| `kayit` | AJ-1: Deployment kaydının doğrulanması |
| `internal/sahtegithub` | Testlerin sahte GitHub'ı (yazımları sayar) |

## Sözleşme: kayıt türleri

Tren ve ayar iş akışları ajanın işini bir GitHub Deployment kaydıyla açar. Ajan bir kaydı yalnız aşağıdaki satırlardan
birine bire bir uyarsa işler; GitHub'ın ortam işleri için kendiliğinden açtığı kayıtlar (task `deploy`) ve öbür her
şey yok sayılır.

| Tür | Ortam | task | İş akışı | Olay | Oluşturan | Onay | Kaydı açan iş | Plan |
|---|---|---|---|---|---|---|---|---|
| toplu | `production`, `production-keycloak` | `deploy:toplu` | `toplu-yayin.yml` | `workflow_dispatch` | `skylab-release[bot]` | evet | `yayin` | yapıt `plan-<deneme>` |
| plan | `plan` | `plan` | `ayar-uygula.yml` | `push` | `github-actions[bot]` | hayır | `plan` | ajan hesaplar |
| ayar | `production-config` | `deploy:ayar` | `ayar-uygula.yml` | `push` | `github-actions[bot]` | evet | `uygula` | ajanın günlüğündeki plan |
| gorev | `production-config` | `deploy:gorev` | `gorev.yml` | `workflow_dispatch` | `github-actions[bot]` | evet | `gorev` | yapıt `plan-<deneme>` |

- Kayıt `ref` olarak koşunun tam SHA'sıyla açılır (`ref: ${{ github.sha }}`): kaydın `sha`'sı koşunun `head_sha`'sı olmalı.
- Yük (`payload`, sürüm 1): `{"surum": 1, "kosu": <run_id>, "deneme": <run_attempt>, "plan_sha256": "<64 onaltılık>"}`.
  Onaysız plan kaydında `plan_sha256` yoktur. Bilinmeyen alan reddedilir.
- Onaylı türlerde kaydı ortam kapısındaki iş (tablodaki ad) açar. Plan yapıtı bu iş beklemeye başlamadan önce, aynı
  denemede yüklenmiş olmalı; adı `plan-<deneme>` (yeniden koşu kendi yapıtını yükler) ve içinde yalnız `plan.json`.
- Ayar kaydında plan ajanın aynı koşu ve denemedeki plan kaydı için hesapladığı plandır: yükteki özet onunla aynı ve o
  plan onay beklemesi başlamadan hesaplanmış olmalı (spec §7.1 madde 3).

## AJ-1: doğrulama sırası

1. Kural (ortam + task), oluşturan (Bot), yük biçimi, SHA biçimi.
2. Günlük: aynı kayıt ya da aynı türde aynı koşunun aynı denemesi daha önce işlenmemiş (bir onay tek kayıt açar).
3. Koşu ve kayıttaki deneme: depo ve baş depo `skylab-kulubu/skylab-infra` (çatal değil), iş akışı yolu, olay, dal `main`,
   `head_sha` = kaydın `sha`'sı.
4. Commit `main`'in ilk ebeveyn zincirinde (en çok 1000 commit geride). Birleşmemiş dal içeriği ve birleştirmenin ikinci
   ebeveyni hiçbir zaman planlanmaz.
5. Kaydı açan iş: o denemede tek, koşmuş (atlanmamış, iptal edilmemiş); kayıt o iş koşarken açılmış.
6. Onay geçmişi (`GET …/actions/runs/{id}/approvals`): bu ortam için en az bir `approved`; bu ortamı onaylayan her satır
   gömülü onaylayıcı listesinden. Bekleyen dağıtım hiçbir zaman API ile onaylanmaz (bu kodda o uç yoktur).
7. Plan: yapıt (tek, süresi dolmamış, bu koşunun ve commit'in, ≤ 1 MiB, zamanı denemenin başı ile onay beklemesinin
   başı arasında) → `plan.json`'un sha256'sı = yükteki özet → katı ayrıştırma → kayıtla tutarlılık (tür, ortam, koşu,
   deneme, commit), ajan sürümü bu ajanınki, süresi dolmamış.

İlk tutmayan kural kaydı kesin reddeder (kısa bir neden kodu; değer, ad ya da adres taşımaz). Ağ ve GitHub hataları
geçicidir, kayıt sonraki yoklamada yeniden denenir.

## `plan.json` (sürüm 1)

```json
{
  "surum": 1, "tur": "toplu", "ortam": "production", "kosu": 0, "deneme": 1,
  "kaynak_commit": "<platform deposu commit'i, 40>", "ajan_surumu": "vX.Y.Z",
  "olusturma": "RFC 3339", "son_gecerlilik": "RFC 3339 (oluşturmadan en çok 24 saat sonra)",
  "urunler": [{"ad": "skymail-frontend", "kaynak_sha": "<40>", "agac": "<40>",
               "hedef_ozet": "sha256:<64>", "onceki_ozet": "sha256:<64>", "onceki_production": "<40>"}],
  "sonra": [{"urun": "skymail-frontend", "denetim": "dis-saglik", "saat": 6}]
}
```

Ürünün uygulaması, imajı ve sağlık ucu plandan değil, ajanın gömülü kataloğundan gelir (Faz 1: yalnız
`skymail-frontend`). Görev planı (`"tur": "gorev"`) yalnız bir `gorev` nesnesi taşır; biçimi bilet 25'te.

## Kimlik

`skylab-deployer` App'inin anahtarı OpenBao `kv/ops` → `deployer/github-app` kaydındadır. Ajan App JWT'siyle (RS256,
`iss` = client_id, 9 dakika) yalnız `skylab-infra`'ya ve kipin izinlerine daraltılmış bir kurulum token'ı ister; gölge
kipin izinleri yalnız okur (`actions`, `contents`, `deployments`, `metadata`: read). Token yalnız bellekte durur, bitmeden
5 dakika önce yenilenir; yanıttaki izin ya da depo istenenden farklıysa token kullanılmaz.
