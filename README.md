# skylab-infra

SKY LAB'in yayın hattı ve platform ayarları. [Onaylı yayın tasarımına](https://github.com/skylab-kulubu/e-skylab/blob/main/docs/adr/0105-production-changes-go-through-an-approved-github-pipeline-and-a-pull-agent-applies-them-on-the-server.md) geçiş sürüyor. Yayın ajanı gölge kipte çalışıyor. Ürünleri hâlâ yayın sihirbazları dağıtıyor.

- [**Toplu yayın**](toplu/README.md) varsayılan olarak kapalıdır. Elle başlatıldığında yalnız `skymail-frontend` için plan hazırlar. GitHub arayüzünde `production` onayı verildiğinde planı yeniden doğrular. Dağıtım yapmaz.
- [**Tek seferlik görevler**](gorevler/README.md): onayla bir kez koşan betikler ve salt okur teşhis sorguları. Kapalı.
- **Yayın ajanı (`skylab-deployer`):** sunucuda çalışır, onaylı kayıtları ve istenen durumu bu depodan çeker.
- [**Panel modülleri**](panelmodul/README.md): yönetim panelinin çalışma anında yüklediği modüllerin barındırılması ve kaydı. Bugün yalnız sandbox.
- **İstenen durum:** Dokploy ve Cloudflare (OpenTofu), sunucu dosyaları (Ansible), RabbitMQ tanımları.

## Kod

Go modülü `github.com/skylab-kulubu/skylab-infra` (sürüm `go.mod`'da; `Go` iş akışı gofmt, vet ve test koşar).

- `toplu/prsatir`: PR gövdesindeki yayın satırları (`Bağımlılık:`, `Keycloak rolü:`, `Ayar:`). Dilbilgisi e-skylab'ın `pr-yayin-satirlari.yml` denetimiyle aynı; ortak fikstürler `testdata/ortak`.
- `toplu/etiket`: PR etiket kapıları (`yayina-hazir`, `yayin-engeli`, `goc-incelendi`) ve etiketi kimin koyduğu. Saf işlev: girdi PR bilgisi, çıktı karar.
- `toplu/ghpr`: bu iki pakete girdi toplayan, yalnız okuyan GitHub istemcisi.
- [`toplu/olcut`](toplu/olcut/README.md): dağıtım kayıtlarından haftalık yayın ölçütleri. Depo değişkeni `OLCUT_ACIK` ile açılır.

## Denetimler

- **İlişkilendirme dosyaları** (`ci/iliskilendirme-denetimi.sh`, her gün): mobil uygulamanın bağlantıları açabilmesi için `yildizskylab.com`, `skyl.app` ve `app.yildizskylab.com`'un `/.well-known/apple-app-site-association` dosyası 200, `application/json`, yönlendirmesiz ve beklenen appID'yle dönmeli; düşerse iş kırmızı. `assetlinks.json` için Android imza parmak izleri betikte tanımlanana kadar yalnız uyarı verilir.
- **Panel modülleri** (`ci/panel-modul-denetimi.sh`, her gün): sunucudaki modül kaydı ve sunulan dosyalar depodakiyle aynı olmalı. Sandbox kurulunca depo değişkeni `PANEL_MODUL_SANDBOX=true` ile başlar.

## Kurallar

- Depo herkese açık. Sır, IP adresi ve kişisel veri girmez; sır değerleri OpenBao'da durur, burada yalnız referansı olur. CI-5 denetler.
- `main`'e yalnız PR ile girilir. PR başlığı Conventional Commits biçimindedir.
- Bütün Action'lar tam commit SHA'sıyla sabitlenir. `pull_request_target` kullanılmaz.
- Bekleyen dağıtımlar API ile onaylanmaz.
