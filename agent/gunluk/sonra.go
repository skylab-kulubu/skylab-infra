package gunluk

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Sonra denetimlerinin durumları.
const (
	SonraBekliyor = "bekliyor"
	SonraTamam    = "tamam"
	SonraKaldi    = "kaldi"
)

// SonraSonucu bir sonra denetiminin koşu sonucudur.
type SonraSonucu int

const (
	// SonraGecti: denetim geçti; iş biter.
	SonraGecti SonraSonucu = iota
	// SonraKosulYok: denetlenecek koşul henüz oluşmadı (ör. ilk gerçek olay gelmedi); bir gün sonra yeniden.
	SonraKosulYok
	// SonraDustu: denetim düştü; iş biter, rapor platform sorumlusuna.
	SonraDustu
)

// SonraYenidenAralik: koşulu henüz oluşmamış denetim bu kadar sonra yeniden koşar; en çok SonraEnCokDeneme kez.
const (
	SonraYenidenAralik = 24 * time.Hour
	SonraEnCokDeneme   = 7
)

// SonraIs, yayından saatler sonra koşacak salt okur bir denetimdir (bugünkü tek-komut planlarındaki "sonra|" satırları:
// ör. HSTS ikinci aşamasından önce, ya da ilk gerçek trafikten sonra sağlık).
type SonraIs struct {
	Dagitim int64     `json:"dagitim"`
	Sira    int       `json:"sira"`
	Urun    string    `json:"urun"`
	Denetim string    `json:"denetim"`
	Zaman   time.Time `json:"zaman"`
	Deneme  int       `json:"deneme"`
	Durum   string    `json:"durum"`
}

// SonraTanim planın istediği bir sonra denetimidir (plan.Sonra).
type SonraTanim struct {
	Urun    string
	Denetim string
	Saat    int
}

// SonraEkle kayda sonra denetimlerini yazar: her biri yayının bitişinden Saat saat sonra.
func (k *Kayit) SonraEkle(bitis time.Time, tanimlar []SonraTanim) error {
	// Bir kez yazılır: adım yeniden koşarsa (sürme) sayaçlar ve kaymış zamanlar sıfırlanmaz.
	if var_, err := k.sonraVar(); err != nil || var_ {
		return err
	}
	isler := make([]SonraIs, 0, len(tanimlar))
	for i, t := range tanimlar {
		isler = append(isler, SonraIs{Dagitim: k.ID, Sira: i, Urun: t.Urun, Denetim: t.Denetim,
			Zaman: bitis.Add(time.Duration(t.Saat) * time.Hour).UTC(), Durum: SonraBekliyor})
	}
	return k.sonraYaz(isler)
}

func (k *Kayit) sonraYaz(isler []SonraIs) error {
	ham, err := json.MarshalIndent(isler, "", "  ")
	if err != nil {
		return err
	}
	return atomikYaz(filepath.Join(k.dir, "sonra.json"), ham)
}

func (k *Kayit) sonraVar() (bool, error) { return var_(filepath.Join(k.dir, "sonra.json")) }

// Sonra kaydın sonra denetimleridir.
func (k *Kayit) Sonra() ([]SonraIs, error) {
	ham, err := os.ReadFile(filepath.Join(k.dir, "sonra.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s []SonraIs
	if err := json.Unmarshal(ham, &s); err != nil {
		return nil, errors.New("sonra.json bozuk")
	}
	return s, nil
}

// SonraHazir zamanı gelmiş, bekleyen sonra denetimleridir (bütün kayıtlarda; elle kurtarılmış kayıtlar hariç).
func (g *Gunluk) SonraHazir(simdi time.Time) ([]SonraIs, error) {
	ids, err := g.durumdakiler(DurumSuruyor, DurumBitti)
	if err != nil {
		return nil, err
	}
	var hazir []SonraIs
	for _, id := range ids {
		k := &Kayit{g: g, ID: id, dir: g.kayitDizini(id)}
		if _, isaretli, _ := k.KurtarmaIsareti(); isaretli {
			continue
		}
		isler, err := k.Sonra()
		if err != nil {
			return nil, err
		}
		for _, s := range isler {
			if s.Durum == SonraBekliyor && !simdi.Before(s.Zaman) {
				hazir = append(hazir, s)
			}
		}
	}
	return hazir, nil
}

// SonraSonuc bir sonra denetiminin sonucunu yazar. Koşul henüz yoksa denetim bir gün sonraya kayar; yedi denemeden
// sonra düşmüş sayılır.
func (g *Gunluk) SonraSonuc(is SonraIs, sonuc SonraSonucu) (SonraIs, error) {
	k := &Kayit{g: g, ID: is.Dagitim, dir: g.kayitDizini(is.Dagitim)}
	isler, err := k.Sonra()
	if err != nil {
		return is, err
	}
	if is.Sira < 0 || is.Sira >= len(isler) {
		return is, errors.New("sonra denetimi günlükte yok")
	}
	s := &isler[is.Sira]
	s.Deneme++
	switch sonuc {
	case SonraGecti:
		s.Durum = SonraTamam
	case SonraKosulYok:
		if s.Deneme >= SonraEnCokDeneme {
			s.Durum = SonraKaldi
		} else {
			s.Zaman = g.simdi().Add(SonraYenidenAralik)
		}
	default:
		s.Durum = SonraKaldi
	}
	return *s, k.sonraYaz(isler)
}
