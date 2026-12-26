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

// Temiz kaydın verilen sürümde durduğunu, yarıda kalmış ya da o an koşan göç olmadığını söyler.
func (k GocKaydi) Temiz(surum string) bool {
	return surum != "" && k.Surum == surum && !k.Kirli && k.KilitTutan == 0
}
