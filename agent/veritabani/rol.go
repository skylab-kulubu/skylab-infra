package veritabani

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

// rolDenetimi ayrılmış rollerin tek denetimidir; ayrım, geri dönüş ve prova da aynı dosyayı koşar (rol/). Geçiş sihirbazı
// aynı özetli kopyayı kullanır: dosya değişirse sihirbazdaki özet de değişir.
//
//go:embed rol/denetim.sql
var rolDenetimi string

// RolSapmasi: veritabanının rolleri ayrılmış düzende değil. Beklemekle geçmez; ürün yayınlanmaz.
type RolSapmasi struct {
	neden string
	// Sapmalar tutmayan kuralların adları ve sayılarıdır ("iliski-sahibi 2").
	Sapmalar []string
}

func (s *RolSapmasi) Error() string {
	return "Postgres: veritabanı rolleri ayrılmış düzende değil: " + strings.Join(append([]string{s.neden}, s.Sapmalar...), ", ")
}

// Kisa rapora giden metindir: neden ve en çok üç sapma.
func (s *RolSapmasi) Kisa() string {
	l := append([]string{s.neden}, s.Sapmalar[:min(3, len(s.Sapmalar))]...)
	m := strings.Join(l, ", ")
	if n := len(s.Sapmalar) - 3; n > 0 {
		m += fmt.Sprintf(" ve %d sapma daha", n)
	}
	return m
}

// RolDenetimi uygulama rollerinin yalnız okuyup yazdığını, her şeyin girişi kapalı sahip rolüne ait olduğunu ve
// uygulamanın işini yapabildiğini denetler. Sapmada *RolSapmasi döner; öbür hatalarda denetim koşamamıştır.
//
// Dosya boş ya da yarım kalmışsa hata vermeden biter: bu yüzden başarı, son satırının koyduğu işarettir.
func (i *Istemci) RolDenetimi(ctx context.Context, v politika.Veritabani) error {
	if err := v.RolHatasi(); err != nil {
		return &RolSapmasi{neden: err.Error()}
	}
	s, err := tek(i.oku(ctx, v.Ad, `SET LOCAL statement_timeout = '10s';
SET LOCAL lc_messages = 'C';
SET LOCAL search_path = pg_catalog;
SET LOCAL dbrol.r = `+dize(v.UygulamaRolu)+`;
SET LOCAL dbrol.gt = `+dize(v.GocTablosu)+`;
`+rolDenetimi+`SELECT CASE WHEN current_setting('dbrol.denetim_tam', true) = 'evet' THEN 'evet' ELSE 'eksik' END`))
	var h pgHatasi
	switch {
	case errors.As(err, &h) && h.kod == durKodu && h.metin != "":
		return sapma(h.metin)
	case sorgununHatasi(err):
		return &RolSapmasi{neden: "denetim sorgusu bozuk " + h.kod}
	case err != nil:
		return err
	case s != "evet":
		return &RolSapmasi{neden: "denetim sonuna dek koşmadı"}
	}
	return nil
}

// durKodu RAISE EXCEPTION'ın hata kodudur. Ajanın kendi SQL'inin DUR_ iletileri kapalı bir kümedir ve yalnız kural adı ile
// sayı taşır; başka bir iletinin metni günlüğe alınmaz.
const durKodu = "P0001"

var reDur = regexp.MustCompile(`^(DUR_[A-Z_]{3,30}):((?: [a-z-]+=[0-9]+)*)`)

func sapma(metin string) *RolSapmasi {
	m := reDur.FindStringSubmatch(metin)
	switch m[1] {
	case "DUR_ROLLER":
		return &RolSapmasi{neden: "dört rolden biri yok"}
	case "DUR_GOC_TABLOSU":
		return &RolSapmasi{neden: "göç kayıt tablosu yok"}
	}
	s := &RolSapmasi{neden: "tutmayan kurallar"}
	for _, x := range strings.Fields(m[2]) {
		s.Sapmalar = append(s.Sapmalar, strings.Replace(x, "=", " ", 1))
	}
	return s
}
