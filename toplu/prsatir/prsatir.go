// Package prsatir PR gövdesindeki yayın satırlarını ayrıştırır; toplu yayın ürünlerin
// bağımlılık sırasını, PR denetimi de satırların biçimini bunlardan okur (ADR 0105).
//
// Satırlar:
//
//	Bağımlılık: <depo>#<no>                    bu PR, <depo>#<no> yayında olmadan çıkmaz (her biri ayrı satır)
//	Keycloak rolü: [~]<rol>|<gruplar>[|<açıklama>]  rol tanımı Keycloak production'da olmalı; ~ yumuşak (uyarı)
//	Ayar: <uygulama>.<AD>                      ortam satırı platform deposunda istenen durumda olmalı
//
// Dilbilgisi e-skylab'ın ortak iş akışı pr-yayin-satirlari.yml ile birebir aynıdır; testdata/ortak altındaki
// fikstürler oradan alınmıştır ve iki uygulama aynı sonuç satırlarını üretir. Baştaki ve sondaki boşluklar
// atılır; satır tam olarak öneklerden biriyle başlamıyorsa serbesttir. Toplu yayın okumayacağı için şunlar hatadır:
// önekin yanlış yazılmış hali (Türkçe harfler ve ASCII büyük harf katlanınca önek, ardından iki nokta) ve liste
// imi (- * + >) ya da kalın yazı (**) kaldırılınca geçerli olan satır. Kod bloğu (``` ya da ~~~) ve HTML yorumu
// içindeki satırlar sayılmaz. Aynı sonuç satırı iki kez yazılırsa ikincisi hatadır. Depo sahip önekiyle
// (skylab-kulubu/core-backend#582) yazılabilir; sonuçta önek atılır. PR numarası en çok 9 hane; rol açıklamasında
// ' ` | ve denetim karakteri olmaz.
package prsatir

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Önekler.
const (
	OnekBagimlilik = "Bağımlılık:"
	OnekRol        = "Keycloak rolü:"
	OnekAyar       = "Ayar:"
)

// Hata kodları (e-skylab iş akışının sonuç satırlarıyla aynı).
const (
	KodBagimlilikBicim = "bagimlilik-bicim"
	KodRolBicim        = "rol-bicim"
	KodAyarBicim       = "ayar-bicim"
	KodOnekYazimi      = "onek-yazimi"
	KodTekrar          = "tekrar"
)

// Bagimlilik: bu PR'ın yayına girmeden önce yayında (aynı toplu yayında önce ya da canlıda) olması gereken PR.
type Bagimlilik struct {
	Depo  string
	No    int
	Satir int
}

// KeycloakRolu: PR'ın istediği rol tanımı. Gruplar boşlukla ayrılmış adlardır (ADMIN YK DK).
type KeycloakRolu struct {
	Rol         string
	Gruplar     []string
	Aciklama    string
	AciklamaVar bool
	Yumusak     bool
	Satir       int
}

// Ayar: platform deposunda istenen durumda olması gereken ortam satırı.
type Ayar struct {
	Uygulama string
	Ad       string
	Satir    int
}

// Hata: yanlış yazılmış satır.
type Hata struct {
	Satir int
	Kod   string
	// Onceki yalnız KodTekrar'da: aynı satırın ilk geçtiği satır.
	Onceki int
}

func (h Hata) Error() string {
	switch h.Kod {
	case KodBagimlilikBicim:
		return fmt.Sprintf("%d. satır '%s <depo>#<no>' biçiminde değil", h.Satir, OnekBagimlilik)
	case KodRolBicim:
		return fmt.Sprintf("%d. satır '%s [~]<rol>|<gruplar>[|<açıklama>]' biçiminde değil", h.Satir, OnekRol)
	case KodAyarBicim:
		return fmt.Sprintf("%d. satır '%s <uygulama>.<AD>' biçiminde değil", h.Satir, OnekAyar)
	case KodOnekYazimi:
		return fmt.Sprintf("%d. satırda yayın satırı öneki yanlış yazılmış", h.Satir)
	case KodTekrar:
		return fmt.Sprintf("%d. satır %d. satırın tekrarı", h.Satir, h.Onceki)
	}
	return fmt.Sprintf("%d. satır: %s", h.Satir, h.Kod)
}

// Sonuc: bir gövdenin yayın satırları, gövdedeki sırayla.
type Sonuc struct {
	Bagimliliklar []Bagimlilik
	Roller        []KeycloakRolu
	Ayarlar       []Ayar
	Hatalar       []Hata
	satirlar      []string
}

// Gecerli: gövdede yanlış yazılmış satır yok.
func (s Sonuc) Gecerli() bool { return len(s.Hatalar) == 0 }

// Satirlar e-skylab iş akışının sonuç biçimidir (gövde sırasıyla): "bagimlilik <depo>#<no>",
// "rol [~]<rol>|<gruplar>[|<açıklama>]", "ayar <uygulama>.<AD>", "hata <satır> <kod>".
func (s Sonuc) Satirlar() []string { return append([]string(nil), s.satirlar...) }

var (
	reBag  = regexp.MustCompile(`^(?:skylab-kulubu/)?(([a-z0-9][a-z0-9._-]*)#([1-9][0-9]{0,8}))$`)
	reRol  = regexp.MustCompile("^(~?)([a-z][a-z0-9_-]*(?::[a-z0-9_*-]+)*)[|]([A-Za-z0-9_-]+(?: [A-Za-z0-9_-]+)*)(?:([|])([^'`|[:cntrl:]]+))?$")
	reAyar = regexp.MustCompile(`^([a-z0-9][a-z0-9-]*)[.]([A-Z][A-Z0-9_]*)$`)
	reOnek = regexp.MustCompile(`^(bagimlilik(lar)?|keycloak[ _-]*rol(u|leri)?|ayar(lar)?)[\t\n\v\f\r ]*:`)

	turkce = strings.NewReplacer("Ğ", "g", "ğ", "g", "İ", "i", "I", "i", "ı", "i", "Ş", "s", "ş", "s",
		"Ç", "c", "ç", "c", "Ö", "o", "ö", "o", "Ü", "u", "ü", "u")
)

// bosluk: C yerelinin [:space:] sınıfı (iş akışı LC_ALL=C ile koşar).
const bosluk = " \t\n\v\f\r"

// asciiKucuk yalnız ASCII büyük harfleri küçültür (iş akışının nocasematch'i C yerelinde böyledir).
func asciiKucuk(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// cozum: önekle başlayan bir satırın çözümü. Geçerliyse sonuc sonuç satırıdır ve ekle alanları doldurur;
// değilse kod hata kodudur.
type cozum struct {
	sonuc string
	kod   string
	ekle  func(s *Sonuc, no int)
}

// coz önekle başlayan satırı çözer; satır öneklerden biriyle başlamıyorsa false döner.
func coz(t string) (cozum, bool) {
	switch {
	case strings.HasPrefix(t, OnekBagimlilik):
		m := reBag.FindStringSubmatch(strings.TrimLeft(strings.TrimPrefix(t, OnekBagimlilik), bosluk))
		if m == nil {
			return cozum{kod: KodBagimlilikBicim}, true
		}
		n, err := strconv.Atoi(m[3])
		if err != nil {
			return cozum{kod: KodBagimlilikBicim}, true
		}
		return cozum{sonuc: "bagimlilik " + m[1], ekle: func(s *Sonuc, no int) {
			s.Bagimliliklar = append(s.Bagimliliklar, Bagimlilik{Depo: m[2], No: n, Satir: no})
		}}, true
	case strings.HasPrefix(t, OnekRol):
		v := strings.TrimLeft(strings.TrimPrefix(t, OnekRol), bosluk)
		m := reRol.FindStringSubmatch(v)
		if m == nil {
			return cozum{kod: KodRolBicim}, true
		}
		return cozum{sonuc: "rol " + v, ekle: func(s *Sonuc, no int) {
			s.Roller = append(s.Roller, KeycloakRolu{
				Rol: m[2], Gruplar: strings.Split(m[3], " "), Aciklama: m[5], AciklamaVar: m[4] != "",
				Yumusak: m[1] == "~", Satir: no,
			})
		}}, true
	case strings.HasPrefix(t, OnekAyar):
		v := strings.TrimLeft(strings.TrimPrefix(t, OnekAyar), bosluk)
		m := reAyar.FindStringSubmatch(v)
		if m == nil {
			return cozum{kod: KodAyarBicim}, true
		}
		return cozum{sonuc: "ayar " + v, ekle: func(s *Sonuc, no int) {
			s.Ayarlar = append(s.Ayarlar, Ayar{Uygulama: m[1], Ad: m[2], Satir: no})
		}}, true
	}
	return cozum{}, false
}

// Ayristir gövdeyi satır satır okur. Hata döndürmez: yanlış satırlar Sonuc.Hatalar'dadır, karar çağıranındır.
func Ayristir(govde string) Sonuc {
	var s Sonuc
	goruldu := map[string]int{}
	hata := func(no int, kod string, onceki int) {
		s.Hatalar = append(s.Hatalar, Hata{Satir: no, Kod: kod, Onceki: onceki})
		s.satirlar = append(s.satirlar, fmt.Sprintf("hata %d %s", no, kod))
	}
	// kayit sonuç satırını yazar; tekrar ise hata yazar ve false döner.
	kayit := func(no int, satir string) bool {
		if ilk, vardi := goruldu[satir]; vardi {
			hata(no, KodTekrar, ilk)
			return false
		}
		goruldu[satir] = no
		s.satirlar = append(s.satirlar, satir)
		return true
	}
	if govde == "" {
		return s
	}
	kod, yorum := "", false
	for i, satir := range strings.Split(strings.TrimSuffix(govde, "\n"), "\n") {
		no := i + 1
		t := strings.Trim(strings.TrimSuffix(satir, "\r"), bosluk)
		if yorum {
			if strings.Contains(t, "-->") {
				yorum = false
			}
			continue
		}
		if kod != "" {
			if strings.HasPrefix(t, kod) {
				kod = ""
			}
			continue
		}
		switch {
		case strings.HasPrefix(t, "```"):
			kod = "```"
			continue
		case strings.HasPrefix(t, "~~~"):
			kod = "~~~"
			continue
		case strings.HasPrefix(t, "<!--"):
			yorum = !strings.Contains(t[4:], "-->")
			continue
		}
		if c, ok := coz(t); ok {
			if c.kod != "" {
				hata(no, c.kod, 0)
			} else if kayit(no, c.sonuc) {
				c.ekle(&s, no)
			}
			continue
		}
		// Liste imi ya da kalın yazıyla yazılmış, yoksa geçerli satır: toplu yayın okumaz, hata.
		d := t
		for _, im := range []string{"- ", "* ", "+ ", "> "} {
			if strings.HasPrefix(d, im) {
				d = strings.TrimLeft(d[len(im):], bosluk)
				break
			}
		}
		d = strings.ReplaceAll(d, "**", "")
		if d != t {
			if c, ok := coz(d); ok && c.kod == "" {
				hata(no, KodOnekYazimi, 0)
				continue
			}
		}
		if reOnek.MatchString(asciiKucuk(turkce.Replace(t))) {
			hata(no, KodOnekYazimi, 0)
		}
	}
	return s
}

// Tanim, Keycloak rol kapısının production'daki dosyada aradığı metindir: açıklama verilmişse tanımın tamamı
// ('rol|gruplar|açıklama'), verilmemişse açıklamasız önek ('rol|gruplar|). Bugünkü sihirbazın KC_ROL'üyle aynı.
func (r KeycloakRolu) Tanim() string {
	t := "'" + r.Rol + "|" + strings.Join(r.Gruplar, " ") + "|"
	if r.AciklamaVar {
		t += r.Aciklama + "'"
	}
	return t
}
