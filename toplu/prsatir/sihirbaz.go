package prsatir

import (
	"errors"
	"fmt"
	"strings"
)

// SihirbazAnahtarlari: toplu-* yayın sihirbazlarının ürün anahtarları (ops tarafındaki use_p). Toplu yayın iş akışı
// hazır olana kadar yedek yol sihirbazdır (ADR 0105 geri dönüş); DEPS ve KC_ROL değerleri PR gövdelerinden buradan üretilir.
var SihirbazAnahtarlari = map[string]string{
	"skymail-backend":    "SM",
	"skymail-frontend":   "SF",
	"core-backend":       "CB",
	"core-frontend":      "CF",
	"skynotify-backend":  "SN",
	"skynotify-frontend": "NF",
	"account-center":     "AC",
}

// Govde: bir PR'ın deposu, numarası ve gövdesi.
type Govde struct {
	Depo  string
	No    int
	Metin string
}

func anahtar(depo string, no int) (string, error) {
	k, ok := SihirbazAnahtarlari[depo]
	if !ok {
		return "", fmt.Errorf("%s: sihirbazda ürün anahtarı yok", depo)
	}
	return fmt.Sprintf("%s#%d", k, no), nil
}

// SihirbazDegerleri PR gövdelerinden sihirbazın DEPS ve KC_ROL değerlerini üretir, PR'ların verildiği sırayla:
//
//	DEPS   "TÜKETEN#PR=SAĞLAYAN#PR …" (boşlukla)
//	KC_ROL her satır "[~]ÜRÜN#PR|<Tanim>" ve satır sonu (heredoc içeriği)
//
// Bir gövdede yanlış satır ya da sihirbazda anahtarı olmayan depo varsa hata döner.
func SihirbazDegerleri(govdeler []Govde) (deps, kcRol string, err error) {
	var d, r []string
	var hatalar []error
	for _, g := range govdeler {
		s := Ayristir(g.Metin)
		for _, h := range s.Hatalar {
			hatalar = append(hatalar, fmt.Errorf("%s#%d: %w", g.Depo, g.No, h))
		}
		tuketen, err := anahtar(g.Depo, g.No)
		if err != nil {
			if len(s.Bagimliliklar)+len(s.Roller) > 0 {
				hatalar = append(hatalar, err)
			}
			continue
		}
		for _, b := range s.Bagimliliklar {
			saglayan, err := anahtar(b.Depo, b.No)
			if err != nil {
				hatalar = append(hatalar, fmt.Errorf("%s#%d %d. satır: %w", g.Depo, g.No, b.Satir, err))
				continue
			}
			d = append(d, tuketen+"="+saglayan)
		}
		for _, rol := range s.Roller {
			yumusak := ""
			if rol.Yumusak {
				yumusak = "~"
			}
			r = append(r, yumusak+tuketen+"|"+rol.Tanim()+"\n")
		}
	}
	if len(hatalar) > 0 {
		return "", "", errors.Join(hatalar...)
	}
	return strings.Join(d, " "), strings.Join(r, ""), nil
}
