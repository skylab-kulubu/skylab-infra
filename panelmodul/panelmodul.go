// Package panelmodul, yönetim panelinin çalışma anında yüklediği modüllerin barındırma tanımını ve kaydını tutar.
//
// Bir ortamın dizininde üç dosya vardır:
//
//	surumler.json            barındırılan sürümler (imaj özeti ve giriş dosyasının özeti)
//	modules.<ortam>.json     core'un okuduğu kayıt: her modülün yüklenen tek sürümü
//	compose.yml              bu ikisinden üretilen servisler ve kenar kuralları; elle düzenlenmez
//
// Kayıtta ancak barındırılan bir sürüm durabilir. Terfi yeni sürümü ekler ve kayıttaki sürümü önceki sürüm olarak
// barındırmaya devam eder; geri alma kaydı o sürüme çevirir, yeni imaj istemez.
package panelmodul

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"text/template"
)

// Ortam bir panel adresidir.
type Ortam struct {
	Ad string
	// Alan panelin alan adı.
	Alan string
}

// Yalnız sandbox tanımlıdır.
var ortamlar = []Ortam{{Ad: "sandbox", Alan: "sandbox-admin.yildizskylab.com"}}

// imajlar tanınan modüllerin imaj adlarıdır.
var imajlar = map[string]string{"notify": "ghcr.io/skylab-kulubu/skynotify-panel-modul"}

// OrtamBul adı verilen ortamı döner.
func OrtamBul(ad string) (Ortam, error) {
	for _, o := range ortamlar {
		if o.Ad == ad {
			return o, nil
		}
	}
	return Ortam{}, fmt.Errorf("tanımlı ortam değil: %q", ad)
}

// Satir kaydın bir satırıdır; modülün imajındaki /modul.json ile aynı biçim.
type Satir struct {
	ID        string `json:"id"`
	Version   string `json:"version"`
	Entry     string `json:"entry"`
	Integrity string `json:"integrity"`
}

// Kayit core'un okuduğu dosyadır.
type Kayit struct {
	Modules []Satir `json:"modules"`
}

// Surum barındırılan bir modül sürümüdür.
type Surum struct {
	Satir
	// Ozet yayımlanan imajın özeti (sha256:…).
	Ozet string `json:"digest"`
}

// Imaj sürümün özetle sabit imaj adresidir.
func (s Surum) Imaj() string { return imajlar[s.ID] + "@" + s.Ozet }

// Durum bir ortamın istenen durumudur. Surumler yeniden eskiye sıralıdır.
type Durum struct {
	Ortam    Ortam
	Kayit    Kayit
	Surumler []Surum
}

// Kaydın desenleri tek yerde, şemada durur.
//
//go:embed modules.schema.json
var semaHam []byte

//go:embed compose.tmpl
var composeHam string

var (
	semaDesenleri = desenleriOku()
	reOzet        = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	composeKalibi = template.Must(template.New("compose").Parse(composeHam))
)

func desenleriOku() map[string]*regexp.Regexp {
	var s struct {
		Defs struct {
			Satir struct {
				Properties map[string]struct{ Pattern string }
			}
		} `json:"$defs"`
	}
	if err := json.Unmarshal(semaHam, &s); err != nil {
		panic(err)
	}
	d := map[string]*regexp.Regexp{}
	for ad, p := range s.Defs.Satir.Properties {
		d[ad] = regexp.MustCompile(p.Pattern)
	}
	return d
}

func (s Satir) denetle() error {
	for _, a := range []struct{ ad, deger string }{
		{"id", s.ID}, {"version", s.Version}, {"entry", s.Entry}, {"integrity", s.Integrity},
	} {
		if d := semaDesenleri[a.ad]; d == nil || !d.MatchString(a.deger) {
			return fmt.Errorf("%s şemaya uymuyor: %q", a.ad, a.deger)
		}
	}
	if s.Entry != "/_mf/"+s.ID+"/"+s.Version+"/remoteEntry.js" {
		return fmt.Errorf("entry kendi id ve sürümünün yolu değil: %q", s.Entry)
	}
	if imajlar[s.ID] == "" {
		return fmt.Errorf("tanınmayan modül: %q", s.ID)
	}
	return nil
}

// Denetle durumun kurallarını denetler.
func (d Durum) Denetle() error {
	gorulen := map[string]Surum{}
	for _, s := range d.Surumler {
		if err := s.denetle(); err != nil {
			return fmt.Errorf("surumler.json: %w", err)
		}
		if !reOzet.MatchString(s.Ozet) {
			return fmt.Errorf("surumler.json: digest sha256 özeti değil: %q", s.Ozet)
		}
		if _, var_ := gorulen[s.Entry]; var_ {
			return fmt.Errorf("surumler.json: sürüm iki kez: %s", s.Entry)
		}
		gorulen[s.Entry] = s
	}
	modul := map[string]bool{}
	for _, s := range d.Kayit.Modules {
		if err := s.denetle(); err != nil {
			return fmt.Errorf("kayıt: %w", err)
		}
		if modul[s.ID] {
			return fmt.Errorf("kayıt: %s iki kez; core ikisini de atar", s.ID)
		}
		modul[s.ID] = true
		if b, var_ := gorulen[s.Entry]; !var_ || b.Satir != s {
			return fmt.Errorf("kayıt: %s barındırılan bir sürüm değil (surumler.json)", s.Entry)
		}
	}
	return nil
}

func (d Durum) kayittaki(id string) (Satir, bool) {
	i := slices.IndexFunc(d.Kayit.Modules, func(s Satir) bool { return s.ID == id })
	if i < 0 {
		return Satir{}, false
	}
	return d.Kayit.Modules[i], true
}

// kaydet modülün kayıttaki satırını değiştirir ya da ekler.
func (d *Durum) kaydet(s Satir) {
	m := slices.DeleteFunc(slices.Clone(d.Kayit.Modules), func(x Satir) bool { return x.ID == s.ID })
	d.Kayit.Modules = append(m, s)
}

// Terfi yeni sürümü barındırır ve kaydeder. Önceki sürüm olarak yalnız o an kayıttaki sürüm kalır, öbürleri çıkar:
// geri alma hiç yüklenmemiş bir sürüme dönemez. Kayıt boşsa önceki sürüm yoktur.
func (d *Durum) Terfi(yeni Surum) error {
	onceki, var_ := d.kayittaki(yeni.ID)
	if var_ && onceki.Version == yeni.Version {
		return errors.New("bu sürüm zaten kayıtta: " + yeni.Version)
	}
	kalan := []Surum{yeni}
	for _, s := range d.Surumler {
		if s.ID != yeni.ID {
			kalan = append(kalan, s)
			continue
		}
		if s.Version == yeni.Version {
			if s != yeni {
				return errors.New("barındırılan aynı sürümün özetleri farklı: " + s.Version)
			}
			continue
		}
		if var_ && s.Version == onceki.Version {
			kalan = append(kalan, s)
		}
	}
	d.Surumler = kalan
	d.kaydet(yeni.Satir)
	return d.Denetle()
}

// Geri modülün kaydını barındırılan öbür sürüme çevirir. Barındırılanlara dokunmaz.
func (d *Durum) Geri(id string) error {
	simdiki, var_ := d.kayittaki(id)
	if !var_ {
		return errors.New("modül kayıtta değil: " + id)
	}
	i := slices.IndexFunc(d.Surumler, func(s Surum) bool { return s.ID == id && s.Version == simdiki.Version })
	for _, s := range d.Surumler[i+1:] {
		if s.ID == id {
			d.kaydet(s.Satir)
			return d.Denetle()
		}
	}
	return fmt.Errorf("%s modülünün geri dönülecek önceki kaydı yok; modülü kaldırmak için kapat", id)
}

// Kapat modülü kayıttan çıkarır; panel onu artık yüklemez.
func (d *Durum) Kapat(id string) error {
	if _, var_ := d.kayittaki(id); !var_ {
		return errors.New("modül kayıtta değil: " + id)
	}
	d.Kayit.Modules = slices.DeleteFunc(slices.Clone(d.Kayit.Modules), func(s Satir) bool { return s.ID == id })
	return d.Denetle()
}

// Compose durumun servislerini ve kenar kurallarını üretir.
func (d Durum) Compose() ([]byte, error) {
	if err := d.Denetle(); err != nil {
		return nil, err
	}
	kayit, err := json.Marshal(d.Kayit)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	err = composeKalibi.Execute(&b, struct {
		Durum
		KayitJSON string
	}{d, string(kayit)})
	return b.Bytes(), err
}

// AyristirSatir imajın /modul.json dosyasını okur.
func AyristirSatir(ham []byte) (Satir, error) {
	var s Satir
	if err := kesinOku(ham, &s); err != nil {
		return s, err
	}
	return s, s.denetle()
}

// kesinOku tanınmayan alanı ve belgeden sonra gelen fazlalığı kabul etmez.
func kesinOku(ham []byte, v any) error {
	c := json.NewDecoder(bytes.NewReader(ham))
	c.DisallowUnknownFields()
	if err := c.Decode(v); err != nil {
		return err
	}
	if _, err := c.Token(); !errors.Is(err, io.EOF) {
		return errors.New("JSON belgesinden sonra fazlalık var")
	}
	return nil
}

func (d Durum) kayitAdi() string { return "modules." + d.Ortam.Ad + ".json" }

// Oku ortamın durumunu kok/<ortam> dizininden okur ve denetler.
func Oku(kok string, o Ortam) (Durum, error) {
	d := Durum{Ortam: o}
	for _, x := range []struct {
		ad string
		v  any
	}{{d.kayitAdi(), &d.Kayit}, {"surumler.json", &d.Surumler}} {
		ham, err := os.ReadFile(filepath.Join(kok, o.Ad, x.ad))
		if err != nil {
			return d, err
		}
		if err := kesinOku(ham, x.v); err != nil {
			return d, fmt.Errorf("%s: %w", x.ad, err)
		}
	}
	if d.Kayit.Modules == nil {
		return d, errors.New(d.kayitAdi() + ": modules yok")
	}
	return d, d.Denetle()
}

// ComposeGuncel yazılı compose.yml'nin durumdan üretilenle aynı olduğunu denetler.
func (d Durum) ComposeGuncel(kok string) error {
	istenen, err := d.Compose()
	if err != nil {
		return err
	}
	yazili, err := os.ReadFile(filepath.Join(kok, d.Ortam.Ad, "compose.yml"))
	if err != nil {
		return err
	}
	if !bytes.Equal(istenen, yazili) {
		return errors.New("compose.yml güncel değil; elle düzenlenmez, üret: go run ./panelmodul/cmd/panel-modul uret")
	}
	return nil
}

// Yaz üç dosyayı da yazar.
func (d Durum) Yaz(kok string) error {
	compose, err := d.Compose()
	if err != nil {
		return err
	}
	kayit, err := duzenli(d.Kayit)
	if err != nil {
		return err
	}
	surumler, err := duzenli(d.Surumler)
	if err != nil {
		return err
	}
	for ad, ham := range map[string][]byte{d.kayitAdi(): kayit, "surumler.json": surumler, "compose.yml": compose} {
		if err := os.WriteFile(filepath.Join(kok, d.Ortam.Ad, ad), ham, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func duzenli(v any) ([]byte, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	return append(b, '\n'), err
}
