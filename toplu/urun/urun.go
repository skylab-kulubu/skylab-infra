// Package urun toplu yayının tanıdığı ürünlerin GitHub ve sandbox tarafıdır. Ürünün production'daki yerini ajanın kataloğu
// (agent/politika) söyler, iki tabloda aynı ad aynı üründür.
package urun

import (
	"net/http"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

type Urun struct {
	Ad string // Deponun ve imajın adı.
	// Gate test akışında dal korumasının istediği iştir.
	Gate string
	// Hat ürünü test eden ve imajını yayımlayan iş akışlarıdır.
	Hat Hat
	// YanImajlar aynı yayında production etiketini alan ama ajanın sunucuya koymadığı imajlardır.
	YanImajlar []string
	// SandboxSaglik sandbox'ın sağlık adresidir, sağlıklıyken SandboxKod döner. Sandbox'ı olmayan üründe boştur.
	SandboxSaglik string
	SandboxKod    int
	// SandboxSayfa sandbox'ın derlemenin commit'ini taşıyan sayfasıdır (dpl=<commit>). Sayfası olmayan üründe boştur:
	// sandbox'ın yalnız sağlığı okunur, onay metni bunu söyler.
	SandboxSayfa string
	// Goc veritabanı göçü taşıyan üründe doludur.
	Goc *Goc
}

// Goc ürünün göç dosyalarının ve onları denetleyen kanıtın yeridir.
type Goc struct {
	// Dizin göçlerin dizinidir, Duzen oradaki dosyaların adlarıdır.
	Dizin string
	Duzen *Duzen
	// Is goc.yml akışında ortak göç denetiminin işidir. Raporu aynı koşunun goc-denetimi yapıtıdır.
	Is string
	// Belge, imajın kendisinden yeni şemayla açıldığını söyleyen dosyadır, Cumle onu söyleyen sözleridir. Cümle o imajın
	// kaynağında yoksa göç taşıyan plan hazırlanmaz.
	Belge, Cumle string
}

var tablo = []Urun{{
	Ad: "skymail-frontend", Gate: "checks", Hat: ortakHat("imaj"),
	SandboxSaglik: "https://sandbox-mail.yildizskylab.com/api/health", SandboxKod: http.StatusOK,
	SandboxSayfa: "https://sandbox-mail.yildizskylab.com/login",
}, {
	Ad: "skynotify-backend", Gate: "gate", Hat: ortakHat("imaj"),
	SandboxSaglik: "https://sandbox-api.yildizskylab.com/api/skynotify/ready", SandboxKod: http.StatusNoContent,
	Goc: &Goc{
		Dizin: "db/migrations/", Duzen: golangMigrate, Is: "goc / denetim",
		Belge: "docs/database-migrations.md", Cumle: "büyük ve kirli değilse imaj hiçbir migration uygulamadan",
	},
}, {
	Ad: "core-backend", Gate: "gate", Hat: ortakHat("image (core-backend)"),
	YanImajlar:    []string{"core-backend-media-frame", "core-pdf-tools"},
	SandboxSaglik: "https://sandbox-api.yildizskylab.com/v1/ready", SandboxKod: http.StatusNoContent,
	Goc: &Goc{
		Dizin: "db/migrations/", Duzen: golangMigrate, Is: "goc / denetim",
		Belge: "README.md", Cumle: "A database newer than the image does not stop it: the image applies nothing, changes no row and serves",
	},
}, {
	Ad: "account-center", Gate: "gate", Hat: hesapMerkeziHatti,
	Goc: &Goc{
		Dizin: "migrations/", Duzen: numaraliAd, Is: "goc / denetim",
		Belge: "README.md", Cumle: "Veritabanı imajdan yeniyse imaj hiçbir migration uygulamadan açılır",
	},
}, {
	Ad: "skynotify-frontend", Gate: "checks", Hat: ortakHat("imaj"),
	SandboxSaglik: "https://sandbox-notify.yildizskylab.com/api/health", SandboxKod: http.StatusOK,
	SandboxSayfa: "https://sandbox-notify.yildizskylab.com/login",
}}

// Bul tablodan ürünü bulur.
func Bul(ad string) (Urun, bool) {
	for _, u := range tablo {
		if u.Ad == ad {
			return u, true
		}
	}
	return Urun{}, false
}

// Depo GitHub deposunun tam adıdır.
func (u Urun) Depo() string { return politika.Sahip + "/" + u.Ad }

// SatirBasina ürünün göç aracının her göçü ayrı bir satırda tuttuğunu söyler. Böyle bir araç kayıtta olmayan her göçü uygular,
// golang-migrate ise yalnız kayıttaki son göçten yenilerini.
func (u Urun) SatirBasina() bool {
	a, _ := politika.UrunBul(u.Ad)
	return a.Veritabani.Kayit.SatirBasina()
}

// SurumHanesi ürünün göç sürümlerinin hane sayısıdır.
func (u Urun) SurumHanesi() int {
	a, _ := politika.UrunBul(u.Ad)
	return a.Veritabani.Kayit.SurumHanesi()
}

// Imaj ürünün etiketsiz GHCR imajıdır.
func (u Urun) Imaj() string { return "ghcr.io/" + u.Depo() }

// Adlar tablodaki ürünlerin adlarıdır.
func Adlar() []string {
	l := make([]string, len(tablo))
	for i, u := range tablo {
		l[i] = u.Ad
	}
	return l
}
