// Package surum, yayınlanan main aralığından sürüm numarasını ve sürüm notunu çıkarır. GitHub'a dokunmaz.
package surum

import (
	"cmp"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/skylab-kulubu/skylab-infra/toplu/hazirlik"
)

// Surum kararlı bir vX.Y.Z sürümüdür.
type Surum struct{ X, Y, Z int }

var (
	bicim = regexp.MustCompile(`^v(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})$`)
	// Conventional Commits başlığı: tür, kapsam, kırıcı işareti, açıklama.
	konuBicimi = regexp.MustCompile(`^([a-z]+)(?:\(([^)]*)\))?(!)?: (.+)$`)
	kiriciSon  = regexp.MustCompile(`(?m)^BREAKING[ -]CHANGE:`)
	// Notta görünmemesi gereken izler: başkasına bildirim gönderen @ad, yazım aracı satırı, iç iş numarası.
	icIz = regexp.MustCompile(`(?i)co-authored|generated with|(^|[^\pL\pN])@[a-z0-9-]+([^/a-z0-9-]|$)|(^|[^\pL\pN])(bilet|ticket|issue)( no| numarası)? ?#?[0-9]+`)
)

// Coz ad kararlı bir sürüm değilse false döner (ön sürüm ve v'siz etiketler sayılmaz).
func Coz(ad string) (Surum, bool) {
	m := bicim.FindStringSubmatch(ad)
	if m == nil {
		return Surum{}, false
	}
	var s Surum
	for i, x := range []*int{&s.X, &s.Y, &s.Z} {
		*x, _ = strconv.Atoi(m[i+1])
	}
	return s, true
}

func (s Surum) String() string { return fmt.Sprintf("v%d.%d.%d", s.X, s.Y, s.Z) }

// Karsilastir s, b'den küçükse negatif, büyükse pozitif döner.
func (s Surum) Karsilastir(b Surum) int {
	return cmp.Or(cmp.Compare(s.X, b.X), cmp.Compare(s.Y, b.Y), cmp.Compare(s.Z, b.Z))
}

// Kayan s'nin ilerlettiği imaj etiketleridir: kolunun en yenisiyse vX.Y ve vX (0.x'te yok), hepsinin en yenisiyse
// latest. hepsi s'yi de içerebilir.
func (s Surum) Kayan(hepsi []Surum) []string {
	kol, ana, en := true, s.X > 0, true
	for _, b := range hepsi {
		if s.Karsilastir(b) >= 0 {
			continue
		}
		en = false
		ana = ana && b.X != s.X
		kol = kol && (b.X != s.X || b.Y != s.Y)
	}
	var k []string
	if kol {
		k = append(k, fmt.Sprintf("v%d.%d", s.X, s.Y))
	}
	if ana {
		k = append(k, fmt.Sprintf("v%d", s.X))
	}
	if en {
		k = append(k, "latest")
	}
	return k
}

// Commit main'in ilk ebeveyn zincirindeki bir commit'tir. Squash ile her PR tek commit olur.
type Commit struct{ SHA, Mesaj string }

// bolum notun başlıklarının sırasıdır.
type bolum int

const (
	kirici bolum = iota
	yeni
	duzeltme
	performans
	altyapi
	belge
	diger
	bolumSayisi
)

var basliklar = [bolumSayisi]string{"Kırıcı değişiklikler", "Yeni", "Düzeltme", "Performans", "Altyapı", "Belge", "Diğer"}

func (c Commit) satir() (bolum, string) {
	konu, govde, _ := strings.Cut(c.Mesaj, "\n")
	// Konu PR başlığından gelir ve onay metnine girer. Satırı bozan ya da yazıyı ters çeviren karakterler silinir.
	konu = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, konu))
	b, kapsam, aciklama := diger, "", konu
	if m := konuBicimi.FindStringSubmatch(konu); m != nil {
		kapsam, aciklama = m[2], m[4]
		switch m[1] {
		case "feat":
			b = yeni
		case "fix":
			b = duzeltme
		case "perf":
			b = performans
		case "build", "ci":
			b = altyapi
		case "docs":
			b = belge
		}
		if m[3] != "" || kiriciSon.MatchString(govde) {
			b = kirici
		}
	}
	if konu == "" || icIz.MatchString(konu) {
		kapsam, aciklama = "", fmt.Sprintf("ayrıntı %.7s commit'inde", c.SHA)
		if no := hazirlik.PRNo(konu); no > 0 {
			aciklama = fmt.Sprintf("ayrıntı PR'da (#%d)", no)
		}
	}
	if kapsam != "" {
		return b, fmt.Sprintf("- **%s:** %s", kapsam, aciklama)
	}
	return b, "- " + aciklama
}

// Sonraki aralıktaki en büyük değişikliğe göre s'den sonraki sürümdür. 0.x'te kırıcı değişiklik Y'yi artırır.
func (s Surum) Sonraki(aralik []Commit) Surum {
	en := diger
	for _, c := range aralik {
		b, _ := c.satir()
		en = min(en, b)
	}
	switch {
	case en == kirici && s.X > 0:
		return Surum{X: s.X + 1}
	case en <= yeni:
		return Surum{X: s.X, Y: s.Y + 1}
	}
	return Surum{X: s.X, Y: s.Y, Z: s.Z + 1}
}

// Notlar değişiklikleri başlıklara ayırır. aralik eskiden yeniye sıralıdır.
func Notlar(aralik []Commit) string {
	var bolumler [bolumSayisi][]string
	for _, c := range aralik {
		b, satir := c.satir()
		bolumler[b] = append(bolumler[b], satir)
	}
	var not strings.Builder
	for i, satirlar := range bolumler {
		if len(satirlar) > 0 {
			fmt.Fprintf(&not, "### %s\n\n%s\n\n", basliklar[i], strings.Join(satirlar, "\n"))
		}
	}
	return not.String()
}
