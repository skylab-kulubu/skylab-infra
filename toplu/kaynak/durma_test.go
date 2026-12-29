package kaynak

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
)

// Gerçek okuyucunun her kapısı günlükte yalnız kendi adıyla görünmeli.
func TestDuranKapininAdi(t *testing.T) {
	gizli := errors.New("https://ornek.invalid/?token=ghs_sahte")
	g := akis.Girdi{
		Kosu: 701, Deneme: 2, KaynakCommit: strings.Repeat("f", 40), AjanSurumu: akis.AjanSurumu,
		Urunler: []akis.Istek{{Ad: "skymail-frontend", KaynakSHA: oncekiSHA}},
		Ekip:    []string{"ornekekip"}, Simdi: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC),
	}
	kosu := func(p *ucProvasi, i int) ucNesne {
		return p.github["/actions/runs"].(ucNesne)["workflow_runs"].([]any)[i].(ucNesne)
	}
	is := func(p *ucProvasi, i int) ucNesne {
		return p.github["/actions/runs/22/attempts/2/jobs"].(ucNesne)["jobs"].([]any)[i].(ucNesne)
	}
	dosya := func(p *ucProvasi) ucNesne { return p.github["/pulls/11/files"].([]any)[0].(ucNesne) }
	gocNedeni := map[string]string{"PR göçü": "#11 göç dosyası değiştiriyor", "ağaçta göç": "ağacında göç dosyası var"}
	for ad, v := range map[string]struct {
		kapi string
		boz  func(*ucProvasi)
	}{
		"dal okunamadı":   {"kaynak", func(p *ucProvasi) { p.github["/branches/main"] = gizli.Error() }},
		"geçmiş kopuk":    {"kaynak", func(p *ucProvasi) { p.github["/commits"] = []any{} }},
		"yanlış birleşme": {"kapsam", func(p *ucProvasi) { p.github["/pulls/11"].(ucNesne)["merge_commit_sha"] = anaSHA }},
		"dosya eksik":     {"kapsam", func(p *ucProvasi) { p.github["/pulls/11"].(ucNesne)["changed_files"] = 2 }},
		"dış bağımlılık":  {"kapsam", func(p *ucProvasi) { p.github["/pulls/11"].(ucNesne)["body"] = "Bağımlılık: arka#23" }},
		"etiket yok": {"etiket", func(p *ucProvasi) {
			p.github["/pulls/11"].(ucNesne)["labels"], p.github["/issues/11/events"] = []any{}, []any{}
		}},
		"etiket olayları": {"etiket", func(p *ucProvasi) { p.github["/issues/11/events"] = gizli.Error() }},
		"test kırmızı":    {"test", func(p *ucProvasi) { kosu(p, 0)["conclusion"] = "failure" }},
		"imaj kırmızı":    {"imaj", func(p *ucProvasi) { kosu(p, 1)["conclusion"] = "failure" }},
		"test iş listesi": {"test", func(p *ucProvasi) { p.github["/actions/runs/21/attempts/2/jobs"] = gizli.Error() }},
		"imaj iş listesi": {"imaj", func(p *ucProvasi) { p.github["/actions/runs/22/attempts/2/jobs"] = gizli.Error() }},
		"birleşmemiş PR":  {"kapsam", func(p *ucProvasi) { p.github["/pulls/11"].(ucNesne)["merged"] = false }},
		"yanlış dal":      {"kapsam", func(p *ucProvasi) { p.github["/pulls/11"].(ucNesne)["base"].(ucNesne)["ref"] = "yan" }},
		"önceki imaj":     {"imaj", func(p *ucProvasi) { p.oncekiHatasi = gizli }},
		"imza":            {"imza", func(p *ucProvasi) { p.imzaHatasi = gizli }},
		"imza işi":        {"imza", func(p *ucProvasi) { is(p, 0)["conclusion"] = "failure" }},
		"sandbox işi":     {"sandbox", func(p *ucProvasi) { is(p, 1)["conclusion"] = "failure" }},
		"sandbox sağlığı": {"sandbox", func(p *ucProvasi) { p.saglikHatasi = gizli }},
		"sandbox eski":    {"sandbox", func(p *ucProvasi) { p.kosan = uretimSHA }},
		"önceki sürüm":    {"sürüm", func(p *ucProvasi) { p.github["/releases"] = []any{} }},
		"PR göçü":         {"göç", func(p *ucProvasi) { dosya(p)["filename"] = "drizzle/001.sql" }},
		"ağaçta göç": {"göç", func(p *ucProvasi) {
			p.github["/git/trees/"+uretimAgac].(ucNesne)["tree"].([]any)[0].(ucNesne)["path"] = "migrations/001.sql"
		}},
	} {
		t.Run(ad, func(t *testing.T) {
			p := yeniUcProvasi(t)
			v.boz(p)
			_, err := akis.Hazirla(t.Context(), g, p.okuyucu())
			beklenen := akis.ErrKanit.Error() + " (duran kapı: " + v.kapi + ")"
			if neden := gocNedeni[ad]; neden != "" {
				beklenen += ". Ürün göçsüz tanımlı ama " + neden + ". Göç bilgisi ürün tablosuna (toplu/urun) eklenmeden yayınlanmaz."
			}
			if err == nil || err.Error() != beklenen {
				t.Fatalf("beklenen kapı %s, ileti %v", v.kapi, err)
			}
		})
	}

	t.Run("ağ hatası", func(t *testing.T) {
		i := Yeni("ghs_sahte", urunu)
		i.tasiyici = tasiyiciIslev(func(*http.Request) (*http.Response, error) { return nil, gizli })
		if _, err := akis.Hazirla(t.Context(), g, i); err == nil || err.Error() != akis.ErrKanit.Error()+" (duran kapı: kaynak)" {
			t.Fatalf("ileti %v", err)
		}
	})

	t.Run("sandbox main'in ilerisinde", func(t *testing.T) {
		p := yeniUcProvasi(t)
		p.kosan = anaSHA
		if _, err := akis.Hazirla(t.Context(), g, p.okuyucu()); err != nil {
			t.Fatal(err)
		}
	})

	// Main'deki bozuk commit sandbox'ı düşürmüşken eski kaynağa dönülebilir. Onaylayan sandbox'ın halini görür. Onay
	// beklerken sandbox düzelirse onay geçerli kalır.
	t.Run("geri almada sandbox bozuk", func(t *testing.T) {
		p := yeniUcProvasi(t)
		p.github["/branches/production"].(ucNesne)["commit"].(ucNesne)["commit"].(ucNesne)["tree"] = ucNesne{"sha": anaAgac}
		p.saglikHatasi = gizli
		x := g
		x.GeriAl = true
		c, err := akis.Hazirla(t.Context(), x, p.okuyucu())
		if err != nil || !strings.Contains(c.OnayMetni, "CI ve imaj kanıtı geçti. Sandbox sağlık denetimi geçmedi (geri almada yalnız bilgi).") {
			t.Fatalf("%v\n%s", err, c.OnayMetni)
		}
		p.saglikHatasi = nil
		son, err := akis.Dogrula(t.Context(), x, p.okuyucu(), c.Plan, c.Ozet, c.KanitOzeti)
		if err != nil || !strings.Contains(son.OnayMetni, "CI, imaj kanıtı ve sandbox geçti.") {
			t.Fatalf("%v\n%s", err, son.OnayMetni)
		}
	})

	// Main ilerlemişken production'daki kaynak yeniden istenirse ileti kapının adını değil ne yapılacağını söyler.
	t.Run("aynı kaynak yeniden", func(t *testing.T) {
		p := yeniUcProvasi(t)
		p.github["/branches/production"].(ucNesne)["commit"].(ucNesne)["commit"].(ucNesne)["tree"] = ucNesne{"sha": oncekiAgac}
		if _, err := akis.Hazirla(t.Context(), g, p.okuyucu()); err == nil || !strings.Contains(err.Error(), "kurtarma sihirbazını çalıştırın") {
			t.Fatalf("ileti %v", err)
		}
	})

	t.Run("main ile production aynı", func(t *testing.T) {
		p := yeniUcProvasi(t)
		p.github["/branches/production"].(ucNesne)["commit"].(ucNesne)["commit"].(ucNesne)["tree"] = ucNesne{"sha": anaAgac}
		x := g
		x.Urunler = []akis.Istek{{Ad: "skymail-frontend"}}
		if c, err := akis.Hazirla(t.Context(), x, p.okuyucu()); !errors.Is(err, akis.ErrDegisiklikYok) || len(c.Plan) != 0 {
			t.Fatalf("ileti %v", err)
		}
	})
}
