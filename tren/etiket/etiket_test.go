package etiket

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

func dk(n int) time.Time { return t0.Add(time.Duration(n) * time.Minute) }

var kurallar = Kurallar{Ekip: []string{"yustyy"}, Botlar: VarsayilanBotlar, Otomasyon: VarsayilanOtomasyon}

func ekle(e, yapan string, n int) Olay {
	return Olay{Tur: Eklendi, Etiket: e, Yapan: yapan, Zaman: dk(n)}
}
func kaldir(e, yapan string, n int) Olay {
	return Olay{Tur: Kaldirildi, Etiket: e, Yapan: yapan, Zaman: dk(n)}
}
func pr(yazar, birlestiren string) PR {
	return PR{Depo: "core-frontend", No: 7, Taban: "main", Yazar: yazar, Birlestiren: birlestiren, Birlesti: true}
}
func (p PR) olay(o ...Olay) PR     { p.Olaylar = append(p.Olaylar, o...); return p }
func (p PR) etiket(e ...string) PR { p.Etiketler = append(p.Etiketler, e...); return p }
func (p PR) goc(son int) PR        { p.Goc = true; p.GocSonCommit = dk(son); return p }

func TestDenetle(t *testing.T) {
	for _, tc := range []struct {
		ad      string
		pr      PR
		gecer   bool
		neden   string // DUR nedeninde geçmeli
		uyari   string
		gereken []string
	}{
		{ad: "ekip yazdı, ekip birleştirdi", pr: pr("yustyy", "yustyy"), gecer: true},
		{ad: "ekip yazdı, ekip birleştirdi, büyük harf", pr: pr("Yustyy", "YUSTYY"), gecer: true},
		{ad: "ekip dışı yazar, etiketsiz", pr: pr("kaan", "yustyy"), neden: "sahibi yayina-hazir koymalı (kaan)", gereken: []string{"kaan"}},
		{ad: "ekip dışı yazar kendisi koydu", pr: pr("kaan", "yustyy").olay(ekle(YayinaHazir, "kaan", 1)).etiket(YayinaHazir), gecer: true, gereken: []string{"kaan"}},
		{ad: "ekip dışı yazarın etiketini otomasyon koydu (#124/#129)", pr: pr("fatih", "yustyy").olay(ekle(YayinaHazir, "yustyy", 1)).etiket(YayinaHazir), neden: "otomasyon hesabı yustyy koymuş", gereken: []string{"fatih"}},
		{ad: "ekip dışı yazarın etiketini başkası koydu", pr: pr("fatih", "yustyy").olay(ekle(YayinaHazir, "kaan", 1)).etiket(YayinaHazir), neden: "yayina-hazir'ı kaan koymuş", gereken: []string{"fatih"}},
		{ad: "ekip yazdı, ekip dışı birleştirdi, etiketsiz", pr: pr("yustyy", "kaan"), neden: "(kaan)", gereken: []string{"kaan"}},
		{ad: "ekip yazdı, ekip dışı birleştirdi ve koydu", pr: pr("yustyy", "kaan").olay(ekle(YayinaHazir, "kaan", 1)).etiket(YayinaHazir), gecer: true, gereken: []string{"kaan"}},
		{ad: "ekip yazdı, ekip dışı birleştirdi, yazar koydu", pr: pr("yustyy", "kaan").olay(ekle(YayinaHazir, "yustyy", 1)).etiket(YayinaHazir), neden: "otomasyon hesabı", gereken: []string{"kaan"}},
		{ad: "iki ekip dışı: birleştiren koydu", pr: pr("fatih", "kaan").olay(ekle(YayinaHazir, "kaan", 1)).etiket(YayinaHazir), gecer: true, gereken: []string{"fatih", "kaan"}},
		{ad: "ekip dışı kendi PR'ını birleştirip koydu", pr: pr("kaan", "kaan").olay(ekle(YayinaHazir, "kaan", 1)).etiket(YayinaHazir), gecer: true, gereken: []string{"kaan"}},
		{ad: "etiket konup kaldırıldı", pr: pr("kaan", "yustyy").olay(ekle(YayinaHazir, "kaan", 1), kaldir(YayinaHazir, "kaan", 2)), neden: "sahibi yayina-hazir koymalı", gereken: []string{"kaan"}},
		{ad: "kaldırılıp yeniden kondu: son koyan sayılır", pr: pr("kaan", "yustyy").olay(ekle(YayinaHazir, "kaan", 1), kaldir(YayinaHazir, "kaan", 2), ekle(YayinaHazir, "yustyy", 3)).etiket(YayinaHazir), neden: "otomasyon hesabı", gereken: []string{"kaan"}},
		{ad: "olaylar sırasız gelir", pr: pr("kaan", "yustyy").olay(ekle(YayinaHazir, "yustyy", 3), kaldir(YayinaHazir, "kaan", 2), ekle(YayinaHazir, "kaan", 1)).etiket(YayinaHazir), neden: "otomasyon hesabı", gereken: []string{"kaan"}},
		{ad: "etiket var, olay yok", pr: pr("kaan", "yustyy").etiket(YayinaHazir), neden: "olay kaydı bugünkü etiketlerle tutmuyor", gereken: []string{"kaan"}},
		{ad: "olay var, etiket yok (silinip açılmış)", pr: pr("kaan", "yustyy").olay(ekle(YayinaHazir, "kaan", 1)), neden: "olay kaydı bugünkü etiketlerle tutmuyor", gereken: []string{"kaan"}},
		{ad: "Dependabot (REST adı)", pr: pr("dependabot[bot]", "yustyy"), gecer: true},
		{ad: "Dependabot (gh adı)", pr: pr("app/dependabot", "yustyy"), gecer: true},
		{ad: "Dependabot'u ekip dışı birleştirdi", pr: pr("dependabot[bot]", "kaan"), neden: "(kaan)", gereken: []string{"kaan"}},
		{ad: "izinsiz bot", pr: pr("renovate[bot]", "yustyy"), neden: "izin listesinde olmayan bir bot"},
		{ad: "ekip dışı bot birleştirdi", pr: pr("yustyy", "github-actions[bot]"), neden: "birleştiren github-actions[bot] bir bot"},
		{ad: "birleşmemiş", pr: PR{Depo: "core-frontend", No: 7, Yazar: "yustyy"}, neden: "birleşmemiş"},
		{ad: "başka dala birleşmiş", pr: func() PR { p := pr("yustyy", "yustyy"); p.Taban = "production"; return p }(), neden: `"production" dalına birleşmiş`},
		{ad: "taban bilinmiyor", pr: func() PR { p := pr("yustyy", "yustyy"); p.Taban = ""; return p }(), neden: `"" dalına birleşmiş`},
		{ad: "etiket adı harf farkı", pr: pr("kaan", "yustyy").olay(ekle("Yayina-Hazir", "kaan", 1)).etiket("yayina-hazir"), gecer: true, gereken: []string{"kaan"}},
		{ad: "yayin-engeli", pr: pr("yustyy", "yustyy").olay(ekle(YayinEngeli, "yustyy", 1)).etiket(YayinEngeli), neden: "yayin-engeli etiketli"},
		{ad: "yayin-engeli kaldırılmış", pr: pr("yustyy", "yustyy").olay(ekle(YayinEngeli, "kaan", 1), kaldir(YayinEngeli, "yustyy", 2)), gecer: true},
		{ad: "ekip PR'ında gereksiz yayina-hazir", pr: pr("yustyy", "yustyy").olay(ekle(YayinaHazir, "yustyy", 1)).etiket(YayinaHazir), gecer: true, uyari: "yayina-hazir gerekmez"},
		{ad: "göç incelendi", pr: pr("yustyy", "yustyy").goc(5).olay(ekle(GocIncelendi, "yustyy", 6)).etiket(GocIncelendi), gecer: true},
		{ad: "göç etiketsiz", pr: pr("yustyy", "yustyy").goc(5), neden: "goc-incelendi etiketi yok"},
		{ad: "göç etiketi son göç commit'inden önce", pr: pr("yustyy", "yustyy").goc(5).olay(ekle(GocIncelendi, "yustyy", 4)).etiket(GocIncelendi), neden: "son commit'inden"},
		{ad: "göç etiketi son göç commit'iyle aynı an", pr: pr("yustyy", "yustyy").goc(5).olay(ekle(GocIncelendi, "yustyy", 5)).etiket(GocIncelendi), neden: "son commit'inden"},
		{ad: "göç etiketi ekip dışından", pr: pr("kaan", "kaan").goc(5).olay(ekle(YayinaHazir, "kaan", 6), ekle(GocIncelendi, "kaan", 6)).etiket(YayinaHazir, GocIncelendi), neden: "ekip dışından kaan", gereken: []string{"kaan"}},
		{ad: "göç commit'i ölçülemedi", pr: func() PR { p := pr("yustyy", "yustyy"); p.Goc = true; return p }(), neden: "ölçülemedi"},
		{ad: "göçsüz PR'da goc-incelendi", pr: pr("yustyy", "yustyy").olay(ekle(GocIncelendi, "yustyy", 1)).etiket(GocIncelendi), gecer: true, uyari: "goc-incelendi gerekmez"},
	} {
		t.Run(tc.ad, func(t *testing.T) {
			k := Denetle(tc.pr, kurallar)
			if k.Gecer != tc.gecer {
				t.Fatalf("Gecer = %v, nedenler %q", k.Gecer, k.Nedenler)
			}
			if tc.neden != "" && !strings.Contains(strings.Join(k.Nedenler, "\n"), tc.neden) {
				t.Errorf("nedenler %q, %q içermeli", k.Nedenler, tc.neden)
			}
			if tc.gecer && len(k.Nedenler) > 0 {
				t.Errorf("geçen kararda neden var: %q", k.Nedenler)
			}
			if tc.uyari != "" && !strings.Contains(strings.Join(k.Uyarilar, "\n"), tc.uyari) {
				t.Errorf("uyarılar %q, %q içermeli", k.Uyarilar, tc.uyari)
			}
			if !reflect.DeepEqual(k.GerekenKoyanlar, tc.gereken) {
				t.Errorf("gereken koyanlar %q, beklenen %q", k.GerekenKoyanlar, tc.gereken)
			}
		})
	}
}

func TestVarsayilanlarVeBosEkip(t *testing.T) {
	// Botlar ve Otomasyon verilmezse varsayılanlar: Dependabot geçer, yustyy'nin etiketi sayılmaz.
	if k := Denetle(pr("dependabot[bot]", "yustyy"), Kurallar{Ekip: []string{"yustyy"}}); !k.Gecer {
		t.Errorf("Dependabot: %q", k.Nedenler)
	}
	k := Denetle(pr("fatih", "kaan").olay(ekle(YayinaHazir, "yustyy", 1)).etiket(YayinaHazir), Kurallar{Ekip: []string{"kaan2"}, Otomasyon: nil})
	if k.Gecer || !strings.Contains(strings.Join(k.Nedenler, "\n"), "otomasyon hesabı yustyy") {
		t.Errorf("otomasyon varsayılanı: %q", k.Nedenler)
	}
	if k := Denetle(pr("yustyy", "yustyy"), Kurallar{}); k.Gecer || !strings.Contains(strings.Join(k.Nedenler, "\n"), "ekip listesi boş") {
		t.Errorf("boş ekip: %q", k.Nedenler)
	}
}

func TestKoyanlarKarardaGorunur(t *testing.T) {
	k := Denetle(pr("kaan", "yustyy").goc(1).olay(ekle(YayinaHazir, "kaan", 2), ekle(GocIncelendi, "yustyy", 3)).etiket(YayinaHazir, GocIncelendi), kurallar)
	if !k.Gecer || k.Hazir == nil || k.Hazir.Yapan != "kaan" || k.GocInceleme == nil || !k.GocInceleme.Zaman.Equal(dk(3)) {
		t.Fatalf("karar %+v", k)
	}
}

func TestEkipListesi(t *testing.T) {
	f, err := os.Open("../../ekip.liste")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ekip, err := EkipListesi(f)
	if err != nil {
		t.Fatal(err)
	}
	if !icinde("yustyy", ekip) {
		t.Fatalf("depodaki ekip.liste: %q", ekip)
	}
	for _, tc := range []struct{ girdi, hata string }{
		{"# yalnız yorum\n\n", "boş"},
		{"yustyy\nkaan fatih\n", "2. satır"},
	} {
		if _, err := EkipListesi(strings.NewReader(tc.girdi)); err == nil || !strings.Contains(err.Error(), tc.hata) {
			t.Errorf("%q: hata %v, %q içermeli", tc.girdi, err, tc.hata)
		}
	}
	ekip, err = EkipListesi(strings.NewReader("# yorum\n  yustyy  \r\n\nkaan\n"))
	if err != nil || !reflect.DeepEqual(ekip, []string{"yustyy", "kaan"}) {
		t.Fatalf("%q %v", ekip, err)
	}
}
