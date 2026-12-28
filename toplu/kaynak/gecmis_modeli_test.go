package kaynak

import (
	"fmt"
	"math/rand"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/toplu/urun"
)

// TestRastgeleGecmis rastgele yayın, yarım yayın ve geri alma geçmişlerinde planı göç aracının yapacağı işle karşılaştırır.
// Main göçleri sırayla ekler, veritabanı geri gitmez. Raporların hepsi yerinde olduğundan hiçbir plan durmamalı ve her plan
// veritabanında kalan göçleri tam bilmeli.
func TestRastgeleGecmis(t *testing.T) {
	for _, o := range []gocluOrnek{skynotifyOrnegi, coreOrnegi, hesapMerkeziOrnegi} {
		t.Run(o.ad, func(t *testing.T) { rastgeleGecmis(t, o) })
	}
}

func rastgeleGecmis(t *testing.T, o gocluOrnek) {
	u, _ := urun.Bul(o.ad)
	ilk, _ := strconv.Atoi(o.surumler[1])
	for tohum := range int64(400) {
		r := rand.New(rand.NewSource(tohum))
		g := yeniOrnek(t, o)
		g.main, g.production = g.main[:1], nil
		gocler, adet := []string{o.surumler[0]}, []int{1} // adet[i]: m<i>'nin taşıdığı göç sayısı.
		for i := 1; i < 8; i++ {
			d := yeniDosyalar(g.main[i-1].dosyalar, "main.go", fmt.Sprint(i))
			for range r.Intn(3) {
				s := fmt.Sprintf("%0*d", u.SurumHanesi(), ilk+len(gocler))
				d[o.goc(s)], d[o.dogrulamaDosyasi(s)] = "SELECT "+s+";", dogrulamaMetni(s)
				gocler = append(gocler, s)
			}
			g.main = append(g.main, gocluCommit{ad: fmt.Sprintf("m%d", i), konu: fmt.Sprintf("feat: örnek %d (#%d)", i, 9+i), dosyalar: d, ebeveyn: g.main[i-1].ad})
			adet = append(adet, len(gocler))
		}
		// Main yavaş yavaş uzar: her commit'in raporu o günkü production'a göredir.
		main, uc := g.main, 1+r.Intn(3)
		g.main = main[:uc+1]
		g.yayinla("Yayın", "m0", "26 Aralık")
		yayinda, db, iz := 0, 1, "" // db: veritabanındaki göç sayısı.
		for adim := range int64(6) {
			if uc < 7 && r.Intn(2) == 0 {
				uc += 1 + r.Intn(7-uc)
				g.main = main[:uc+1]
			}
			hedef := 1 + r.Intn(uc)
			if hedef == yayinda {
				continue
			}
			kaynak, ne := fmt.Sprintf("m%d", hedef), "Yayın"
			i := gocluIstek(kaynak)
			if i.GeriAl = hedef < yayinda; i.GeriAl {
				ne = "Geri alma"
			}
			iz += fmt.Sprintf(" %s %s (veritabanı %s)", ne, kaynak, gocler[db-1])
			_, p, err := g.hazirla(i)
			if err != nil {
				t.Fatalf("tohum %d:%s: %v", tohum, iz, err)
			}
			beklenen := gocler[min(db, adet[hedef]):adet[hedef]]
			var uygulanan []string
			if u.SatirBasina() {
				uygulanan = gocler[:db]
			}
			kalan, err := p.Kalan(gocler[db-1], uygulanan)
			if err != nil || surumler(kalan) != strings.Join(beklenen, " ") {
				t.Fatalf("tohum %d:%s: kalan %q, beklenen %q, %v", tohum, iz, surumler(kalan), beklenen, err)
			}
			g.yayinla(ne, kaynak, fmt.Sprint(900+adim))
			g.kayitlar[900+adim] = "success"
			if r.Intn(3) == 0 { // Yarım kalır: göçlerin bir kısmı uygulanmış olabilir.
				beklenen = slices.Clone(beklenen[:r.Intn(len(beklenen)+1)])
				g.kayitlar[900+adim] = "failure"
				iz += " yarım"
			}
			yayinda, db = hedef, db+len(beklenen)
		}
	}
}
