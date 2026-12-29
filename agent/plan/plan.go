// Package plan, onaylı bir işin plan dosyasıdır (plan.json, sürüm 1). Toplu yayında plan, ürünlerin hangi test
// edilmiş imajla çıkacağını yazar; yayın iş akışı onu onaydan önce "plan-<deneme>" yapıtı olarak yükler, sha256'sını
// onay ekranının başına ve dağıtım kaydına koyar. Onaylayıcının onayı bu dosyaya verilmiştir; ajan yalnız onu uygular.
// Ajan dosyayı katı ayrıştırır: bilinmeyen, yinelenen ya da büyük harfli alan, eksik alan, biçimsiz değer ya da
// ajanın kataloğunda olmayan ürün reddedilir.
package plan

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

// Surum bu paketin okuduğu plan sürümüdür.
const Surum = 1

// Plan plan.json'dur.
type Plan struct {
	Surum         int       `json:"surum"`
	Tur           string    `json:"tur"`
	Ortam         string    `json:"ortam"`
	Kosu          int64     `json:"kosu"`
	Deneme        int       `json:"deneme"`
	KaynakCommit  string    `json:"kaynak_commit"`
	AjanSurumu    string    `json:"ajan_surumu"`
	Olusturma     time.Time `json:"olusturma"`
	SonGecerlilik time.Time `json:"son_gecerlilik"`
	Urunler       []Urun    `json:"urunler,omitempty"`
	Sonra         []Sonra   `json:"sonra,omitempty"`
	// Gorev yalnız görev planında ve onda her zaman vardır.
	Gorev *Gorev `json:"gorev,omitempty"`
}

// Gorev onaylı tek seferlik görevdir. Ne koşacağı planda değil, kaynak_commit'in gorevler/<ad>/ dizinindedir; Ozet o
// tanımın özetidir (gorev paketi). Ajan içeriği GitHub'dan alır ve özeti tutmuyorsa koşmaz.
type Gorev struct {
	Ad   string `json:"ad"`
	Ozet string `json:"ozet"`
}

// Urun toplu yayındaki bir ürünün planıdır. Uygulama, imaj ve sağlık ucu plandan değil ajanın kataloğundan gelir.
type Urun struct {
	Ad string `json:"ad"`
	// KaynakSHA ürünün main'de yayınlanan commit'i, Agac onun ağacı.
	KaynakSHA string `json:"kaynak_sha"`
	Agac      string `json:"agac"`
	// HedefOzet, main'de test edilmiş imajın özeti; production'a yalnız bu özet dağıtılır.
	HedefOzet string `json:"hedef_ozet"`
	// OncekiOzet yayından önce production'da koşan imajın özeti (geri dönüşün hedefi); OncekiProduction yayından önce
	// ürün deposunun production dalının başı (arada başka bir yayın girmediğini anlamak için).
	OncekiOzet       string `json:"onceki_ozet"`
	OncekiProduction string `json:"onceki_production"`
	// Duzeltme: site yayından önce zaten sağlıksız ve onaylayıcı bunu bilerek onayladı. Ajan yayından önceki sağlığı
	// yalnız bilgi olarak yazar ve yayın tutmazsa kendiliğinden geri dönmez: eski imaj da bozuktu. Alan yoksa yanlıştır.
	Duzeltme bool `json:"duzeltme,omitempty"`
	// Gocler yalnız veritabanı olan üründe ve onda her zaman vardır (yayında göç olmasa da).
	Gocler *Gocler `json:"gocler,omitempty"`
}

// Sonra, yayından Saat saat sonra yeniden koşulacak salt okur bir denetimdir (ör. ilk gerçek trafikten sonra sağlık;
// bugün tek-komut planlarındaki "sonra|" satırları).
type Sonra struct {
	Urun    string `json:"urun"`
	Denetim string `json:"denetim"`
	Saat    int    `json:"saat"`
}

// Ozet plan dosyasının sha256'sıdır (küçük harf onaltılık); Deployment yükündeki plan_sha256 bununla karşılaştırılır.
func Ozet(ham []byte) string {
	h := sha256.Sum256(ham)
	return hex.EncodeToString(h[:])
}

var (
	reSHA     = regexp.MustCompile(`^[0-9a-f]{40}$`)
	reOzet    = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	reSurum   = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)
	reAnahtar = regexp.MustCompile(`^[a-z0-9_]+$`)
	reGorev   = regexp.MustCompile(`^[a-z][a-z0-9-]{1,23}$`)
)

// GorevAdi adın bir görev adı (gorevler dizinindeki bir alt dizin) olabileceğini söyler.
func GorevAdi(ad string) bool { return reGorev.MatchString(ad) }

// Hata plan dosyasının neden reddedildiğidir. Katalog dışı ürün ayrı bir türdür (raporda ayrı neden).
type Hata struct {
	Urun  bool
	Ileti string
}

func (h *Hata) Error() string { return "plan.json: " + h.Ileti }

func hata(format string, a ...any) error { return &Hata{Ileti: fmt.Sprintf(format, a...)} }

// Ayristir plan.json'u katı ayrıştırır ve biçimini doğrular. Kayıtla tutarlılığı (ortam, koşu, deneme, commit, ajan
// sürümü, süre) çağıran (kayit) denetler.
func Ayristir(ham []byte) (*Plan, error) {
	if len(ham) > politika.EnBuyukPlan {
		return nil, hata("sınırdan büyük")
	}
	if err := KatiAnahtarlar(ham); err != nil {
		return nil, hata("%v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(ham))
	dec.DisallowUnknownFields()
	var p Plan
	if err := dec.Decode(&p); err != nil {
		return nil, hata("çözülemedi (bilinmeyen alan ya da biçim)")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, hata("nesneden sonra fazladan veri")
	}
	if p.Surum != Surum {
		return nil, hata("sürüm %d değil", Surum)
	}
	switch politika.Tur(p.Tur) {
	case politika.Toplu, politika.Gorev:
	default:
		return nil, hata("tür toplu ya da gorev değil")
	}
	if p.Ortam == "" || p.Kosu <= 0 || p.Deneme < 1 {
		return nil, hata("ortam, koşu ya da deneme eksik")
	}
	if !reSHA.MatchString(p.KaynakCommit) {
		return nil, hata("kaynak_commit tam SHA değil")
	}
	if !reSurum.MatchString(p.AjanSurumu) {
		return nil, hata("ajan_surumu biçimsiz")
	}
	if p.Olusturma.IsZero() || !p.SonGecerlilik.After(p.Olusturma) {
		return nil, hata("olusturma ya da son_gecerlilik geçersiz")
	}
	if p.SonGecerlilik.Sub(p.Olusturma) > politika.EnUzunPlanOmru {
		return nil, hata("geçerlilik %s'ten uzun", politika.EnUzunPlanOmru)
	}
	if politika.Tur(p.Tur) == politika.Gorev {
		if len(p.Urunler) != 0 || len(p.Sonra) != 0 || p.Gorev == nil {
			return nil, hata("görev planı yalnız gorev nesnesi taşır")
		}
		if !GorevAdi(p.Gorev.Ad) || !reDosyaOzet.MatchString(p.Gorev.Ozet) {
			return nil, hata("görevin adı ya da özeti geçersiz")
		}
		return &p, nil
	}
	if p.Gorev != nil {
		return nil, hata("toplu planda gorev alanı olmaz")
	}
	if len(p.Urunler) == 0 {
		return nil, hata("ürün yok")
	}
	adlar := map[string]bool{}
	for _, u := range p.Urunler {
		k, ok := politika.UrunBul(u.Ad)
		if !ok {
			return nil, &Hata{Urun: true, Ileti: "ürün ajanın kataloğunda değil"}
		}
		if k.Ortam != p.Ortam {
			return nil, &Hata{Urun: true, Ileti: "ürün bu ortamda yayınlanmaz"}
		}
		if adlar[u.Ad] {
			return nil, hata("ürün iki kez")
		}
		adlar[u.Ad] = true
		if !reSHA.MatchString(u.KaynakSHA) || !reSHA.MatchString(u.Agac) || !reSHA.MatchString(u.OncekiProduction) {
			return nil, hata("ürün commit ya da ağacı tam SHA değil")
		}
		if !reOzet.MatchString(u.HedefOzet) || !reOzet.MatchString(u.OncekiOzet) {
			return nil, hata("ürün özeti sha256:<64> değil")
		}
		if k.Goc != (u.Gocler != nil) {
			return nil, hata("göç bilgisi yalnız veritabanı olan üründe ve onda her zaman bulunur")
		}
		if k.Goc && k.Veritabani.DuzenHatasi() != nil {
			return nil, &Hata{Urun: true, Ileti: "ajan ürünün göç düzenini koşturamıyor"}
		}
		if err := u.Gocler.denetle(k.Veritabani.Kayit); err != nil {
			return nil, hata("%v", err)
		}
	}
	for _, s := range p.Sonra {
		if !adlar[s.Urun] || !politika.SonraDenetimiMi(s.Denetim) || s.Saat < 1 || s.Saat > 168 {
			return nil, hata("sonra satırı geçersiz")
		}
	}
	return &p, nil
}

// KatiAnahtarlar JSON'daki her nesnenin anahtarlarının küçük harf (a-z, 0-9, _) ve tekil olduğunu denetler. Go'nun
// çözücüsü anahtarları büyük/küçük harf ayırmadan eşler ve yinelenen anahtarda sonuncuyu alır; iki okuyucunun aynı
// dosyayı farklı anlamasını önlemek için ikisi de reddedilir.
func KatiAnahtarlar(ham []byte) error {
	dec := json.NewDecoder(bytes.NewReader(ham))
	dec.UseNumber()
	type kat struct {
		nesne    bool
		anahtar  bool
		gorulmus map[string]bool
	}
	var yigin []*kat
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			if len(yigin) != 0 {
				return errors.New("JSON yarım")
			}
			return nil
		}
		if err != nil {
			return errors.New("JSON çözülemedi")
		}
		var ust *kat
		if len(yigin) > 0 {
			ust = yigin[len(yigin)-1]
		}
		// Bir nesnede sıradaki belirteç anahtarsa (değer beklenmiyorsa) denetle.
		if ust != nil && ust.nesne && ust.anahtar {
			if d, ok := tok.(json.Delim); ok && d == '}' {
				yigin = yigin[:len(yigin)-1]
				ust = nil
				if len(yigin) > 0 {
					yigin[len(yigin)-1].anahtar = yigin[len(yigin)-1].nesne
				}
				continue
			}
			a, _ := tok.(string)
			if !reAnahtar.MatchString(a) {
				return errors.New("anahtar küçük harf değil")
			}
			if ust.gorulmus[a] {
				return errors.New("yinelenen anahtar")
			}
			ust.gorulmus[a] = true
			ust.anahtar = false
			continue
		}
		switch tok {
		case json.Delim('{'):
			yigin = append(yigin, &kat{nesne: true, anahtar: true, gorulmus: map[string]bool{}})
			continue
		case json.Delim('['):
			yigin = append(yigin, &kat{})
			continue
		case json.Delim(']'):
			yigin = yigin[:len(yigin)-1]
		}
		// Bir değer bitti: üst nesne yeniden anahtar bekler.
		if len(yigin) > 0 {
			yigin[len(yigin)-1].anahtar = yigin[len(yigin)-1].nesne
		}
	}
}
