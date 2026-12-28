package uygula

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

const enEskiGoc, sonGoc = "20261130120000", "20261203120000"

func satirlar(l ...string) veritabani.GocKaydi {
	return veritabani.GocKaydi{Surum: slices.Max(l), Uygulanan: l}
}

// satirli, göç aracı göç başına satır tutan üründür: yayın iki göç taşır.
func satirli(d *dunya) (politika.Urun, plan.Urun) {
	u, p := goclu(d, yeniGoc, sonGoc)
	u.Veritabani.Kayit, p.Gocler.Onceki = politika.KayitSurumSatiri, []string{enEskiGoc, eskiGoc}
	d.goc.kayit = satirlar(enEskiGoc, eskiGoc)
	d.goc.uygula = func(v *vt) { v.kayit = satirlar(enEskiGoc, eskiGoc, yeniGoc, sonGoc) }
	return u, p
}

// acilisOlayi yeni imaj açıldıktan sonra veritabanında bir anda görülendir.
type acilisOlayi struct {
	an     time.Duration
	kayit  veritabani.GocKaydi
	indeks veritabani.Indeksler
	iyi    bool // imaj açıldı, görevler sağlıklı
}

// Açılışta düşen göç kayıtta iz bırakmaz: başladığı görülmüş göçlerin aracı kilidi bırakmış, göç eksik ve kayıt ilerlemiyorsa
// ajan sürenin dolmasını beklemeden durur. Yeniden deneyen ya da uzun süren göç düşmüş sayılmaz.
func TestAcilistaDusenGoc(t *testing.T) {
	eski, ilk, tam := satirlar(enEskiGoc, eskiGoc), satirlar(enEskiGoc, eskiGoc, yeniGoc), satirlar(enEskiGoc, eskiGoc, yeniGoc, sonGoc)
	kilitli := func(k veritabani.GocKaydi) veritabani.GocKaydi { k.KilitTutan = 1; return k }
	yarim := veritabani.Indeksler{Gecersiz: []string{"mail_queue_due_idx"}}
	const saniye = time.Second
	for ad, tc := range map[string]struct {
		olaylar []acilisOlayi
		tur     Tur
		metin   string
		enCok   time.Duration
		enAz    time.Duration
	}{
		"uygulandı":           {[]acilisOlayi{{0, kilitli(eski), veritabani.Indeksler{}, false}, {40 * saniye, tam, veritabani.Indeksler{}, true}}, Yayinda, "", time.Hour, 0},
		"uzun sürdü":          {[]acilisOlayi{{0, kilitli(eski), veritabani.Indeksler{}, false}, {9 * time.Minute, tam, veritabani.Indeksler{}, true}}, Yayinda, "", time.Hour, 0},
		"düştü":               {[]acilisOlayi{{0, kilitli(eski), veritabani.Indeksler{}, false}, {25 * saniye, eski, veritabani.Indeksler{}, false}}, Yarim, "göç " + yeniGoc + " uygulanamadı: araç kilidi boş ve kayıt ilerlemiyor", 3 * time.Minute, 0},
		"ilki geçti, düştü":   {[]acilisOlayi{{0, eski, veritabani.Indeksler{}, false}, {25 * saniye, ilk, veritabani.Indeksler{}, false}}, Yarim, "göç " + sonGoc + " uygulanamadı", 3 * time.Minute, 0},
		"indeks kaldı":        {[]acilisOlayi{{0, eski, yarim, false}}, Yarim, "kayıt ilerlemiyor, tamamlanmamış indeks kaldı", 3 * time.Minute, 0},
		"ikinci deneme geçti": {[]acilisOlayi{{0, kilitli(eski), veritabani.Indeksler{}, false}, {15 * saniye, eski, veritabani.Indeksler{}, false}, {35 * saniye, kilitli(eski), veritabani.Indeksler{}, false}, {55 * saniye, tam, veritabani.Indeksler{}, true}}, Yayinda, "", time.Hour, 0},
		"her deneme kilidi alıyor": {[]acilisOlayi{{0, kilitli(eski), veritabani.Indeksler{}, false}, {15 * saniye, eski, veritabani.Indeksler{}, false}, {35 * saniye, kilitli(eski), veritabani.Indeksler{}, false},
			{45 * saniye, eski, veritabani.Indeksler{}, false}, {65 * saniye, kilitli(eski), veritabani.Indeksler{}, false}, {75 * saniye, tam, veritabani.Indeksler{}, true}}, Yayinda, "", time.Hour, 0},
		"her deneme bir göç uyguluyor": {[]acilisOlayi{{0, kilitli(eski), veritabani.Indeksler{}, false}, {15 * saniye, eski, veritabani.Indeksler{}, false}, {35 * saniye, ilk, veritabani.Indeksler{}, false}, {55 * saniye, tam, veritabani.Indeksler{}, true}}, Yayinda, "", time.Hour, 0},
		// Hiçbir göç izi yok: imaj daha açılmamış olabilir, süre son emniyettir.
		"başlamadı": {[]acilisOlayi{{0, eski, veritabani.Indeksler{}, false}}, Yarim, "görevler süresinde", time.Hour, 10 * time.Minute},
	} {
		t.Run(ad, func(t *testing.T) {
			d := yeni(t)
			u, p := satirli(d)
			d.kotu, d.kotuluk = hedef, "sagliksiz"
			var acildi time.Time
			d.goc.uygula = func(*vt) { acildi = d.simdi }
			d.goc.bakinca = func(v *vt) {
				if acildi.IsZero() {
					return
				}
				for _, o := range tc.olaylar {
					if d.simdi.Sub(acildi) >= o.an {
						v.kayit, v.indeks = o.kayit, o.indeks
						if d.kotuluk = "sagliksiz"; o.iyi {
							d.kotuluk = ""
						}
					}
				}
			}
			s, _ := d.kosPlan(u, p)
			d.bek(s, tc.tur, tc.tur == Yarim, alanHedef, hedef)
			m := rapor.Ozet(d.satirlar)
			if gecen := d.simdi.Sub(acildi); !strings.Contains(s.Neden, tc.metin) || gecen > tc.enCok || gecen < tc.enAz {
				t.Errorf("%s sürdü, neden %q", gecen, s.Neden)
			}
			if d.dagitimSayisi() != 1 || strings.Contains(m, "dirty") || strings.Contains(m, rapor.GizliIleti) {
				t.Errorf("dağıtım %d\n%s", d.dagitimSayisi(), m)
			}
			if tc.tur == Yarim && !strings.Contains(m, "ajan kendiliğinden geri dönmez") {
				t.Errorf("adımlar yok\n%s", m)
			}
		})
	}
}

// Göç işi tutmadığında: kayıt işten önceki haldeyse yayın baştan denenir; bir göç uygulanmışsa ya da yarım indeks kalmışsa
// durulur.
func TestGocIsiTutmazSatirKaydi(t *testing.T) {
	for ad, tc := range map[string]struct {
		kayit  veritabani.GocKaydi
		indeks veritabani.Indeksler
		tur    Tur
		metin  string
	}{
		"hiçbiri uygulanmadı": {satirlar(enEskiGoc, eskiGoc), veritabani.Indeksler{}, Baslamadi, "göç komutu 1 koduyla bitti; dağıtım istenmedi"},
		"ilki uygulandı":      {satirlar(enEskiGoc, eskiGoc, yeniGoc), veritabani.Indeksler{}, Yarim, "göç kaydı " + yeniGoc},
		"boşluklu uygulandı":  {satirlar(enEskiGoc, eskiGoc, sonGoc), veritabani.Indeksler{}, Yarim, "göç kaydı " + sonGoc},
		"indeks kaldı":        {satirlar(enEskiGoc, eskiGoc), veritabani.Indeksler{Gecersiz: []string{"i"}}, Yarim, "tamamlanmamış indeks kaldı"},
	} {
		t.Run(ad, func(t *testing.T) {
			d := yeni(t)
			u, p, x := ayriIs(d)
			_, sp := satirli(d)
			u.Veritabani.Kayit, p.Gocler, d.goc.ayri, d.goc.uygula = politika.KayitDosyaAdi, sp.Gocler, true, nil
			x.kos = func() error {
				d.goc.kayit, d.goc.indeks = tc.kayit, tc.indeks
				return hata("göç komutu 1 koduyla bitti")
			}
			s, _ := d.kosPlan(u, p)
			d.bek(s, tc.tur, tc.tur == Yarim, alanOnceki, onceki)
			if m := rapor.Ozet(d.satirlar); !strings.Contains(s.Neden+m, tc.metin) || strings.Contains(m, "dirty") || d.dagitimSayisi() != 0 {
				t.Errorf("neden %q, dağıtım %d\n%s", s.Neden, d.dagitimSayisi(), m)
			}
		})
	}
}
