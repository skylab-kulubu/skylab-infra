package sunucu

import (
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

func TestGeriAlma(t *testing.T) {
	gocsuz, _ := politika.UrunBul("skymail-frontend")
	goclu, _ := politika.UrunBul("skynotify-backend")
	hedef, onceki := "sha256:"+strings.Repeat("d", 64), "sha256:"+strings.Repeat("e", 64)
	var yok plan.Gocler
	var_ := plan.Gocler{Yeni: []plan.Goc{{Surum: "20261228100000"}}}
	for _, d := range []struct {
		ad       string
		u        politika.Urun
		p        plan.Urun
		otomatik bool
		metin    string
	}{
		{"göçsüz ürün", gocsuz, plan.Urun{HedefOzet: hedef, OncekiOzet: onceki}, true, "otomatik"},
		{"göç taşımayan yayın", goclu, plan.Urun{HedefOzet: hedef, OncekiOzet: onceki, Gocler: &yok}, true, "otomatik"},
		{"göç taşıyan yayın", goclu, plan.Urun{HedefOzet: hedef, OncekiOzet: onceki, Gocler: &var_}, false, "imaj alanı yayın öncesi özete (eeeeeeeeeeee)"},
		{"göç bilgisi yok", goclu, plan.Urun{HedefOzet: hedef, OncekiOzet: onceki}, false, "göç kaydına bakılır"},
		{"düzeltme", goclu, plan.Urun{HedefOzet: hedef, OncekiOzet: onceki, Gocler: &yok, Duzeltme: true}, false, "düzeltme yayını"},
		{"aynı özet", gocsuz, plan.Urun{HedefOzet: hedef, OncekiOzet: hedef}, false, "dönülecek başka bir özet yok"},
	} {
		otomatik, satirlar := GeriAlma(d.u, d.p)
		if otomatik != d.otomatik || !strings.Contains(rapor.Ozet(satirlar), d.metin) {
			t.Errorf("%s: otomatik %v\n%s", d.ad, otomatik, rapor.Ozet(satirlar))
		}
		for _, s := range satirlar {
			if s.Ileti == rapor.GizliIleti {
				t.Errorf("%s: rapora giremeyen satır", d.ad)
			}
		}
	}
}
