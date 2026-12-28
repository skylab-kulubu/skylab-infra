package kaynak

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
)

// Ajan sürümü ya da onay metni bilerek değiştiyse: go test ./toplu/kaynak -run Altin -altin-yaz
var altinYaz = flag.Bool("altin-yaz", false, "testdata altındaki planları yeniden yaz")

// TestAltinSkymailFrontend göçsüz ürünün planını, kanıt özetini ve onay metnini bayt bayt sabitler. Hatta yeni bir ürün
// eklemek bu ürünün çıktısını değiştirmemeli.
func TestAltinSkymailFrontend(t *testing.T) {
	for ad, boz := range map[string]func(*akis.Girdi, *ucProvasi){
		"golge":     func(*akis.Girdi, *ucProvasi) {},
		"gercek":    func(g *akis.Girdi, _ *ucProvasi) { g.Gercek = true },
		"duzeltme":  func(g *akis.Girdi, _ *ucProvasi) { g.Gercek, g.Urunler[0].Duzeltme = true, true },
		"geri-alma": func(g *akis.Girdi, p *ucProvasi) { geriAlmaProvasi(g, p) },
	} {
		t.Run(ad, func(t *testing.T) {
			g := akis.Girdi{
				Kosu: 701, Deneme: 2, KaynakCommit: strings.Repeat("f", 40), AjanSurumu: akis.AjanSurumu,
				Urunler: []akis.Istek{{Ad: "skymail-frontend", KaynakSHA: oncekiSHA}},
				Ekip:    []string{"ornekekip"}, Simdi: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC),
			}
			p := yeniUcProvasi(t)
			boz(&g, p)
			c, err := akis.Hazirla(t.Context(), g, p.okuyucu())
			if err != nil {
				t.Fatal(err)
			}
			altin(t, "skymail-frontend-"+ad, c)
		})
	}
}

// TestAltinSkynotifyBackend göçlü ürünün gerçek yayın planını ve onay metnini sabitler.
func TestAltinSkynotifyBackend(t *testing.T) {
	c, _, err := yeniGoclu(t).hazirla(gocluIstek("m3"))
	if err != nil {
		t.Fatal(err)
	}
	altin(t, "skynotify-backend-gercek", c)
}

// TestAltinGocDuzenleri göç kaydı golang-migrate'ten farklı ürünlerin gerçek yayın planını ve onay metnini sabitler.
func TestAltinGocDuzenleri(t *testing.T) {
	for _, o := range []gocluOrnek{coreOrnegi, hesapMerkeziOrnegi} {
		c, _, err := yeniOrnek(t, o).hazirla(gocluIstek("m3"))
		if err != nil {
			t.Fatalf("%s: %v", o.ad, err)
		}
		altin(t, o.ad+"-gercek", c)
	}
}

func altin(t *testing.T, ad string, c akis.Cikti) {
	t.Helper()
	cikti := fmt.Appendf(nil, "%s\n%s\n%s\n\n%s", c.Plan, c.Ozet, c.KanitOzeti, c.OnayMetni)
	yol := "testdata/" + ad + ".txt"
	if *altinYaz {
		if err := os.WriteFile(yol, cikti, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if beklenen, err := os.ReadFile(yol); err != nil || !bytes.Equal(cikti, beklenen) {
		t.Fatalf("çıktı %s ile aynı değil (%v):\n%s", yol, err, cikti)
	}
}

// geriAlmaProvasi production'ı main ucunun ağacına koyar, hedef bir önceki commit'tir. Sandbox o an bozuktur.
func geriAlmaProvasi(g *akis.Girdi, p *ucProvasi) {
	g.Gercek, g.GeriAl = true, true
	p.github["/branches/production"].(ucNesne)["commit"].(ucNesne)["commit"].(ucNesne)["tree"] = ucNesne{"sha": anaAgac}
	p.kosan = strings.Repeat("7", 40)
}
