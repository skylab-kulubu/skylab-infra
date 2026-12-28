package kaynak

import (
	"slices"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
	"github.com/skylab-kulubu/skylab-infra/toplu/kapi"
	"github.com/skylab-kulubu/skylab-infra/toplu/urun"
)

var (
	coreOrnegi = gocluOrnek{ad: "core-backend", dizin: gocDizin, ek: "_ornek.up.sql", dogrulama: "<sürüm>.verify.sql", motor: "golang-migrate",
		belge: "README.md", belgeMetni: "**Newer schema.** A database newer than the image does not stop it:\nthe image applies nothing, changes no row and serves.\n",
		surumler: [3]string{eskiGoc, birGoc, ikiGoc},
		akislar: []ornekAkis{{"Checks", "checks.yml", []string{"gate"}},
			{"GHCR", "ghcr.yml", []string{"image (core-pdf-tools) / kanit", "image (core-backend) / kanit", "image (core-backend) / sandbox", "-image (core-backend) / terfi"}},
			{"Migrations", "goc.yml", []string{"goc / denetim"}}}}
	hesapMerkeziOrnegi = gocluOrnek{ad: "account-center", dizin: "migrations/", ek: "_ornek.sql", dogrulama: "verify/<sürüm>.verify.sql", motor: "account-center",
		belge: "README.md", belgeMetni: "**Daha yeni şema.** Veritabanı imajdan yeniyse imaj hiçbir\nmigration uygulamadan açılır.\n",
		surumler: [3]string{"0010", "0011", "0012"},
		akislar: []ornekAkis{{"CI", "ci.yml", []string{"scope", "verify", "image", "publish", "-promote", "gate"}},
			{"Lint", "lint.yml", nil}, {"Migrations", "goc.yml", []string{"goc / denetim"}}}}
)

// Göç başına satır tutan ürünün planı, yayından önce kayıtta olması gereken bütün göçleri de taşır.
func TestSatirBasinaPlan(t *testing.T) {
	for _, o := range []gocluOrnek{coreOrnegi, hesapMerkeziOrnegi} {
		eski, bir, iki := o.surumler[0], o.surumler[1], o.surumler[2]
		for ad, d := range map[string]struct {
			kaynak                       string
			boz                          func(*goclu, *akis.Girdi)
			onceki, yeni, arada          string
			uygulanan, kalan, kabulEtmez []string // Kayıt, ondan kalan göçler, planın kabul etmeyeceği kayıt.
		}{
			"iki yeni göç": {kaynak: "m3", onceki: eski, yeni: bir + " " + iki, uygulanan: []string{eski}, kalan: []string{bir, iki}, kabulEtmez: []string{bir}},
			"önceki yayın doğrulanmış": {kaynak: "m3", onceki: eski + " " + bir, yeni: iki, boz: func(g *goclu, _ *akis.Girdi) {
				g.yayinla("Yayın", "m2", "900")
				g.kayitlar[900] = "success"
			}, uygulanan: []string{eski, bir}, kalan: []string{iki}, kabulEtmez: []string{eski}},
			"önceki yayın yarım kalmış": {kaynak: "m3", onceki: eski, yeni: iki, arada: bir, boz: func(g *goclu, _ *akis.Girdi) {
				g.yayinla("Yayın", "m2", "900")
				g.kayitlar[900] = "failure"
			}, uygulanan: []string{eski}, kalan: []string{bir, iki}, kabulEtmez: []string{eski, bir, iki, "9999"}},
			"geri alma": {kaynak: "m1", onceki: eski, arada: bir + "- " + iki + "-", boz: func(g *goclu, i *akis.Girdi) {
				g.yayinla("Yayın", "m3", "900")
				g.kayitlar[900] = "failure"
				i.GeriAl = true
			}, uygulanan: []string{eski, bir}, kabulEtmez: []string{bir}},
		} {
			t.Run(o.ad+"/"+ad, func(t *testing.T) {
				g := yeniOrnek(t, o)
				i := gocluIstek(d.kaynak)
				if d.boz != nil {
					d.boz(g, &i)
				}
				_, p, err := g.hazirla(i)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Join(p.Onceki, " ") != d.onceki || surumler(p.Yeni) != d.yeni || surumler(p.Arada) != d.arada {
					t.Fatalf("önceki %q, yeni %q, arada %q", p.Onceki, surumler(p.Yeni), surumler(p.Arada))
				}
				kalan, err := p.Kalan(slices.Max(d.uygulanan), d.uygulanan)
				if err != nil || surumler(kalan) != strings.Join(d.kalan, " ") {
					t.Errorf("kalan %q, %v", surumler(kalan), err)
				}
				if _, err := p.Kalan(slices.Max(d.kabulEtmez), d.kabulEtmez); err == nil {
					t.Errorf("kayıt kabul edildi: %q", d.kabulEtmez)
				}
			})
		}
	}
}

// Geri alınmış yayının dalda olmayan göçü, dalın son göçünden eski numaralı olabilir. Satırı veritabanındadır, planda da olmalı.
func TestGeriAlinmisEskiNumaraliGoc(t *testing.T) {
	for _, o := range []gocluOrnek{skynotifyOrnegi, coreOrnegi, hesapMerkeziOrnegi} {
		t.Run(o.ad, func(t *testing.T) {
			eski, bir, iki := o.surumler[0], o.surumler[1], o.surumler[2]
			g := yeniOrnek(t, o)
			// m2 ikinci göçü ekler, m3 göçsüzdür, m4 birinciyi ekler.
			g.main[2].dosyalar = yeniDosyalar(g.main[1].dosyalar, o.goc(iki), "SELECT 2;", o.dogrulamaDosyasi(iki), dogrulamaMetni(iki))
			g.main[3].dosyalar = yeniDosyalar(g.main[2].dosyalar, "main.go", "göçsüz")
			g.main = append(g.main, gocluCommit{ad: "m4", konu: "feat: örnek 4 (#13)", ebeveyn: "m3",
				dosyalar: yeniDosyalar(g.main[3].dosyalar, o.goc(bir), "SELECT 1;", o.dogrulamaDosyasi(bir), dogrulamaMetni(bir))})
			g.yayinla("Yayın", "m4", "900")
			g.yayinla("Geri alma", "m1", "901")
			g.yayinla("Yayın", "m2", "902")
			g.kayitlar[900], g.kayitlar[901], g.kayitlar[902] = "success", "success", "success"
			_, p, err := g.hazirla(gocluIstek("m3"))
			if err != nil {
				t.Fatal(err)
			}
			u, _ := urun.Bul(o.ad)
			if !u.SatirBasina() {
				if p.Taban != "" || len(p.Arada) != 0 || p.Onceki != nil {
					t.Fatalf("golang-migrate planı değişti: %+v", p)
				}
				return
			}
			if p.Taban != eski || surumler(p.Arada) != bir+"- "+iki || strings.Join(p.Onceki, " ") != eski {
				t.Fatalf("taban %s, arada %q, önceki %q", p.Taban, surumler(p.Arada), p.Onceki)
			}
			if !p.Tamam(iki, []string{eski, bir, iki}) {
				t.Error("veritabanındaki üç göç plana uymuyor")
			}
		})
	}
}

// Hane sayısı, doğrulama klasörü ve göç aracı ürünün düzeninden gelir. Başka ürünün düzeni geçmez.
func TestDuzenUymuyor(t *testing.T) {
	dosya := func(yol string) func(*goclu) {
		return func(g *goclu) { g.main[3].dosyalar[yol] = "SELECT 1;" }
	}
	const taninmaz = "Göç dizininde adı kurala uymayan bir .sql dosyası var."
	for ad, d := range map[string]struct {
		o     gocluOrnek
		boz   func(*goclu)
		neden string
	}{
		"account-center 14 hane":           {hesapMerkeziOrnegi, dosya("migrations/20261228100000_ornek.sql"), taninmaz},
		"account-center 3 hane":            {hesapMerkeziOrnegi, dosya("migrations/013_ornek.sql"), taninmaz},
		"account-center 5 hane":            {hesapMerkeziOrnegi, dosya("migrations/00013_ornek.sql"), taninmaz},
		"account-center geri göç":          {hesapMerkeziOrnegi, dosya("migrations/0011_ornek.down.sql"), taninmaz},
		"account-center klasörsüz sorgu":   {hesapMerkeziOrnegi, dosya("migrations/0012.verify.sql"), taninmaz},
		"account-center klasörde 14 hane":  {hesapMerkeziOrnegi, dosya("migrations/verify/20261228100000.verify.sql"), taninmaz},
		"core 4 hane":                      {coreOrnegi, dosya(gocDizin + "0013_ornek.up.sql"), taninmaz},
		"core klasörlü sorgu":              {coreOrnegi, dosya(gocDizin + "verify/" + ikiGoc + ".verify.sql"), taninmaz},
		"account-center aynı numara":       {hesapMerkeziOrnegi, dosya("migrations/0012_baska.sql"), "Göç 0012 iki dosyada."},
		"account-center sorgu yok":         {hesapMerkeziOrnegi, func(g *goclu) { delete(g.main[3].dosyalar, "migrations/verify/0012.verify.sql") }, "Göç 0012: doğrulama dosyası (verify/<sürüm>.verify.sql) yok."},
		"account-center eski numaralı göç": {hesapMerkeziOrnegi, dosya("migrations/0009_ornek.sql"), "Göç 0009 production'daki son göçten eski numaralı. Göçler numara sırasıyla yayınlanır. Dosyaya yeni bir sürüm numarası verilir."},
		"rapor başka aracın": {hesapMerkeziOrnegi, func(g *goclu) {
			g.raporla()
			g.raporlar["m3"]["motor"] = "golang-migrate"
		}, "Rapor o commit'in değil ya da biçimi tanınmıyor."},
		"belge söylemiyor": {coreOrnegi, func(g *goclu) {
			g.production[0].dosyalar = yeniDosyalar(g.production[0].dosyalar, "README.md", "Başka.")
			g.main[1].dosyalar = g.production[0].dosyalar
		}, "ürünün göç belgesi bunu söylemiyor"},
	} {
		t.Run(ad, func(t *testing.T) {
			g := yeniOrnek(t, d.o)
			d.boz(g)
			_, _, err := g.hazirla(gocluIstek("m3"))
			if err == nil || !strings.Contains(err.Error(), "(duran kapı: göç)") || !strings.Contains(err.Error(), d.neden) {
				t.Fatalf("hata %v", err)
			}
		})
	}
}

// Yasak göçün sorgusu da ürünün düzeninden okunur.
func TestYasakGocDuzeni(t *testing.T) {
	g := yeniOrnek(t, hesapMerkeziOrnegi)
	i := gocluIstek("m2")
	i.YasakGoc = []string{"0012"}
	if _, p, err := g.hazirla(i); err != nil || len(p.Yasak) != 1 || p.Yasak[0] != (plan.YasakGoc{Surum: "0012", Dogrulama: dogrulamaMetni("0012")}) {
		t.Fatalf("%+v %v", p, err)
	}
}

// İmajın kanıtı başka bir matris kolundan ya da atlanmış işten sayılmaz.
func TestImajIsiUrununKendisinden(t *testing.T) {
	for ad, d := range map[string]struct {
		o          gocluOrnek
		eski, yeni string
		kapi       kapi.Kapi
	}{
		"core kanıtı yok":                 {coreOrnegi, "image (core-backend) / kanit", "image (core-backend-media-frame) / kanit", kapi.Imza},
		"core sandbox işi yok":            {coreOrnegi, "image (core-backend) / sandbox", "-image (core-backend) / sandbox", kapi.Sandbox},
		"account-center yayımlamadı":      {hesapMerkeziOrnegi, "publish", "-publish", kapi.Imza},
		"account-center testleri geçmedi": {hesapMerkeziOrnegi, "gate", "-gate", kapi.Test},
	} {
		t.Run(ad, func(t *testing.T) {
			o := d.o
			o.akislar = slices.Clone(o.akislar)
			for j := range o.akislar {
				o.akislar[j].isler = slices.Clone(o.akislar[j].isler)
				if i := slices.Index(o.akislar[j].isler, d.eski); i >= 0 {
					o.akislar[j].isler[i] = d.yeni
				}
			}
			if err := yeniOrnek(t, o).oku("m3"); kapi.Bul(err) != d.kapi {
				t.Fatalf("kapı %q, %v", kapi.Adi(err), err)
			}
		})
	}
}

// oku commit'in planını bütün denetimlerle hesaplar.
func (g *goclu) oku(commit string) error {
	g.raporla()
	u, _ := urun.Bul(g.o.ad)
	i := Yeni("deneme", u)
	i.tasiyici, i.dis = g, g
	istek := gocluIstek(commit)
	istek.Urunler[0].Ad = g.o.ad
	_, err := i.Oku(g.t.Context(), istek)
	return err
}

// Yayınlanan kaynak kendisi de dağıtım istiyorsa plan durur. İşin daha eski bir commit'te durmuş olması engel değildir.
func TestUrununKendiDagitimi(t *testing.T) {
	for commit, durur := range map[string]bool{"m2": false, "m3": true} {
		g := yeniOrnek(t, hesapMerkeziOrnegi)
		g.ekIs = map[string]string{commit: "-deploy"}
		err := g.oku("m3")
		if (err != nil) != durur || durur && (kapi.Bul(err) != kapi.Imaj || !strings.Contains(kapi.AcikNeden(err), "ikinci bir dağıtım isterdi")) {
			t.Errorf("%s: kapı %q, %v", commit, kapi.Adi(err), err)
		}
	}
}
