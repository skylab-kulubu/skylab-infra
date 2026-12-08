// Package plan onaylı işin plan dosyasıdır (plan.json, sürüm 1). Toplu yayında tren TR-8'de üretir ve "plan-<deneme>"
// yapıtı olarak onaydan önce yükler; sha256'sı onay ekranının başında ve Deployment yükündedir (spec §6.1). Ajan
// dosyayı katı ayrıştırır: bilinmeyen alan, eksik alan, biçimsiz değer ya da katalog dışı ürün reddedilir.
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
	// Gorev tek seferlik görevin tanımıdır (bilet 25 biçimler); burada yalnız varlığı denetlenir.
	Gorev json.RawMessage `json:"gorev,omitempty"`
}

// Urun toplu yayındaki bir ürünün planıdır. Uygulama, imaj ve sağlık ucu plandan değil ajanın kataloğundan gelir.
type Urun struct {
	Ad string `json:"ad"`
	// KaynakSHA ürünün main'de yayınlanan commit'i, Agac onun ağacı.
	KaynakSHA string `json:"kaynak_sha"`
	Agac      string `json:"agac"`
	// HedefOzet test edilmiş imajın dizin özeti (P12: dağıtılan özet budur).
	HedefOzet string `json:"hedef_ozet"`
	// OncekiOzet yayın öncesi GHCR :production özeti (G3; geri dönüş hedefi), OncekiProduction yayın öncesi production başı.
	OncekiOzet       string `json:"onceki_ozet"`
	OncekiProduction string `json:"onceki_production"`
}

// Sonra AJ-11: yayından saat saat sonra koşacak salt okur denetim (bugünkü tek-komut "sonra|" satırları).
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
	reSHA   = regexp.MustCompile(`^[0-9a-f]{40}$`)
	reOzet  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	reSurum = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$|^dev$`)
)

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
		if len(p.Urunler) != 0 || len(p.Sonra) != 0 || len(p.Gorev) == 0 || p.Gorev[0] != '{' {
			return nil, hata("görev planı yalnız gorev nesnesi taşır")
		}
		return &p, nil
	}
	if len(p.Gorev) != 0 {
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
	}
	for _, s := range p.Sonra {
		if !adlar[s.Urun] || !politika.SonraDenetimiMi(s.Denetim) || s.Saat < 1 || s.Saat > 168 {
			return nil, hata("sonra satırı geçersiz")
		}
	}
	return &p, nil
}
