package olcut

import (
	"fmt"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

const (
	olcumYok = "ölçüm yok"
	gunBicim = "02.01.2006"
	// isaret raporun yazıldığı issue'yu tanıtır.
	isaret = "<!-- yayin-olcutleri -->"
)

// Metin raporun Markdown halidir. Herkese açık depoya yazılır: yalnız sayı, süre ve tarih taşır.
func (r Rapor) Metin() string {
	var b strings.Builder
	yaz := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	yaz("%s", isaret)
	yaz("Onaylı yayın hattının production dağıtımları. Haftalık iş akışı yazar, elle yapılan değişiklik kaybolur. Son hesap %s.\n",
		r.Simdi.In(istanbul).Format(gunBicim+" 15.04"))
	if r.Ilk.IsZero() {
		yaz("Son %d haftada hattın terfi edilip sonuçlanan bir yayını yok.\n", okunanHafta)
	}
	if len(r.Haftalar) > 1 {
		son := r.Haftalar[1]
		s := r.hucreler(son)
		yaz("## Son tam hafta: %s\n", aralik(son))
		yaz("| Ölçüt | Değer |\n|---|---|")
		for i, ad := range []string{"Dağıtım sıklığı", "Değişiklik süresi (PR birleşmesinden production'a, ortanca)",
			"Başarısız değişiklik oranı", "Geri dönüş süresi (ortanca)"} {
			yaz("| %s | %s |", ad, s[i])
		}
		yaz("")
	}
	yaz("## Haftalar\n")
	yaz("| Hafta | Dağıtım | Değişiklik süresi | Başarısız | Geri dönüş | Terfiden önce duran |\n|---|---|---|---|---|---|")
	for i, d := range r.Haftalar {
		ad := aralik(d)
		if i == 0 {
			ad += " (sürüyor)"
		}
		yaz("| %s | %s |", ad, strings.Join(r.hucreler(d), " | "))
	}
	yaz("| **Son %d tam hafta** | %s |\n", r.TamSayisi, strings.Join(r.hucreler(r.Toplam), " | "))
	if r.Bekleyen > 0 {
		yaz("Sunucuya bildirilip sonucu henüz yazılmamış yayın: %d. Hiçbir sayıya girmedi.\n", r.Bekleyen)
	}
	yaz("Haftalar pazartesi 00.00'da başlar (İstanbul). [Tanımlar ve DORA'dan sapmalar](https://github.com/%s/blob/%s/toplu/olcut/README.md)",
		politika.TamDepo, politika.AnaDal)
	return b.String()
}

// aralik dilimin ilk ve son günüdür.
func aralik(d Dilim) string {
	return d.Bas.Format(gunBicim) + " – " + d.Bit.AddDate(0, 0, -1).Format(gunBicim)
}

// hucreler dört ölçütün ve terfiden önce duranların metnidir. Hesaplanacak bir şey yoksa "ölçüm yok" yazar.
func (r Rapor) hucreler(d Dilim) []string {
	s := []string{olcumYok, olcumYok, olcumYok, olcumYok, olcumYok}
	if d.Durdu > 0 || r.olculdu(d) {
		s[4] = fmt.Sprint(d.Durdu)
	}
	if !r.olculdu(d) {
		return s
	}
	s[0] = fmt.Sprint(d.Dagitim)
	if o, ok := ortanca(d.Sureler); ok {
		s[1] = fmt.Sprintf("%s (%d PR)", sure(o), len(d.Sureler))
	}
	if d.Dagitim > 0 {
		s[2] = fmt.Sprintf("%d/%d (%%%d)", d.Basarisiz, d.Dagitim, (d.Basarisiz*200+d.Dagitim)/(2*d.Dagitim))
	}
	var geri []string
	if o, ok := ortanca(d.Donusler); ok {
		geri = append(geri, fmt.Sprintf("%s (%d dağıtım)", sure(o), len(d.Donusler)))
	}
	if d.Acik > 0 {
		geri = append(geri, fmt.Sprintf("%d dağıtım hâlâ düzelmedi", d.Acik))
	}
	if len(geri) > 0 {
		s[3] = strings.Join(geri, ", ")
	}
	return s
}

func sure(d time.Duration) string {
	dk := int(d.Round(time.Minute).Minutes())
	switch {
	case dk < 60:
		return fmt.Sprintf("%d dk", dk)
	case dk < 48*60:
		return fmt.Sprintf("%d sa %d dk", dk/60, dk%60)
	}
	return fmt.Sprintf("%d gün %d sa", dk/(24*60), dk/60%24)
}
