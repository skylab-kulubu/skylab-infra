// Package prsatir PR gövdesindeki yayın satırlarını ayrıştırır (ADR 0105 TR-6, CI-3).
//
// Satırlar:
//
//	Bağımlılık: <depo>#<no>                    bu PR, <depo>#<no> yayında olmadan çıkmaz (her biri ayrı satır)
//	Keycloak rolü: [~]<rol>|<gruplar>[|<açıklama>]  rol tanımı Keycloak production'da olmalı; ~ yumuşak (uyarı)
//	Ayar: <uygulama>.<AD>                      ortam satırı platform deposunda istenen durumda olmalı
//
// Dilbilgisi e-skylab'ın ortak iş akışı pr-yayin-satirlari.yml ile birebir aynıdır; testdata/ortak altındaki
// fikstürler oradan alınmıştır ve iki uygulama aynı sonuç satırlarını üretir. Baştaki ve sondaki boşluklar
// atılır; satır tam olarak öneklerden biriyle başlamıyorsa serbesttir. Önekin yanlış yazılmış hali (Türkçe
// harfler ve ASCII büyük harf katlanınca önek, ardından iki nokta) hatadır. Kod bloğu (``` ya da ~~~) ve
// HTML yorumu içindeki satırlar sayılmaz. Aynı sonuç satırı iki kez yazılırsa ikincisi hatadır.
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

// Bagimlilik: bu PR'ın yayına girmeden önce yayında (aynı trende önce ya da canlıda) olması gereken PR.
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
	reBag  = regexp.MustCompile(`^([a-z0-9][a-z0-9._-]*)#([1-9][0-9]*)$`)
	reRol  = regexp.MustCompile("^(~?)([a-z][a-z0-9_-]*(?::[a-z0-9_*-]+)*)[|]([A-Za-z0-9_-]+(?: [A-Za-z0-9_-]+)*)(?:([|])([^'`|]+))?$")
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
		switch {
		case strings.HasPrefix(t, OnekBagimlilik):
			v := strings.TrimLeft(strings.TrimPrefix(t, OnekBagimlilik), bosluk)
			m := reBag.FindStringSubmatch(v)
			if m == nil {
				hata(no, KodBagimlilikBicim, 0)
				continue
			}
			n, err := strconv.Atoi(m[2])
			if err != nil {
				hata(no, KodBagimlilikBicim, 0)
				continue
			}
			if kayit(no, "bagimlilik "+v) {
				s.Bagimliliklar = append(s.Bagimliliklar, Bagimlilik{Depo: m[1], No: n, Satir: no})
			}
		case strings.HasPrefix(t, OnekRol):
			v := strings.TrimLeft(strings.TrimPrefix(t, OnekRol), bosluk)
			m := reRol.FindStringSubmatch(v)
			if m == nil {
				hata(no, KodRolBicim, 0)
				continue
			}
			if kayit(no, "rol "+v) {
				s.Roller = append(s.Roller, KeycloakRolu{
					Rol: m[2], Gruplar: strings.Split(m[3], " "), Aciklama: m[5], AciklamaVar: m[4] != "",
					Yumusak: m[1] == "~", Satir: no,
				})
			}
		case strings.HasPrefix(t, OnekAyar):
			v := strings.TrimLeft(strings.TrimPrefix(t, OnekAyar), bosluk)
			m := reAyar.FindStringSubmatch(v)
			if m == nil {
				hata(no, KodAyarBicim, 0)
				continue
			}
			if kayit(no, "ayar "+v) {
				s.Ayarlar = append(s.Ayarlar, Ayar{Uygulama: m[1], Ad: m[2], Satir: no})
			}
		default:
			if reOnek.MatchString(asciiKucuk(turkce.Replace(t))) {
				hata(no, KodOnekYazimi, 0)
			}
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
