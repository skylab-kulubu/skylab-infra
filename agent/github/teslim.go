package github

import (
	"context"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

// Toplu yayın ile ajanın dağıtım durumunda karşılıklı okuduğu sabit metinler. Toplu yayın kaydı açar; ajan sunucudaki
// hazırlığı bitirince HazirlikTamam yazar; toplu yayın imajı terfi ettirince TerfiTamam yazar; ajan uygular ve success ya
// da failure ile kapatır. İki taraf da metni birebir karşılaştırır, bu yüzden bir yerde dururlar.
//
// Ajan sunucunun ortak kilidini beklerse hazırlıkta bir kez, terfiden sonra bir kez "queued" yazar. Bu bir sonuç değil
// bilgidir: yayına bakan kişi neyin beklendiğini görür, toplu yayın sonucu beklemeyi sürdürür.
const (
	HazirlikTamam = "hazırlık tamam"
	TerfiTamam    = "terfi tamam"
)

// HazirlikTamamYaz kayda "hazırlık tamam" yazar.
func (i *Istemci) HazirlikTamamYaz(ctx context.Context, id int64) error {
	return i.durumYaz(ctx, id, "in_progress", HazirlikTamam)
}

// Teslim, bir toplu yayın kaydının durum listesinden okunandır.
type Teslim struct {
	// Bekliyor: ajan içinde olduğu evrede (terfiden önce hazırlık, sonra uygulama) kilidi beklediğini yazmış.
	Bekliyor bool
	// Hazir: ajanın "hazırlık tamam" durumu var.
	Hazir bool
	// Terfi: toplu yayın, ajanın hazırlığından sonra "terfi tamam" yazmış.
	Terfi bool
	// Durdu: toplu yayın kaydı terfi yerine hatayla kapatmış.
	Durdu bool
	// Kapandi: ajan kaydı success ya da failure ile kapatmış.
	Kapandi bool
}

// TeslimOku durum listesini (en yeni önce) okur. Yalnız iki App'in yazdıkları sayılır.
func TeslimOku(liste []DagitimDurumu) Teslim {
	var t Teslim
	for j := len(liste) - 1; j >= 0; j-- {
		d := liste[j]
		if d.Olusturan.Tur != "Bot" {
			continue
		}
		switch d.Olusturan.Login {
		case politika.AjanBot:
			switch d.Durum {
			case "queued":
				t.Bekliyor = true
			case "in_progress":
				if d.Aciklama == HazirlikTamam {
					t.Hazir, t.Bekliyor = true, false
				}
			case "success", "failure":
				t.Kapandi = true
			}
		case politika.YayinBot:
			switch d.Durum {
			case "in_progress":
				if t.Hazir && !t.Terfi && d.Aciklama == TerfiTamam {
					t.Terfi, t.Bekliyor = true, false
				}
			case "failure", "error", "inactive":
				t.Durdu = true
			}
		}
	}
	return t
}
