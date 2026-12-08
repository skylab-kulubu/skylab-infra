# skylab-infra

SKY LAB'in yayın hattı ve platform ayarları. Production'a giden her değişiklik onaylı bir GitHub hattından geçer, sunucudaki yayın ajanı onu buradan çekip uygular ([ADR 0105](https://github.com/skylab-kulubu/e-skylab/blob/main/docs/adr/0105-production-changes-go-through-an-approved-github-pipeline-and-a-pull-agent-applies-them-on-the-server.md)).

- **Toplu yayın (release train):** ürünleri production'a çıkaran iş akışı. Onay ortamları `production`, `production-keycloak` ve `production-config`; onay yalnız GitHub arayüzünde verilir.
- **Yayın ajanı (`skylab-deployer`):** sunucuda çalışır, onaylı kayıtları ve istenen durumu bu depodan çeker.
- **İstenen durum:** Dokploy ve Cloudflare (OpenTofu), sunucu dosyaları (Ansible), RabbitMQ tanımları.

## Kod

Go modülü `github.com/skylab-kulubu/skylab-infra` (sürüm `go.mod`'da; `Go` iş akışı gofmt, vet ve test koşar).

- `toplu/prsatir`: PR gövdesindeki yayın satırları (`Bağımlılık:`, `Keycloak rolü:`, `Ayar:`). Dilbilgisi e-skylab'ın `pr-yayin-satirlari.yml` denetimiyle aynı; ortak fikstürler `testdata/ortak`.
- `toplu/etiket`: PR etiket kapıları (`yayina-hazir`, `yayin-engeli`, `goc-incelendi`) ve etiketi kimin koyduğu. Saf işlev: girdi PR bilgisi, çıktı karar.
- `toplu/ghpr`: bu iki pakete girdi toplayan, yalnız okuyan GitHub istemcisi.

## Kurallar

- Depo herkese açık. Sır, IP adresi ve kişisel veri girmez; sır değerleri OpenBao'da durur, burada yalnız referansı olur. CI-5 denetler.
- `main`'e yalnız PR ile girilir. PR başlığı Conventional Commits biçimindedir.
- Bütün Action'lar tam commit SHA'sıyla sabitlenir. `pull_request_target` kullanılmaz.
- Bekleyen dağıtımlar API ile onaylanmaz.
