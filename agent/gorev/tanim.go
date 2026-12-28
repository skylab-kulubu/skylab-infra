// Package gorev, onaylı tek seferlik görevdir: platform deposunda gorevler/<ad>/ altında duran, etkileşimsiz ve bir kez
// koşan iş. İki kipi vardır:
//
//   - teshis: tek bir salt okur SQL sorgusu (sorgu.sql). Ajan onu production Postgres'inde koşar (veritabani.Teshis).
//   - betik: bir kabuk betiği (betik.sh). Ajan onu root olmayan, geçici bir systemd biriminde koşar; sırları systemd'nin
//     LoadCredential'ıyla alır.
//
// Görevin ne yazabileceği tanımında sayılıdır (Cikti): sayılar ve önceden yazılmış sınıf adları. Bir betik ya da sorgu
// yanlışlıkla kişi, adres ya da sır basarsa görev düşer ve basılan hiçbir yere yazılmaz.
//
// Tanımı iki taraf aynı kodla okur: onaydan önce iş akışı (toplu/cmd/gorev-plan), onaydan sonra sunucudaki ajan.
package gorev

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
)

// Dizin görevlerin platform deposundaki yeridir.
const Dizin = "gorevler"

// Kip görevin ne koştuğudur.
type Kip string

const (
	Teshis Kip = "teshis"
	Betik  Kip = "betik"
)

// Dosya kipin koştuğu dosyadır.
func (k Kip) Dosya() string {
	return map[Kip]string{Teshis: "sorgu.sql", Betik: "betik.sh"}[k]
}

const (
	tanimDosyasi = "gorev.json"
	enBuyukDosya = 64 << 10
	// EnUzunSure bir betiğin en uzun süresidir (dakika). Ortak yayın kilidi bu süre boyunca tutulur.
	EnUzunSure    = 30
	enCokCikti    = 20
	enCokSir      = 5
	enUzunAnlatim = 500
)

// Cikti görevin yazabileceği bir değerdir. Sinif boşsa değer bir sayıdır, değilse listedeki adlardan biridir.
type Cikti struct {
	Ad    string   `json:"ad"`
	Sinif []string `json:"sinif,omitempty"`
}

// Deger görevin yazdığı bir çıktıdır.
type Deger struct{ Ad, Deger string }

// Tanim gorev.json'dur.
type Tanim struct {
	Surum int `json:"surum"`
	// Aciklama onaylayıcıya gösterilir: ne yapar, neden, geri alınabilir mi.
	Aciklama string `json:"aciklama"`
	Kip      Kip    `json:"kip"`
	// Veritabani teşhis sorgusunun koştuğu production veritabanı.
	Veritabani string `json:"veritabani,omitempty"`
	// Sirlar betiğin istediği sırların adları. Betik her birini $CREDENTIALS_DIRECTORY/<ad> dosyasından okur; ajan onları
	// OpenBao'da yalnız görevlere ayrılmış yoldan alır.
	Sirlar []string `json:"sirlar,omitempty"`
	// SureDk betiğin süre sınırı (dakika).
	SureDk int     `json:"sure_dk,omitempty"`
	Cikti  []Cikti `json:"cikti"`

	// Ad görevin dizininin adı, Metin koşacağı dosyanın içeriği, Ozet iki dosyanın birlikte özetidir.
	Ad    string `json:"-"`
	Metin string `json:"-"`
	Ozet  string `json:"-"`
}

var (
	reVeritabani = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	reAd         = regexp.MustCompile(`^[a-z][a-z0-9-]{0,23}$`)
	// Dokuz haneden uzun sayı yok: telefon ve kimlik numarası sayı diye geçemez.
	reSayi = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})$`)
	// Teşhis sorgusu yalnız okuma yetkisi olan bir rolle koşar. reYasakSorgu o rolün önleyemedikleridir: oturum ayarını (rolü)
	// değiştiren işlev, metin olarak verilen ikinci bir sorguyu koşan işlevler, parola özeti ya da bağlantı bilgisi tutan
	// sistem tabloları, bu adları kaçış dizisiyle yazma.
	reYasakSorgu = regexp.MustCompile(`(?i)set_config|_to_xml|ts_stat|ts_rewrite|pg_authid|pg_shadow|pg_subscription|pg_user_mapping|u&["']`)
)

// Oku görevin tanımını kok (gorevler dizini) altından okur ve bütün kurallarını denetler.
func Oku(kok, ad string) (Tanim, error) {
	t, err := oku(kok, ad)
	if err != nil {
		return Tanim{}, fmt.Errorf("görev tanımı: %w", err)
	}
	return t, nil
}

func oku(kok, ad string) (Tanim, error) {
	if !plan.GorevAdi(ad) {
		return Tanim{}, errors.New("ad biçimsiz")
	}
	dizin := filepath.Join(kok, ad)
	ham, err := dosya(dizin, tanimDosyasi)
	if err != nil {
		return Tanim{}, err
	}
	if err := plan.KatiAnahtarlar(ham); err != nil {
		return Tanim{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(ham))
	dec.DisallowUnknownFields()
	var t Tanim
	if err := dec.Decode(&t); err != nil {
		return Tanim{}, errors.New(tanimDosyasi + " çözülemedi (bilinmeyen alan ya da biçim)")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Tanim{}, errors.New(tanimDosyasi + " içinde nesneden sonra fazladan veri")
	}
	if err := t.denetle(); err != nil {
		return Tanim{}, err
	}
	metin, err := dosya(dizin, t.Kip.Dosya())
	if err != nil {
		return Tanim{}, err
	}
	es, err := os.ReadDir(dizin)
	if err != nil {
		return Tanim{}, err
	}
	if len(es) != 2 {
		return Tanim{}, fmt.Errorf("dizinde yalnız %s ve %s olur", tanimDosyasi, t.Kip.Dosya())
	}
	if t.Kip == Teshis && reYasakSorgu.Match(metin) {
		return Tanim{}, errors.New("teşhis sorgusu yasak bir işlev ya da parola tutan bir sistem tablosu kullanıyor")
	}
	t.Ad, t.Metin = ad, string(metin)
	h := sha256.New()
	for _, b := range [][]byte{ham, metin} {
		o := sha256.Sum256(b)
		h.Write(o[:])
	}
	t.Ozet = hex.EncodeToString(h.Sum(nil))
	return t, nil
}

// dosya görevin bir dosyasını okur: düz dosya, boş değil, sınırdan küçük, görünmeyen karakter taşımıyor (onaylayıcı metni
// olduğu gibi görmeli; yön değiştiren karakterler satırı başka gösterebilir).
func dosya(dizin, ad string) ([]byte, error) {
	yol := filepath.Join(dizin, ad)
	fi, err := os.Lstat(yol)
	if err != nil {
		return nil, fmt.Errorf("%s yok ya da okunamadı", ad)
	}
	if !fi.Mode().IsRegular() || fi.Size() > enBuyukDosya {
		return nil, fmt.Errorf("%s düz dosya değil ya da çok büyük", ad)
	}
	b, err := os.ReadFile(yol)
	if err != nil {
		return nil, fmt.Errorf("%s okunamadı", ad)
	}
	if len(bytes.TrimSpace(b)) == 0 || !utf8.Valid(b) || bytes.ContainsFunc(b, gorunmeyen) {
		return nil, fmt.Errorf("%s boş ya da düz metin değil", ad)
	}
	return b, nil
}

func gorunmeyen(r rune) bool { return r != '\n' && r != '\t' && !unicode.IsPrint(r) }

func (t Tanim) denetle() error {
	if t.Surum != 1 {
		return errors.New("sürüm 1 değil")
	}
	if strings.TrimSpace(t.Aciklama) == "" || utf8.RuneCountInString(t.Aciklama) > enUzunAnlatim || strings.ContainsFunc(t.Aciklama, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return fmt.Errorf("açıklama tek satır ve en çok %d karakter olmalı", enUzunAnlatim)
	}
	switch t.Kip {
	case Teshis:
		if !reVeritabani.MatchString(t.Veritabani) || len(t.Sirlar) > 0 || t.SureDk != 0 {
			return errors.New("teşhis yalnız veritabanı adı alır; sır ve süre almaz")
		}
	case Betik:
		if t.Veritabani != "" || t.SureDk < 1 || t.SureDk > EnUzunSure {
			return fmt.Errorf("betik veritabanı adı almaz; süresi 1–%d dakikadır", EnUzunSure)
		}
	default:
		return errors.New("kip teshis ya da betik olmalı")
	}
	if len(t.Sirlar) > enCokSir || !adlar(t.Sirlar) {
		return fmt.Errorf("sırlar en çok %d, adları küçük harfli ve tekil olmalı", enCokSir)
	}
	var l []string
	for _, c := range t.Cikti {
		l = append(l, c.Ad)
		if len(c.Sinif) > enCokCikti || !adlar(c.Sinif) || c.Sinif != nil && len(c.Sinif) == 0 {
			return errors.New("çıktının sınıfları küçük harfli ve tekil adlar olmalı")
		}
	}
	if len(l) == 0 || len(l) > enCokCikti || !adlar(l) {
		return fmt.Errorf("1–%d çıktı olmalı, adları küçük harfli ve tekil", enCokCikti)
	}
	return nil
}

func adlar(l []string) bool {
	gorulen := map[string]bool{}
	for _, x := range l {
		if !reAd.MatchString(x) || gorulen[x] {
			return false
		}
		gorulen[x] = true
	}
	return true
}

// ErrCikti görevin çıktısı tanımında saydığından farklı.
var ErrCikti = errors.New("çıktı tanımdakine uymuyor")

// Degerler çıktı satırlarını ("<ad> <değer>") tanımla karşılaştırır. Geçerli değerler her durumda döner; tanınmayan bir
// satır, ikinci kez yazılan ya da hiç yazılmayan bir çıktı ErrCikti'dir.
func (t Tanim) Degerler(satirlar []string) (l []Deger, err error) {
	gelen := map[string]string{}
	for _, s := range satirlar {
		if strings.TrimSpace(s) == "" {
			continue
		}
		ad, deger, _ := strings.Cut(s, " ")
		i := slices.IndexFunc(t.Cikti, func(c Cikti) bool { return c.Ad == ad })
		_, ikinci := gelen[ad]
		if i < 0 || ikinci || !t.Cikti[i].uygun(deger) {
			err = ErrCikti
			continue
		}
		gelen[ad] = deger
	}
	for _, c := range t.Cikti {
		if d, var_ := gelen[c.Ad]; var_ {
			l = append(l, Deger{c.Ad, d})
		} else {
			err = ErrCikti
		}
	}
	return l, err
}

func (c Cikti) uygun(deger string) bool {
	if len(c.Sinif) == 0 {
		return reSayi.MatchString(deger)
	}
	return slices.Contains(c.Sinif, deger)
}
