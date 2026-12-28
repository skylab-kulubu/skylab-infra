package urun

import "regexp"

// Duzen göç dosyalarının adlarıdır. Ortak göç denetimi (e-skylab goc-denetimi.yml) aynı düzenleri Motor adıyla tanır.
type Duzen struct {
	Motor string
	// Dogrulama doğrulama dosyasının göç dizinindeki adıdır.
	Dogrulama string

	surum, ileri, geri, dogrulama *regexp.Regexp
}

var (
	golangMigrate = &Duzen{Motor: "golang-migrate", Dogrulama: "<sürüm>.verify.sql",
		surum:     regexp.MustCompile(`^[0-9]{14}$`),
		ileri:     regexp.MustCompile(`^([0-9]{14})_[a-z0-9_]+\.up\.sql$`),
		geri:      regexp.MustCompile(`^([0-9]{14})_[a-z0-9_]+\.down\.sql$`),
		dogrulama: regexp.MustCompile(`^([0-9]{14})\.verify\.sql$`)}
	// numaraliAd'da geri göç yoktur, doğrulama dosyaları ayrı klasördedir.
	numaraliAd = &Duzen{Motor: "account-center", Dogrulama: "verify/<sürüm>.verify.sql",
		surum:     regexp.MustCompile(`^[0-9]{4}$`),
		ileri:     regexp.MustCompile(`^([0-9]{4})_[a-z0-9_]+\.sql$`),
		dogrulama: regexp.MustCompile(`^verify/([0-9]{4})\.verify\.sql$`)}
)

// Tur göç dizinindeki bir dosyanın türüdür.
type Tur int

const (
	Taninmayan Tur = iota
	Ileri
	Geri
	Dogrulama
)

// Coz göç dizinindeki bir dosyanın türünü ve sürümünü adından okur.
func (d *Duzen) Coz(ad string) (Tur, string) {
	for t, r := range map[Tur]*regexp.Regexp{Ileri: d.ileri, Geri: d.geri, Dogrulama: d.dogrulama} {
		if r == nil {
			continue
		}
		if m := r.FindStringSubmatch(ad); m != nil {
			return t, m[1]
		}
	}
	return Taninmayan, ""
}

// SurumMu s'nin bu düzende bir göç sürümü olduğunu söyler: başka bir ürünün sürümü geçmez.
func (d *Duzen) SurumMu(s string) bool { return d.surum.MatchString(s) }
