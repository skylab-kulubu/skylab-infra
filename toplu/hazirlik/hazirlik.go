// Package hazirlik sabit bir main geçmişinden gölge yayının PR kapsamını
// çıkarır. Ağ erişimi yapmaz, kanıtları kaynak okuyucusu sağlar.
package hazirlik

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/skylab-kulubu/skylab-infra/toplu/etiket"
	"github.com/skylab-kulubu/skylab-infra/toplu/ghpr"
	"github.com/skylab-kulubu/skylab-infra/toplu/kapi"
	"github.com/skylab-kulubu/skylab-infra/toplu/prsatir"
	"github.com/skylab-kulubu/skylab-infra/toplu/urun"
)

type Girdi struct {
	Depo           string
	MainSHA        string
	KaynakSHA      string
	ProductionAgac string
	IstenenSHA     string // Kullanıcının seçimi. Geri alma için zorunlu.
	GeriAl         bool
	Gecmis         []Commit // main ucundan geriye, ilk ebeveyn boyunca.
	Ekip           []string
	YasakGoc       []string
	GocTaramasi    bool // İki ağacın göçleri ve her PR'ın eski ve yeni yolları okundu.
}

type Commit struct {
	SHA, Agac, IlkEbeveyn string
	No                    int    // Commit konusundan.
	BirlesmeSHA           string // GitHub'da PR'ın merge_commit_sha alanı.
	Bilgi                 ghpr.Bilgi
}

type Sonuc struct {
	PRlar       []PR // En eskiden yeniye.
	Girmeyen    []int
	UyariSayisi int
}

type PR struct {
	No          int
	Yazar       string
	Birlestiren string
	SHA         string // Main'e giren commit.
	BasSHA      string // PR'ın kendi ucundaki commit.
	KanitOzeti  string // Yazar, yayın satırları ve geçerli etiket olayları, SHA-256.
}

// ErrDegisiklikYok ileri yönlü yayında hem main ucu hem seçilen kaynak
// production ile aynı ağacı taşıdığında döner. Geri almada kullanılmaz. Orada
// yalnız seçilen kaynağın ağacı production ile aynıysa ErrAyniKaynak döner.
var ErrDegisiklikYok = errors.New("Ana dal ile production dalı aynı, yayınlanacak değişiklik yok. " + cikis)

// ErrAyniKaynak main ilerlemişken production'daki kaynak yeniden istendiğinde döner.
var ErrAyniKaynak = errors.New("Seçilen kaynak zaten production dalında, ikinci kez yayımlanmaz. " + cikis)

// cikis yarıda kalan bir yayını aynı kaynakla yinelemek isteyene öbür yolları söyler.
const cikis = "Önceki yayın yarıda kaldıysa ve sunucu eski imajdaysa: kurtarma sihirbazını çalıştırın, main'e yeni bir commit birleştirin ya da geri_al ile eski bir kaynağa dönün."

var (
	kullanici = regexp.MustCompile(`^[A-Za-z0-9](-?[A-Za-z0-9])*$`)
	tamSHA    = regexp.MustCompile("^[0-9a-f]{40}$")
	squash    = regexp.MustCompile(`\(#([1-9][0-9]{0,8})\)$`)
	merge     = regexp.MustCompile(`^Merge pull request #([1-9][0-9]{0,8}) from [^[:space:]]+$`)
)

// AdlarGecerli onay ekranına yalnız GitHub kullanıcı adlarını ve yazar
// olarak izin verilen botları geçirir.
func (p PR) AdlarGecerli() bool {
	uygun := func(ad string) bool { return len(ad) <= 39 && kullanici.MatchString(ad) }
	if !uygun(p.Birlestiren) {
		return false
	}
	if uygun(p.Yazar) {
		return true
	}
	for _, bot := range etiket.VarsayilanBotlar {
		if strings.ToLower(p.Yazar) == bot {
			return true
		}
	}
	return false
}

// PRNo squash veya merge konusundaki PR numarasını bulur. Konu tek satırdır.
func PRNo(konu string) int {
	if strings.ContainsAny(konu, "\r\n") {
		return 0
	}
	for _, re := range []*regexp.Regexp{merge, squash} {
		if m := re.FindStringSubmatch(konu); m != nil {
			n, _ := strconv.Atoi(m[1])
			return n
		}
	}
	return 0
}

// GocMu hem PR'ın eski ve yeni dosya yollarında hem de ağaç taramasında kullanılır.
func GocMu(yol string) bool {
	return ghpr.VarsayilanGocMu(yol) || strings.HasPrefix(yol, "drizzle/") ||
		yol == "db/migrations" || yol == "migrations" || yol == "drizzle"
}

func gecerliSHA(s string) bool {
	return tamSHA.MatchString(s) && s != "0000000000000000000000000000000000000000"
}

// Aralik PR bilgisi okunacak [bas, son) dilimini verir. Production'a squash
// ile çıkıldığından taban, aynı ağacı taşıyan en yeni main commit'idir.
func Aralik(g Girdi) (bas, son int, err error) {
	if u, ok := urun.Bul(g.Depo); !ok || u.Goc == nil && len(g.YasakGoc) > 0 {
		return 0, 0, errors.New("ürün toplu yayının tablosunda olmalı, göçsüz üründe yasak_goc verilmez")
	}
	if !gecerliSHA(g.ProductionAgac) {
		return 0, 0, errors.New("production ağacı gerekli, ilk yayın desteklenmiyor")
	}
	if g.GeriAl && g.IstenenSHA == "" {
		return 0, 0, errors.New("geri alma için kaynak SHA'sı açıkça belirtilmeli")
	}
	if !gecerliSHA(g.KaynakSHA) || (g.IstenenSHA != "" && g.KaynakSHA != g.IstenenSHA) {
		return 0, 0, errors.New("seçilen kaynak SHA'sı doğrulanamadı")
	}
	kaynak, taban := -1, -1
	beklenen := g.MainSHA
	goruldu := map[string]bool{}
	for i, c := range g.Gecmis[:min(600, len(g.Gecmis))] {
		if c.SHA != beklenen || !gecerliSHA(c.SHA) || !gecerliSHA(c.Agac) || goruldu[c.SHA] {
			return 0, 0, errors.New("main ucundan başlayan ilk ebeveyn zinciri geçersiz")
		}
		goruldu[c.SHA] = true
		beklenen = c.IlkEbeveyn
		if c.SHA == g.KaynakSHA {
			kaynak = i
		}
		if c.Agac == g.ProductionAgac && taban < 0 {
			taban = i
		}
		if kaynak >= 0 && taban >= 0 {
			break
		}
	}
	switch {
	case kaynak < 0:
		return 0, 0, errors.New("kaynak main'in son 600 ilk ebeveyn kaydında yok")
	case taban < 0:
		return 0, 0, errors.New("production ağacı main'in son 600 ilk ebeveyn kaydında yok")
	case !g.GeriAl && g.Gecmis[0].Agac == g.ProductionAgac && g.Gecmis[kaynak].Agac == g.ProductionAgac:
		return 0, 0, ErrDegisiklikYok
	case g.Gecmis[kaynak].Agac == g.ProductionAgac:
		return 0, 0, ErrAyniKaynak
	case g.GeriAl && kaynak > taban:
		// Geri alınan PR'lar tekrar yayımlanmaz. Eski hedefin kendisi denetlenir.
		return kaynak, kaynak + 1, nil
	case !g.GeriAl && kaynak < taban:
		return kaynak, taban, nil
	default:
		return 0, 0, errors.New("yayın için daha yeni, geri alma için daha eski bir kaynak seçilmeli")
	}
}

// GocsuzUrun göçsüz tanımlı bir üründe bulunan göçün nedenidir.
func GocsuzUrun(bulunan string) error {
	return kapi.Acik("Ürün göçsüz tanımlı ama "+bulunan+". Göç bilgisi ürün tablosuna (toplu/urun) eklenmeden yayınlanmaz.", nil)
}

// Denetle eksik kanıtta kısmi kapsam döndürmez. Girmeyen PR'lar yalnız
// bilgilendirme içindir, bu yayının etiket ve bağımlılık kararına katılmaz.
func Denetle(g Girdi) (Sonuc, error) {
	bas, son, err := Aralik(g)
	if err != nil {
		return Sonuc{}, kapi.Kaynak.Hata(err)
	}
	if !g.GocTaramasi {
		return Sonuc{}, kapi.Goc.Hata(kapi.Acik("Göç yollarının taraması tamamlanmadı. İş akışı yeniden başlatılır.", nil))
	}
	u, _ := urun.Bul(g.Depo)
	var s Sonuc
	onceki := map[int]bool{}
	for i := son - 1; i >= bas; i-- {
		c := g.Gecmis[i]
		p := c.Bilgi.PR
		if c.No <= 0 || onceki[c.No] || p.No != c.No || p.Depo != g.Depo ||
			c.BirlesmeSHA != c.SHA || !gecerliSHA(c.Bilgi.BasSHA) {
			return Sonuc{}, kapi.Kapsam.Hata(fmt.Errorf("%.12s için tek ve eşleşen bir PR doğrulanamadı", c.SHA))
		}
		if !p.Birlesti || p.Taban != etiket.AnaDal {
			return Sonuc{}, kapi.Kapsam.Hata(fmt.Errorf("#%d main dalına birleşmemiş", c.No))
		}
		if p.Goc && u.Goc == nil {
			return Sonuc{}, kapi.Goc.Hata(GocsuzUrun(fmt.Sprintf("#%d göç dosyası değiştiriyor", c.No)))
		}
		if g.GeriAl { // Geri alma göç uygulamaz, göç incelemesi aranmaz.
			p.Goc = false
		}
		pr := PR{No: p.No, Yazar: p.Yazar, Birlestiren: p.Birlestiren, SHA: c.SHA, BasSHA: c.Bilgi.BasSHA}
		if !pr.AdlarGecerli() {
			return Sonuc{}, kapi.Kapsam.Hata(fmt.Errorf("#%d için yazar veya birleştiren adı geçersiz", c.No))
		}
		karar := etiket.Denetle(p, etiket.Kurallar{Ekip: g.Ekip})
		if !karar.Gecer {
			return Sonuc{}, kapi.Etiket.Hata(errors.New(strings.Join(karar.Nedenler, ", ")))
		}
		satir := prsatir.Ayristir(c.Bilgi.Govde)
		if !satir.Gecerli() {
			return Sonuc{}, kapi.Kapsam.Hata(fmt.Errorf("#%d yayın satırı geçersiz: %w", p.No, satir.Hatalar[0]))
		}
		// Tek ürünlü pilotun dış bağımlılıklar için canlı yayın kanıtı yok.
		// Tek başına production dalı sağlayanın çalıştığını göstermez.
		for _, b := range satir.Bagimliliklar {
			if b.Depo != g.Depo || !onceki[b.No] {
				return Sonuc{}, kapi.Kapsam.Hata(fmt.Errorf("#%d bağımlılığı %s#%d bu yayında önce gelmiyor ve canlıda olduğu doğrulanamadı", p.No, b.Depo, b.No))
			}
		}
		if len(satir.Ayarlar) > 0 {
			return Sonuc{}, kapi.Kapsam.Hata(fmt.Errorf("#%d için istenen ayar pilotta doğrulanamıyor", p.No))
		}
		for _, r := range satir.Roller {
			if !r.Yumusak {
				return Sonuc{}, kapi.Kapsam.Hata(fmt.Errorf("#%d için zorunlu Keycloak rolü pilotta doğrulanamıyor", p.No))
			}
			s.UyariSayisi++
		}
		// Birleşmiş PR'ın gövdesi ve etiketleri onay beklerken değişebilir.
		veri, err := json.Marshal(struct {
			Yazar           string
			Satirlar        []string
			Hazir, Inceleme *etiket.Koyan
		}{p.Yazar, satir.Satirlar(), karar.Hazir, karar.GocInceleme})
		if err != nil {
			return Sonuc{}, fmt.Errorf("#%d etiket bilgisi özetlenemedi", p.No)
		}
		pr.KanitOzeti = fmt.Sprintf("%x", sha256.Sum256(veri))
		s.PRlar = append(s.PRlar, pr)
		s.UyariSayisi += len(karar.Uyarilar)
		onceki[p.No] = true
	}
	for i := bas - 1; i >= 0; i-- {
		if no := g.Gecmis[i].No; no > 0 {
			s.Girmeyen = append(s.Girmeyen, no)
		} else {
			s.UyariSayisi++
		}
	}
	return s, nil
}
