package akis

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/toplu/imaj"
)

// Yazar onaydan sonraki GitHub yazımlarıdır. Yöntemler hiçbir isteği kendiliğinden yinelemez; neyin
// yinelenebileceğine akış karar verir. Hata metinleri public günlüğe girer, bu yüzden yanıt gövdesi, adres veya
// belirteç taşımaz.
type Yazar interface {
	// Kosular production commit'inin push koşularını, işleriyle birlikte okur.
	imaj.Okuyucu
	Simdi() time.Time
	Uyu(ctx context.Context, d time.Duration) error

	// Platform deposundaki dağıtım kaydı. Yanıtları akış doğrular.
	DagitimAc(ctx context.Context, govde json.RawMessage) (*http.Response, error)
	DurumlariOku(ctx context.Context, id int64) (*http.Response, error)
	DurumYaz(ctx context.Context, id int64, durum, aciklama string) (*http.Response, error)

	// Ürün deposundaki yayın PR'ı.
	PRAc(ctx context.Context, i PRIstegi) (int, error)
	PRDurumu(ctx context.Context, no int) (YayinPR, error)
	// Birlestir squash ile birleştirir ve oluşan commit'i yeniden okur. Production dalına hiçbir şey girmediği
	// kesinse ErrBirlesmedi döner. Başka her hatada dal ilerlemiş olabilir.
	Birlestir(ctx context.Context, no int, basSHA, baslik, govde string) (Commit, error)
	// Temizle açık kalan yayın PR'ını kapatır ve onun dalını siler.
	Temizle(ctx context.Context, no int) error

	// Surum doğrulanmış yayının sürüm etiketini ve Release'ini açar, sürümün adını döndürür. Sürüm ya da notu
	// onaylanan kanıttakinden farklıysa hiçbir şey açmaz.
	Surum(ctx context.Context, k Kanit, production string) (string, error)
}

// ErrBirlesmedi yayın PR'ının birleşmediği kesin olarak biliniyor demektir.
var ErrBirlesmedi = errors.New("yayın PR'ı birleşmedi")

// PRIstegi production'a açılacak yayın PR'ıdır. PR tek commit taşır: Agac main'de test edilen ağaç, Ebeveyn
// production dalının o anki ucudur.
type PRIstegi struct {
	Dal, Baslik, Govde string
	Agac, Ebeveyn      string
}

type Commit struct{ SHA, Agac, Ebeveyn, Konu string }

func (c Commit) uygun(agac, ebeveyn, iz string) bool {
	return sha.MatchString(c.SHA) && c.SHA != ebeveyn && c.Agac == agac &&
		c.Ebeveyn == ebeveyn && !strings.ContainsAny(c.Konu, "\r\n") && strings.Contains(c.Konu, iz)
}

// YayinPR yayın PR'ının ve dayandığı production durumunun tek okumasıdır.
type YayinPR struct {
	No                    int
	Aday                  Commit // PR dalının ucundaki commit.
	Baslik, BasSHA, Taban string
	Acik                  bool
	// Kontroller bütün denetimlerin toplamıdır: "success", "pending" veya "failure".
	Kontroller string
	// Gate dal korumasının istediği işin sonucudur. İş daha görünmüyorsa boştur, bitmediyse "pending" olur.
	Gate string
	// Birlestirme GitHub'ın mergeable_state değeridir.
	Birlestirme string
	// Production production dalının, Ozet production etiketinin okuma anındaki değeridir.
	Production, Ozet string
}

// ayni PR'ın hâlâ onaylanan ağacı, beklenen production ucunun üstünde taşıdığını söyler.
func (pr YayinPR) ayni(u plan.Urun, taban, iz string) bool {
	return pr.No > 0 && pr.Acik && pr.Taban == "production" && strings.Contains(pr.Baslik, iz) &&
		pr.Aday.uygun(u.Agac, taban, iz) && pr.BasSHA == pr.Aday.SHA && pr.Production == taban &&
		// İkinci denemede production etiketi, geç başlayan ilk koşuyla onaylanan imaja geçmiş olabilir.
		(pr.Ozet == u.OncekiOzet || taban != u.OncekiProduction && pr.Ozet == u.HedefOzet)
}

func (pr YayinPR) yesil() bool {
	return pr.Kontroller == "success" && pr.Gate == "success" && (pr.Birlestirme == "clean" || pr.Birlestirme == "has_hooks")
}

// dustu beklemenin düzeltmeyeceği bir sonucu ayırır. GitHub birleştirilebilirliği sonradan hesapladığı için
// "unknown", "blocked" ve "unstable" beklenir.
func (pr YayinPR) dustu() bool {
	return pr.Kontroller != "success" && pr.Kontroller != "pending" ||
		pr.Gate != "" && pr.Gate != "pending" && pr.Gate != "success" ||
		pr.Birlestirme == "dirty" || pr.Birlestirme == "draft"
}

// Evre yazımların nereye kadar geldiğidir. Yayın yarıda durursa ne yapılacağını bu belirler.
type Evre int

const (
	// EvreYok: production'a dokunan bir yazım yok.
	EvreYok Evre = iota
	// EvreBirlesti: production dalı ilerledi veya ilerlemiş olabilir. Ajana bildirilmedi, sunucu değişmedi.
	EvreBirlesti
	// EvreTeslim: terfi ajana bildirildi veya bildirilmiş olabilir. Sunucudaki sonucu ajan belirler.
	EvreTeslim
	// EvreYayinda: ajan yayını sunucuda doğruladı.
	EvreYayinda
)

// Sonuc yayının vardığı yerdir. Hata dönse de dolu alanlar geçerlidir.
type Sonuc struct {
	Evre       Evre
	Kayit      int64  // Dağıtım kaydının numarası.
	PR         int    // Son açılan yayın PR'ı.
	Production string // Production dalına giren commit.
	Surum      string // Geri almada boş kalır.
}
