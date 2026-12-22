package hazirlik

import (
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/toplu/etiket"
	"github.com/skylab-kulubu/skylab-infra/toplu/ghpr"
)

func sha(n int) string { return fmt.Sprintf("%040x", n) }

func ornek() Girdi {
	g := Girdi{
		Depo: "skymail-frontend", MainSHA: sha(4), KaynakSHA: sha(3), ProductionAgac: sha(101),
		GocTaramasi: true, Ekip: []string{"ekip"},
	}
	for n := 4; n > 0; n-- {
		c := Commit{
			SHA: sha(n), Agac: sha(100 + n), No: n, BirlesmeSHA: sha(n),
			Bilgi: ghpr.Bilgi{BasSHA: sha(200 + n), PR: etiket.PR{
				Depo: g.Depo, No: n, Yazar: "ekip", Birlestiren: "ekip", Birlesti: true, Taban: "main",
			}},
		}
		if n > 1 {
			c.IlkEbeveyn = sha(n - 1)
		}
		g.Gecmis = append(g.Gecmis, c)
	}
	return g
}

func TestKapsam(t *testing.T) {
	g := ornek()
	g.Gecmis[0].Bilgi = ghpr.Bilgi{}
	g.Gecmis[3].Bilgi = ghpr.Bilgi{}
	s, err := Denetle(g)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range s.PRlar {
		if ozet, err := hex.DecodeString(p.KanitOzeti); err != nil || len(ozet) != 32 {
			t.Fatalf("PR kanıt özeti bozuk: %q", p.KanitOzeti)
		}
		s.PRlar[i].KanitOzeti = ""
	}
	beklenen := Sonuc{PRlar: []PR{
		{No: 2, Yazar: "ekip", Birlestiren: "ekip", SHA: sha(2), BasSHA: sha(202)},
		{No: 3, Yazar: "ekip", Birlestiren: "ekip", SHA: sha(3), BasSHA: sha(203)},
	}, Girmeyen: []int{4}}
	if !reflect.DeepEqual(s, beklenen) {
		t.Fatalf("kapsam: %+v", s)
	}
}

func TestOzettekiAdlar(t *testing.T) {
	g := ornek()
	p := &g.Gecmis[1].Bilgi.PR
	for _, ad := range []string{"dependabot[bot]", "app/dependabot"} {
		p.Yazar = ad
		s, err := Denetle(g)
		if err != nil || s.PRlar[1].Yazar != ad || s.PRlar[1].Birlestiren != "ekip" {
			t.Fatalf("izinli yazar: %+v, %v", s, err)
		}
	}
	for _, ad := range []string{"", "baska[bot]", "app/baska", "iki ad", "satır\n", "a@b", "a--b", "a-", strings.Repeat("a", 40)} {
		p.Yazar = ad
		g.Ekip = []string{"ekip", ad}
		if _, err := Denetle(g); err == nil || (ad != "" && strings.Contains(err.Error(), ad)) {
			t.Fatalf("geçersiz yazar adı: %q, %v", ad, err)
		}
	}
}

func TestYayinSatirlariVeKanit(t *testing.T) {
	g := ornek()
	govde := &g.Gecmis[1].Bilgi.Govde
	*govde = "Bağımlılık: skymail-frontend#2\nKeycloak rolü: ~posta|EKIP"
	denetle := func() string {
		t.Helper()
		s, err := Denetle(g)
		if err != nil || s.UyariSayisi != 1 {
			t.Fatalf("kapsam: %+v, %v", s, err)
		}
		return s.PRlar[1].KanitOzeti
	}
	once := denetle()
	*govde += "\nBilgi satırı"
	if denetle() != once {
		t.Fatal("serbest metin yayın kararını değiştirdi")
	}
	*govde = "Bağımlılık: skymail-frontend#2\nKeycloak rolü: ~posta|DIGER"
	if denetle() == once {
		t.Fatal("değişen yayın satırı özete yansımadı")
	}
}

func TestKapsamDisiNumarasizCommit(t *testing.T) {
	g := ornek()
	g.Gecmis[0].No = 0
	s, err := Denetle(g)
	if err != nil || s.UyariSayisi != 1 || len(s.Girmeyen) != 0 {
		t.Fatalf("numarasız kayıt için uyarı bekleniyordu: %+v, %v", s, err)
	}
}

func TestIleriGeri(t *testing.T) {
	g := ornek()
	g.ProductionAgac = sha(103)
	g.KaynakSHA = sha(1)
	g.IstenenSHA = g.KaynakSHA
	g.GeriAl = true
	s, err := Denetle(g)
	if err != nil || len(s.PRlar) != 1 || s.PRlar[0].No != 1 || !reflect.DeepEqual(s.Girmeyen, []int{2, 3, 4}) {
		t.Fatalf("geri alma: %+v, %v", s, err)
	}
	g.Gecmis[3].Bilgi.PR.Birlesti = false
	if _, err := Denetle(g); err == nil {
		t.Fatal("geri alma hedefinin PR'ı doğrulanmadı")
	}
}

func TestMainAyniykenEskiKaynagaGeriAlma(t *testing.T) {
	g := ornek()
	g.KaynakSHA, g.IstenenSHA, g.ProductionAgac, g.GeriAl = sha(3), sha(3), sha(104), true
	if bas, son, err := Aralik(g); err != nil || bas != 1 || son != 2 {
		t.Fatalf("geri alma: %d %d %v", bas, son, err)
	}
}

func TestDegisiklikYok(t *testing.T) {
	for ad, v := range map[string]struct {
		degistir func(*Girdi)
		yok      bool
	}{
		"main ucu production ile aynı": {func(g *Girdi) { g.KaynakSHA, g.ProductionAgac = sha(4), sha(104) }, true},
		"main ileride, seçilen kaynak production": {func(g *Girdi) {
			g.KaynakSHA, g.IstenenSHA, g.ProductionAgac = sha(3), sha(3), sha(103)
		}, false},
		"main ucu aynı, seçilen kaynak eski": {func(g *Girdi) {
			g.KaynakSHA, g.IstenenSHA, g.ProductionAgac = sha(3), sha(3), sha(104)
		}, false},
		"geri alma": {func(g *Girdi) {
			g.KaynakSHA, g.IstenenSHA, g.ProductionAgac, g.GeriAl = sha(4), sha(4), sha(104), true
		}, false},
	} {
		t.Run(ad, func(t *testing.T) {
			g := ornek()
			v.degistir(&g)
			if _, _, err := Aralik(g); err == nil || errors.Is(err, ErrDegisiklikYok) != v.yok {
				t.Fatalf("beklenmeyen sonuç: %v", err)
			}
		})
	}
}

func TestKonudanPRNo(t *testing.T) {
	for konu, want := range map[string]int{
		"düzelt (#312)": 312, "Merge pull request #43 from ekip/duzelt": 43,
		"doğrudan itiş": 0, "not (#13) devam": 0, "eksik (#0)": 0, "yanlış (#021)": 0,
		"çok uzun (#1234567890)": 0, "konu\nana metin (#20)": 0,
	} {
		if got := PRNo(konu); got != want {
			t.Errorf("%q: %d, beklenen %d", konu, got, want)
		}
	}
}

func TestGocYollari(t *testing.T) {
	for yol, want := range map[string]bool{
		"db/migrations/1.up.sql": true, "migrations/alt/2.ts": true, "drizzle/3.sql": true,
		"drizzle": true, "migrations": true, "db/migrations": true,
		"src/migrations.txt": false, "db/migrations2/1": false, "drizzle.config.ts": false,
	} {
		if GocMu(yol) != want {
			t.Errorf("göç kararı hatalı: %s", yol)
		}
	}
}

func TestGecersizGirdi(t *testing.T) {
	for _, test := range []struct {
		ad       string
		degistir func(*Girdi)
	}{
		{"destek dışı ürün", func(g *Girdi) { g.Depo = "baska" }},
		{"boş geçmiş", func(g *Girdi) { g.Gecmis = nil }},
		{"main ucu yanlış", func(g *Girdi) { g.MainSHA = sha(8) }},
		{"ilk ebeveyn atlanmış", func(g *Girdi) { g.Gecmis[0].IlkEbeveyn = sha(2) }},
		{"yineleyen commit", func(g *Girdi) { g.Gecmis[1].SHA = g.MainSHA; g.Gecmis[0].IlkEbeveyn = g.MainSHA }},
		{"ağaç değeri eksik", func(g *Girdi) { g.Gecmis[2].Agac = "" }},
		{"sıfır ağaç", func(g *Girdi) { g.Gecmis[2].Agac = sha(0) }},
		{"eksik kaynak", func(g *Girdi) { g.KaynakSHA = "" }},
		{"ayrı dal", func(g *Girdi) { g.KaynakSHA = sha(5) }},
		{"istenen başka", func(g *Girdi) { g.IstenenSHA = sha(2) }},
		{"ilk yayın", func(g *Girdi) { g.ProductionAgac = "" }},
		{"ayrışan production", func(g *Girdi) { g.ProductionAgac = sha(9) }},
		{"production ile aynı ağaç", func(g *Girdi) { g.Gecmis[1].Agac = g.ProductionAgac }},
		{"son eşleşmeden geriye", func(g *Girdi) { g.Gecmis[0].Agac = g.ProductionAgac }},
		{"geri almada ileri kaynak", func(g *Girdi) { g.GeriAl = true; g.IstenenSHA = g.KaynakSHA }},
		{"geri almada otomatik seçim", func(g *Girdi) { g.GeriAl = true; g.ProductionAgac = sha(104) }},
		{"PR numarası yok", func(g *Girdi) { g.Gecmis[1].No = 0 }},
		{"PR başı eksik", func(g *Girdi) { g.Gecmis[1].Bilgi.BasSHA = "" }},
		{"başka depo", func(g *Girdi) { g.Gecmis[1].Bilgi.PR.Depo = "yanlis" }},
		{"yanlış PR", func(g *Girdi) { g.Gecmis[1].Bilgi.PR.No = 78 }},
		{"yanlış birleşme", func(g *Girdi) { g.Gecmis[1].BirlesmeSHA = sha(33) }},
		{"tekrar PR", func(g *Girdi) { g.Gecmis[1].No = 2; g.Gecmis[1].Bilgi.PR.No = 2 }},
		{"birleşmemiş", func(g *Girdi) { g.Gecmis[1].Bilgi.PR.Birlesti = false }},
		{"yanlış dal", func(g *Girdi) { g.Gecmis[1].Bilgi.PR.Taban = "production" }},
		{"ekip listesi boş", func(g *Girdi) { g.Ekip = nil }},
		{"etiketsiz yazar", func(g *Girdi) { g.Gecmis[1].Bilgi.PR.Yazar = "diger" }},
		{"etiketsiz birleştiren", func(g *Girdi) { g.Gecmis[1].Bilgi.PR.Birlestiren = "diger" }},
		{"göç taraması eksik", func(g *Girdi) { g.GocTaramasi = false }},
		{"yasak göç", func(g *Girdi) { g.YasakGoc = []string{"123"} }},
		{"göç değişimi", func(g *Girdi) { g.Gecmis[1].Bilgi.PR.Goc = true }},
		{"bozuk bağımlılık", func(g *Girdi) { g.Gecmis[1].Bilgi.Govde = "Bagimlilik: arka#23" }},
		{"kanıtsız bağımlılık", func(g *Girdi) { g.Gecmis[1].Bilgi.Govde = "Bağımlılık: arka#23" }},
		{"kendine bağımlı", func(g *Girdi) { g.Gecmis[1].Bilgi.Govde = "Bağımlılık: skymail-frontend#3" }},
		{"sonraki PR", func(g *Girdi) { g.Gecmis[2].Bilgi.Govde = "Bağımlılık: skymail-frontend#3" }},
		{"yalnız production", func(g *Girdi) { g.Gecmis[1].Bilgi.Govde = "Bağımlılık: skymail-frontend#1" }},
		{"kanıtsız ayar", func(g *Girdi) { g.Gecmis[1].Bilgi.Govde = "Ayar: posta.ORNEK" }},
		{"kanıtsız rol", func(g *Girdi) { g.Gecmis[1].Bilgi.Govde = "Keycloak rolü: posta|EKIP" }},
	} {
		t.Run(test.ad, func(t *testing.T) {
			g := ornek()
			test.degistir(&g)
			if s, err := Denetle(g); err == nil || !reflect.DeepEqual(s, Sonuc{}) {
				t.Fatalf("kısmi ya da izinsiz sonuç: %+v, %v", s, err)
			}
		})
	}
}

func TestEtiketiKoyan(t *testing.T) {
	g := ornek()
	p := &g.Gecmis[2].Bilgi.PR
	p.Yazar = "diger"
	p.Etiketler = []string{etiket.YayinaHazir}
	p.Olaylar = []etiket.Olay{{Tur: etiket.Eklendi, Etiket: etiket.YayinaHazir, Yapan: p.Yazar, Zaman: time.Unix(1, 0).UTC()}}
	once, err := Denetle(g)
	if err != nil {
		t.Fatal(err)
	}
	p.Olaylar[0].Zaman = p.Olaylar[0].Zaman.Add(time.Second)
	sonra, err := Denetle(g)
	if err != nil || once.PRlar[0].KanitOzeti == sonra.PRlar[0].KanitOzeti {
		t.Fatalf("geçerli etiket olayı özete bağlanmadı: %v", err)
	}
	p.Olaylar[0].Yapan = "ekip"
	if _, err := Denetle(g); err == nil || !strings.Contains(err.Error(), etiket.YayinaHazir) {
		t.Fatalf("yanlış etiket sahibi: %v", err)
	}
	p.Olaylar[0].Yapan = p.Yazar
	p.Etiketler = append(p.Etiketler, etiket.YayinEngeli)
	p.Olaylar = append(p.Olaylar, etiket.Olay{Tur: etiket.Eklendi, Etiket: etiket.YayinEngeli, Yapan: "ekip"})
	if _, err := Denetle(g); err == nil || !strings.Contains(err.Error(), etiket.YayinEngeli) {
		t.Fatalf("engel: %v", err)
	}
}

func TestSonAltiYuz(t *testing.T) {
	g := ornek()
	for n := 5; n <= 600; n++ {
		g.Gecmis[len(g.Gecmis)-1].IlkEbeveyn = sha(n)
		g.Gecmis = append(g.Gecmis, Commit{SHA: sha(n), Agac: sha(100 + n)})
	}
	g.ProductionAgac = sha(700)
	if bas, son, err := Aralik(g); err != nil || bas != 1 || son != 599 {
		t.Fatalf("600. commit: %d %d %v", bas, son, err)
	}
	g.Gecmis[599].IlkEbeveyn = sha(601)
	g.Gecmis = append(g.Gecmis, Commit{SHA: sha(601), Agac: sha(701)})
	g.ProductionAgac = sha(701)
	if _, _, err := Aralik(g); err == nil {
		t.Fatal("601. commit kapsamda")
	}
}
