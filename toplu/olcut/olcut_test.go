package olcut

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// an İstanbul saatiyle bir andır. 28.12.2026 pazartesidir.
func an(s string) time.Time {
	t, err := time.ParseInLocation("02.01.2006 15:04", s, istanbul)
	if err != nil {
		panic(err)
	}
	return t.UTC()
}

const (
	kaynakA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	kaynakB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	kaynakC = "cccccccccccccccccccccccccccccccccccccccc"
)

var persembe = an("31.12.2026 12:00")

// yayin 10 dakikada sonuçlanan bir kayıttır.
func yayin(id int64, kaynak string, hal Hal, bitis string, prlar ...PR) Kayit {
	s := an(bitis)
	return Kayit{ID: id, Urun: "skymail-frontend", Kaynak: kaynak, Hal: hal, Terfi: s.Add(-10 * time.Minute), Sonuc: s, PRlar: prlar}
}

func geriAl(k Kayit) Kayit { k.GeriAl = true; return k }

func pr(no int, birlesme string) PR { return PR{No: no, Birlesme: an(birlesme)} }

func hucre(t *testing.T, r Rapor, hafta int, bekle ...string) {
	t.Helper()
	if h := r.hucreler(r.Haftalar[hafta]); !slices.Equal(h[:4], bekle) {
		t.Errorf("%d. hafta %q, beklenen %q", hafta, h[:4], bekle)
	}
}

func TestHaftaBasi(t *testing.T) {
	pazartesi := an("28.12.2026 00:00")
	for _, x := range []struct {
		an    time.Time
		bekle time.Time
	}{
		{an("28.12.2026 00:00"), pazartesi},
		{an("03.01.2027 23:59"), pazartesi}, // Hafta yıl sınırını aşar.
		{an("27.12.2026 23:59"), an("21.12.2026 00:00")},
		// UTC'de hâlâ pazar olan 21.30, İstanbul'da pazartesi 00.30'dur.
		{time.Date(2026, 12, 27, 21, 30, 0, 0, time.UTC), pazartesi},
	} {
		if g := haftaBasi(x.an); !g.Equal(x.bekle) {
			t.Errorf("%v için %v, beklenen %v", x.an, g, x.bekle)
		}
	}
}

func TestVeriYok(t *testing.T) {
	r := Hesapla(nil, persembe, 8)
	for i := range r.Haftalar {
		hucre(t, r, i, olcumYok, olcumYok, olcumYok, olcumYok)
	}
	m := r.Metin()
	if strings.Contains(m, "%") || strings.Contains(m, "| 0 |") || !strings.Contains(m, "ulaşan bir dağıtımı yok") {
		t.Errorf("veri yokken sayı yazıldı:\n%s", m)
	}
}

// İlk dağıtımdan önceki haftada ölçüm yoktur, sonraki boş haftanın sıfırı ise ölçümdür.
func TestIlkDagitimdanOnceVeSonra(t *testing.T) {
	r := Hesapla([]Kayit{yayin(1, kaynakA, Yayinda, "16.12.2026 12:00", pr(1, "16.12.2026 10:00"))}, persembe, 8)
	hucre(t, r, 1, "0", olcumYok, olcumYok, olcumYok)
	hucre(t, r, 2, "1", "2 sa 0 dk (1 PR)", "0/1 (%0)", olcumYok)
	hucre(t, r, 3, olcumYok, olcumYok, olcumYok, olcumYok)
}

func TestHaftaSiniriVeYarimHafta(t *testing.T) {
	r := Hesapla([]Kayit{
		yayin(1, kaynakA, Yayinda, "27.12.2026 23:59", pr(1, "27.12.2026 23:19")),
		yayin(2, kaynakB, Yayinda, "28.12.2026 00:00", pr(2, "27.12.2026 22:00")),
	}, persembe, 8)
	hucre(t, r, 0, "1", "2 sa 0 dk (1 PR)", "0/1 (%0)", olcumYok)
	hucre(t, r, 1, "1", "40 dk (1 PR)", "0/1 (%0)", olcumYok)
	if r.Toplam.Dagitim != 1 {
		t.Errorf("toplam %d, yarım hafta toplama girmemeli", r.Toplam.Dagitim)
	}
	if m := r.Metin(); !strings.Contains(m, "28.12.2026 – 03.01.2027 (sürüyor) | 1 |") || !strings.Contains(m, "Son tam hafta: 21.12.2026 – 27.12.2026") {
		t.Errorf("haftalar yanlış yazıldı:\n%s", m)
	}
}

// Aynı commit'in iki dağıtımı iki dağıtımdır, ama değişiklikler ilk çalıştıkları anda bir kez ölçülür.
func TestAyniCommitinIkiDagitimi(t *testing.T) {
	p := pr(1, "22.12.2026 10:00")
	r := Hesapla([]Kayit{
		yayin(1, kaynakA, Yayinda, "22.12.2026 11:00", p),
		yayin(2, kaynakA, Yayinda, "24.12.2026 11:00", p),
	}, persembe, 8)
	hucre(t, r, 1, "2", "1 sa 0 dk (1 PR)", "0/2 (%0)", olcumYok)
}

// Ajan önceki imaja döndüğünde yayın başarısızdır. PR'ları, onları gerçekten çalıştıran sonraki yayında ölçülür.
func TestAjanGeriDondu(t *testing.T) {
	r := Hesapla([]Kayit{
		yayin(1, kaynakA, Yayinda, "21.12.2026 11:00", pr(1, "21.12.2026 10:00")),
		yayin(2, kaynakB, GeriDondu, "22.12.2026 11:00", pr(2, "22.12.2026 10:00")),
		yayin(3, kaynakC, Yayinda, "22.12.2026 15:00", pr(3, "22.12.2026 14:00")),
	}, persembe, 8)
	hucre(t, r, 1, "3", "1 sa 0 dk (3 PR)", "1/3 (%33)", "10 dk (1 dağıtım)")
	if m := slices.Max(r.Haftalar[1].Sureler); m != 5*time.Hour {
		t.Errorf("geri dönen yayının PR'ı %v ölçüldü, beklenen 5 saat", m)
	}
}

// Onaylı geri alma, production'da duran yayını başarısız sayar. Önceki haftanın sayıları sonradan değişir.
func TestOnayliGeriAlma(t *testing.T) {
	ilk, bozuk := pr(1, "14.12.2026 10:00"), pr(2, "22.12.2026 10:00")
	kayitlar := []Kayit{
		yayin(1, kaynakA, Yayinda, "14.12.2026 11:00", ilk),
		yayin(2, kaynakB, Yayinda, "22.12.2026 11:00", bozuk),
	}
	hucre(t, Hesapla(kayitlar, persembe, 8), 1, "1", "1 sa 0 dk (1 PR)", "0/1 (%0)", olcumYok)

	kayitlar = append(kayitlar, geriAl(yayin(3, kaynakA, Yayinda, "28.12.2026 12:50")),
		// Geri almadan sonraki yayın eski PR'ı yeniden taşır.
		yayin(4, kaynakC, Yayinda, "29.12.2026 12:00", bozuk, pr(3, "29.12.2026 11:30")))
	r := Hesapla(kayitlar, persembe, 8)
	hucre(t, r, 1, "1", "1 sa 0 dk (1 PR)", "1/1 (%100)", "6 gün 2 sa (1 dağıtım)")
	hucre(t, r, 0, "2", "30 dk (1 PR)", "0/2 (%0)", olcumYok)
	hucre(t, r, 2, "1", "1 sa 0 dk (1 PR)", "0/1 (%0)", olcumYok)
}

// Ajan geri döndükten sonra production dalını aynı kaynağa çeken geri alma, sağlam yayını başarısız yapmaz.
func TestAyniKaynagaGeriAlma(t *testing.T) {
	r := Hesapla([]Kayit{
		yayin(1, kaynakA, Yayinda, "21.12.2026 11:00", pr(1, "21.12.2026 10:00")),
		yayin(2, kaynakB, GeriDondu, "22.12.2026 11:00", pr(2, "22.12.2026 10:00")),
		geriAl(yayin(3, kaynakA, Yayinda, "22.12.2026 12:00")),
	}, persembe, 8)
	hucre(t, r, 1, "3", "1 sa 0 dk (1 PR)", "1/3 (%33)", "10 dk (1 dağıtım)")
}

func TestHalaKirik(t *testing.T) {
	kayitlar := []Kayit{
		yayin(1, kaynakA, Yayinda, "21.12.2026 11:00", pr(1, "21.12.2026 10:00")),
		yayin(2, kaynakB, Kirik, "22.12.2026 11:00", pr(2, "22.12.2026 10:00")),
	}
	hucre(t, Hesapla(kayitlar, persembe, 8), 1, "2", "1 sa 0 dk (1 PR)", "1/2 (%50)", "1 dağıtım hâlâ düzelmedi")

	// Başka bir ürünün yayını düzeltmez.
	baska := yayin(3, kaynakC, Yayinda, "28.12.2026 10:00", pr(1, "28.12.2026 09:00"))
	baska.Urun = "baska"
	kayitlar = append(kayitlar, baska)
	hucre(t, Hesapla(kayitlar, persembe, 8), 1, "2", "1 sa 0 dk (1 PR)", "1/2 (%50)", "1 dağıtım hâlâ düzelmedi")

	// Kırık yayından dönen geri alma, ondan önceki sağlam yayını başarısız yapmaz.
	kayitlar = append(kayitlar, geriAl(yayin(4, kaynakC, Yayinda, "22.12.2026 12:50")))
	hucre(t, Hesapla(kayitlar, persembe, 8), 1, "3", "1 sa 0 dk (1 PR)", "1/3 (%33)", "2 sa 0 dk (1 dağıtım)")
}

func TestElleKurtarma(t *testing.T) {
	r := Hesapla([]Kayit{
		yayin(1, kaynakA, ElleTamamlandi, "21.12.2026 11:00", pr(1, "21.12.2026 10:00")),
		yayin(2, kaynakB, ElleGeriDonuldu, "22.12.2026 11:00", pr(2, "22.12.2026 10:00")),
	}, persembe, 8)
	hucre(t, r, 1, "2", "1 sa 0 dk (1 PR)", "2/2 (%100)", "10 dk (2 dağıtım)")
}

// Production'a ulaşmayan ve sonucu yazılmamış kayıt dağıtım sayılmaz. PR'ları production dalına girdiyse sonraki
// yayında ölçülür.
func TestDuranVeBekleyen(t *testing.T) {
	bekleyen := Kayit{ID: 2, Urun: "skymail-frontend", Terfi: an("22.12.2026 11:00")}
	durdu := Kayit{ID: 1, Urun: "skymail-frontend", Hal: Durdu, Sonuc: an("22.12.2026 10:00"), PRlar: []PR{pr(1, "22.12.2026 09:00")}}
	r := Hesapla([]Kayit{bekleyen, durdu}, persembe, 8)
	hucre(t, r, 1, olcumYok, olcumYok, olcumYok, olcumYok)
	if r.Haftalar[1].Durdu != 1 || r.Bekleyen != 1 || !strings.Contains(r.Metin(), "sonucu henüz yazılmamış yayın: 1") {
		t.Errorf("duran %d, bekleyen %d", r.Haftalar[1].Durdu, r.Bekleyen)
	}
	r = Hesapla([]Kayit{durdu, yayin(3, kaynakA, Yayinda, "22.12.2026 12:00", pr(2, "22.12.2026 11:00"))}, persembe, 8)
	hucre(t, r, 1, "1", "2 sa 0 dk (2 PR)", "0/1 (%0)", olcumYok)
}

func TestSure(t *testing.T) {
	for d, bekle := range map[time.Duration]string{
		40 * time.Second: "1 dk", 59 * time.Minute: "59 dk", 47*time.Hour + 5*time.Minute: "47 sa 5 dk", 49 * time.Hour: "2 gün 1 sa",
	} {
		if g := sure(d); g != bekle {
			t.Errorf("%v: %q, beklenen %q", d, g, bekle)
		}
	}
}
