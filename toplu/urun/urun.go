// Package urun toplu yayının tanıdığı ürünlerin GitHub ve sandbox tarafıdır. Ürünün production'daki yerini ajanın kataloğu
// (agent/politika) söyler, iki tabloda aynı ad aynı üründür.
package urun

import (
	"net/http"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

type Urun struct {
	Ad string // Deponun ve imajın adı.
	// Gate checks.yml akışında dal korumasının istediği iştir.
	Gate string
	// SandboxSaglik sandbox'ın sağlık adresidir, sağlıklıyken SandboxKod döner.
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
	// Dizin golang-migrate göçlerinin dizinidir: <14 hane>_<ad>.up.sql ve <14 hane>.verify.sql.
	Dizin string
	// Is goc.yml akışında ortak göç denetiminin işidir. Raporu aynı koşunun goc-denetimi yapıtıdır.
	Is string
	// Belge, imajın kendisinden yeni şemayla açıldığını söyleyen dosyadır, Cumle onu söyleyen sözleridir. Cümle o imajın
	// kaynağında yoksa göç taşıyan plan hazırlanmaz.
	Belge, Cumle string
}

var tablo = []Urun{{
	Ad: "skymail-frontend", Gate: "checks",
	SandboxSaglik: "https://sandbox-mail.yildizskylab.com/api/health", SandboxKod: http.StatusOK,
	SandboxSayfa: "https://sandbox-mail.yildizskylab.com/login",
}, {
	Ad: "skynotify-backend", Gate: "gate",
	SandboxSaglik: "https://sandbox-api.yildizskylab.com/api/skynotify/ready", SandboxKod: http.StatusNoContent,
	Goc: &Goc{
		Dizin: "db/migrations/", Is: "goc / denetim",
		Belge: "docs/database-migrations.md", Cumle: "büyük ve kirli değilse imaj hiçbir migration uygulamadan",
	},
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
