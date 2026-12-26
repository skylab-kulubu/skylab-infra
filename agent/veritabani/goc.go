// Package veritabani, yayın ajanının production Postgres'ine baktığı yerdir.
package veritabani

// GocKaydi golang-migrate'in tuttuğu kayıttır: tek satır, son sürüm.
type GocKaydi struct {
	Surum string
	// Kirli: aracın "dirty" işareti. Koşan göçte de vardır; yalnız araç kilidi boşken yarıda kalmış göçü gösterir.
	Kirli bool
	// KilitTutan göç aracının oturum kilidini o an tutan oturumların sayısı.
	KilitTutan int
}

// Temiz yarıda kalmış ya da o an koşan göç olmadığını söyler.
func (k GocKaydi) Temiz() bool { return k.Surum != "" && !k.Kirli && k.KilitTutan == 0 }
