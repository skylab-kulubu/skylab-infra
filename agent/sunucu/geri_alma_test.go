package sunucu

import (
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

func TestGeriAlma(t *testing.T) {
	gocsuz, _ := politika.UrunBul("skymail-frontend")
	goclu, _ := politika.UrunBul("skynotify-backend")
	const son, imaj, onarim = "20261226040000", "imaj alanı yayın öncesi özete (eeeeeeeeeeee)", "göç kaydına bakılır"
	urun := func(g *plan.Gocler) plan.Urun {
		return plan.Urun{HedefOzet: "sha256:" + strings.Repeat("d", 64), OncekiOzet: "sha256:" + strings.Repeat("e", 64), Gocler: g}
	}
	yok := urun(&plan.Gocler{ProductionSon: son})
	goc := urun(&plan.Gocler{ProductionSon: son, Yeni: []plan.Goc{{Surum: "20261228100000"}}})
	dogrulanmis := urun(&plan.Gocler{ProductionSon: son, Yeni: goc.Gocler.Yeni, OncekiAcilir: true})
	bekleyen := urun(&plan.Gocler{ProductionSon: "20261227000000", Taban: son, Arada: []plan.Goc{{Surum: "20261227000000"}}})
	geriAlinmis := urun(&plan.Gocler{ProductionSon: son, Taban: son, Arada: []plan.Goc{{Surum: "20261227000000", KaynaktaYok: true}}})
	duzeltme := func(p plan.Urun) plan.Urun { p.Duzeltme = true; return p }
	ayni := func(p plan.Urun) plan.Urun { p.OncekiOzet = p.HedefOzet; return p }
	agir := urun(&plan.Gocler{ProductionSon: son, Yeni: []plan.Goc{{Surum: "20261228100000", Agir: true}}, OncekiAcilir: true})
	temiz, uygulanmis := &veritabani.GocKaydi{Surum: son}, &veritabani.GocKaydi{Surum: "20261228100000"}
	for _, d := range []struct {
		ad       string
		u        politika.Urun
		p        plan.Urun
		kayit    *veritabani.GocKaydi
		otomatik bool
		var_     []string
		yok      string
	}{
		{"göçsüz ürün", gocsuz, urun(nil), nil, true, []string{"otomatik", imaj}, onarim},
		{"göç taşımayan yayın, şema aynı", goclu, yok, temiz, true, []string{"otomatik", imaj}, onarim},
		{"göç taşımayan yayın, kayıt okunmadı", goclu, yok, nil, false, []string{"okunamadı", onarim, imaj}, "otomatik"},
		{"göç taşımayan yayın, başka sürüm", goclu, yok, &veritabani.GocKaydi{Surum: "20261227000000"}, false, []string{onarim, imaj}, "otomatik"},
		{"göç taşımayan yayın, yarıda kalmış göç", goclu, yok, &veritabani.GocKaydi{Surum: son, Kirli: true}, false, []string{onarim, imaj}, "otomatik"},
		{"göç taşımayan yayın, koşan göç", goclu, yok, &veritabani.GocKaydi{Surum: son, KilitTutan: 1}, false, []string{onarim, imaj}, "otomatik"},
		{"göç taşıyan yayın", goclu, goc, temiz, false, []string{"veritabanı göçü taşıyor", onarim, imaj, "geri_al", "açılıp açılmadığı doğrulanmadı"}, "otomatik"},
		{"göç taşıyan yayın, dönüş doğrulanmış", goclu, dogrulanmis, temiz, false, []string{imaj, "kaynağından doğrulandı"}, "doğrulanmadı"},
		{"yalnız dalda bekleyen göç", goclu, bekleyen, temiz, false, []string{"veritabanı göçü taşıyor"}, "otomatik"},
		{"geri alınmış göç veritabanında", goclu, geriAlinmis, &veritabani.GocKaydi{Surum: "20261227000000"}, true, []string{"otomatik", imaj}, onarim},
		{"göç bilgisi yok", goclu, urun(nil), temiz, false, []string{onarim, imaj}, "otomatik"},
		{"düzeltme", gocsuz, duzeltme(urun(nil)), nil, false, []string{"düzeltme yayını"}, onarim},
		{"düzeltme, göç taşıyor", goclu, duzeltme(goc), temiz, false, []string{"düzeltme yayını", onarim}, imaj},
		{"aynı özet", gocsuz, ayni(urun(nil)), nil, false, []string{"dönülecek başka bir özet yok"}, onarim},
		{"aynı özet, göç taşıyor", goclu, ayni(goc), temiz, false, []string{"dönülecek başka bir özet yok", onarim}, imaj},
		// Göç ayrı işte uygulandı ve doğrulandı; dağıtım sonra düştü.
		{"ayrı iş, göçler uygulanmış", ayriIs(), dogrulanmis, uygulanmis, true, []string{"otomatik: göçler uygulanmış kalır", imaj}, onarim},
		{"ayrı iş, göç taşımıyor", ayriIs(), yok, temiz, true, []string{"otomatik", imaj}, onarim},
		{"ayrı iş, dönüş doğrulanmamış", ayriIs(), goc, uygulanmis, false, []string{"veritabanı göçü taşıyor", onarim, imaj}, "otomatik"},
		{"ayrı iş, göç yarıda", ayriIs(), dogrulanmis, &veritabani.GocKaydi{Surum: "20261228100000", Kirli: true}, false, []string{onarim, imaj}, "otomatik"},
		{"ayrı iş, göç koşuyor", ayriIs(), dogrulanmis, &veritabani.GocKaydi{Surum: "20261228100000", KilitTutan: 1}, false, []string{onarim}, "otomatik"},
		{"ayrı iş, kayıt geride", ayriIs(), dogrulanmis, temiz, false, []string{onarim}, "otomatik"},
		{"ayrı iş, kayıt okunmadı", ayriIs(), dogrulanmis, nil, false, []string{onarim}, "otomatik"},
		{"ayrı iş, ağır göç", ayriIs(), agir, uygulanmis, false, []string{"veritabanı göçü taşıyor", onarim, imaj}, "otomatik"},
		{"ayrı iş, düzeltme", ayriIs(), duzeltme(dogrulanmis), uygulanmis, false, []string{"düzeltme yayını"}, imaj},
	} {
		otomatik, satirlar := GeriAlma(d.u, d.p, d.kayit)
		metin := rapor.Ozet(satirlar)
		if otomatik != d.otomatik || strings.Contains(metin, d.yok) {
			t.Errorf("%s: otomatik %v\n%s", d.ad, otomatik, metin)
		}
		for _, v := range d.var_ {
			if !strings.Contains(metin, v) {
				t.Errorf("%s: %q yok\n%s", d.ad, v, metin)
			}
		}
		for _, s := range satirlar {
			if s.Ileti == rapor.GizliIleti {
				t.Errorf("%s: rapora giremeyen satır", d.ad)
			}
		}
	}
}
