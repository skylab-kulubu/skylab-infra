// Package olcut, onaylı yayın hattının dağıtım kayıtlarından DORA'nın dört ölçütünü haftalık hesaplar: dağıtım sıklığı,
// değişiklik süresi, başarısız değişiklik oranı ve geri dönüş süresi. Tanımlar ve sapmalar README.md'dedir.
package olcut

import (
	"cmp"
	"slices"
	"time"
	_ "time/tzdata" // İstanbul saati koşucunun kurulumuna bağlı olmasın.
)

// Hal bir dağıtım kaydının geldiği yerdir.
type Hal int

const (
	// Surec: kayıt henüz kapanmadı.
	Surec Hal = iota
	// Durdu: yayın terfiden önce durdu, sunucuya bir şey yazılmadı.
	Durdu
	// Yayinda: yeni imaj yayında ve doğrulandı.
	Yayinda
	// GeriDondu: yeni imaj tutmadı, ajan önceki imaja kendisi döndü ve onu doğruladı.
	GeriDondu
	// ElleTamamlandi ve ElleGeriDonuldu: yarıda kalan yayını kurtarma sihirbazı bitirdi.
	ElleTamamlandi
	ElleGeriDonuldu
	// Kirik: ajan durdu ve ürünün düzeldiği kayıtta yazmıyor.
	Kirik
)

// PR ürünün main'ine birleşmiş bir değişikliktir.
type PR struct {
	No       int
	Birlesme time.Time
}

// Kayit hattın bir dağıtım kaydıdır.
type Kayit struct {
	ID     int64
	Urun   string
	Kaynak string // Yayımlanan main commit'i.
	GeriAl bool   // Önceki bir kaynağa dönen onaylı yayın.
	Hal    Hal
	Terfi  time.Time // Toplu yayının "terfi tamam" dediği an. Ajan sunucuya ancak bundan sonra yazar.
	Sonuc  time.Time // Kaydın kapandığı an.
	PRlar  []PR      // Production dalına bu yayınla giren PR'lar.
}

// Dilim bir haftanın ya da haftalar toplamının sayılarıdır. Bit dilime dahil değildir.
type Dilim struct {
	Bas, Bit  time.Time
	Dagitim   int
	Basarisiz int
	Acik      int             // Başarısız olup hâlâ düzelmeyen.
	Durdu     int             // Terfiden önce duran. Dağıtım sayılmaz.
	Sureler   []time.Duration // PR başına değişiklik süresi.
	Donusler  []time.Duration // Düzelen her başarısız dağıtımın geri dönüş süresi.
}

// Rapor haftalık ölçütlerdir.
type Rapor struct {
	Simdi     time.Time
	Haftalar  []Dilim   // En yenisi önce. İlki içinde bulunulan, bitmemiş haftadır.
	Toplam    Dilim     // Yalnız tam haftalar.
	Ilk       time.Time // Okunan haftalardaki ilk dağıtımın sonucu. Hiç yoksa boş.
	Bekleyen  int       // Terfi edilmiş ama sonucu yazılmamış.
	TamSayisi int
}

// olculdu d bitmeden hattın en az bir dağıtımı olduğunu söyler. Ondan önceki haftanın sıfırı ölçüm değildir.
func (r Rapor) olculdu(d Dilim) bool { return !r.Ilk.IsZero() && r.Ilk.Before(d.Bit) }

var istanbul = func() *time.Location {
	l, err := time.LoadLocation("Europe/Istanbul")
	if err != nil {
		panic(err)
	}
	return l
}()

// haftaBasi t'nin içinde olduğu haftanın pazartesi 00.00'ıdır (İstanbul).
func haftaBasi(t time.Time) time.Time {
	t = t.In(istanbul)
	return time.Date(t.Year(), t.Month(), t.Day()-(int(t.Weekday())+6)%7, 0, 0, 0, 0, istanbul)
}

// dagitim terfi edilip sonuçlanmış bir kayıttır.
type dagitim struct {
	Kayit
	basarisiz bool
	duzelme   time.Time
	sureler   []time.Duration
}

// urunHali bir ürünün kayıtları sırayla işlenirken taşınandır.
type urunHali struct {
	canli    *dagitim   // Production'da duran yayın.
	acik     []*dagitim // Başarısız olup düzelmeyenler.
	bekleyen []PR       // Production dalına girip henüz çalışmayanlar.
	olculen  map[int]bool
}

// Hesapla kayıtları içinde bulunulan haftaya ve ondan önceki tam hafta sayısına böler. Bir dağıtım ve ona bağlı her sayı,
// dağıtımın sonuçlandığı haftaya yazılır. Sonradan geri alınan yayın kendi haftasını değiştirir.
func Hesapla(kayitlar []Kayit, simdi time.Time, tam int) Rapor {
	r := Rapor{Simdi: simdi, TamSayisi: tam}
	bas := haftaBasi(simdi)
	for i := range tam + 1 {
		r.Haftalar = append(r.Haftalar, Dilim{Bas: bas.AddDate(0, 0, -7*i), Bit: bas.AddDate(0, 0, -7*i+7)})
	}
	r.Toplam = Dilim{Bas: bas.AddDate(0, 0, -7*tam), Bit: bas}

	kayitlar = slices.Clone(kayitlar)
	slices.SortFunc(kayitlar, func(a, b Kayit) int { return cmp.Compare(a.ID, b.ID) })
	var dagitimlar []*dagitim
	urunler := map[string]*urunHali{}
	for _, k := range kayitlar {
		h := urunler[k.Urun]
		if h == nil {
			h = &urunHali{olculen: map[int]bool{}}
			urunler[k.Urun] = h
		}
		if !k.GeriAl {
			h.bekleyen = append(h.bekleyen, k.PRlar...)
		}
		switch {
		case k.Hal == Durdu:
			r.ekle(k.Sonuc, func(d *Dilim) { d.Durdu++ })
		case k.Hal == Surec:
			if !k.Terfi.IsZero() {
				r.Bekleyen++
			}
		default:
			d := &dagitim{Kayit: k}
			dagitimlar = append(dagitimlar, d)
			if r.Ilk.IsZero() || k.Sonuc.Before(r.Ilk) {
				r.Ilk = k.Sonuc
			}
			h.isle(d)
		}
	}
	for _, d := range dagitimlar {
		r.ekle(d.Sonuc, func(x *Dilim) {
			x.Dagitim++
			x.Sureler = append(x.Sureler, d.sureler...)
			switch {
			case !d.basarisiz:
			case d.duzelme.IsZero():
				x.Basarisiz++
				x.Acik++
			default:
				x.Basarisiz++
				x.Donusler = append(x.Donusler, d.duzelme.Sub(d.Terfi))
			}
		})
	}
	return r
}

func (r *Rapor) ekle(an time.Time, f func(*Dilim)) {
	for i := range r.Haftalar {
		if d := &r.Haftalar[i]; !an.Before(d.Bas) && an.Before(d.Bit) {
			f(d)
			if i > 0 {
				f(&r.Toplam)
			}
		}
	}
}

func (h *urunHali) isle(d *dagitim) {
	// Geri alma, production'da duran yayının tutmadığını söyler. Açık bir başarısızlık varsa ya da aynı kaynağa
	// dönülüyorsa duran yayın geri alınmıyordur.
	if d.GeriAl && len(h.acik) == 0 && h.canli != nil && !h.canli.basarisiz && h.canli.Kaynak != d.Kaynak {
		h.canli.basarisiz = true
		h.acik = append(h.acik, h.canli)
	}
	d.basarisiz = d.Hal != Yayinda
	switch d.Hal {
	case GeriDondu, ElleGeriDonuldu:
		d.duzelme = d.Sonuc
	case Kirik:
		h.acik = append(h.acik, d)
	case Yayinda, ElleTamamlandi:
		if d.basarisiz {
			d.duzelme = d.Sonuc
		}
		for _, a := range h.acik {
			a.duzelme = d.Sonuc
		}
		h.acik, h.canli = nil, d
		if d.GeriAl { // Eski bir kaynak: bekleyen değişiklikler hâlâ çalışmıyor.
			return
		}
		for _, p := range h.bekleyen {
			// Geri almadan sonraki yayın aynı PR'ları yeniden taşır. İlk çalıştıkları an sayılır.
			if !h.olculen[p.No] {
				h.olculen[p.No] = true
				d.sureler = append(d.sureler, d.Sonuc.Sub(p.Birlesme))
			}
		}
		h.bekleyen = nil
	}
}

// ortanca boş listede ok=false döner.
func ortanca(l []time.Duration) (time.Duration, bool) {
	if len(l) == 0 {
		return 0, false
	}
	l = slices.Sorted(slices.Values(l))
	n := len(l) / 2
	if len(l)%2 == 1 {
		return l[n], true
	}
	return (l[n-1] + l[n]) / 2, true
}
