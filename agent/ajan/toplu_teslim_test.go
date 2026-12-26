package ajan

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/internal/sahtegithub"
	"github.com/skylab-kulubu/skylab-infra/agent/kayit"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
)

type teslimKaynagi struct{}

func (teslimKaynagi) Oku(context.Context, akis.Girdi) ([]akis.Kanit, error) {
	u := plan.Urun{
		Ad: "skymail-frontend", KaynakSHA: sahtegithub.SHA(0xc3), Agac: sahtegithub.SHA(0xc4),
		HedefOzet: hedef, OncekiOzet: onceki, OncekiProduction: sahtegithub.SHA(0xc5),
	}
	pr := akis.PR{
		No: 19, Yazar: "ornek", Birlestiren: "ekip", SHA: u.KaynakSHA,
		BasSHA: sahtegithub.SHA(0xc6), KanitOzeti: plan.Ozet([]byte("örnek kapsam")),
	}
	return []akis.Kanit{{Urun: u, Kapsam: []akis.PR{pr}, Surum: "v1.2.0"}}, nil
}

type teslimProvasi struct {
	ajan      *Ajan
	gh        *sahtegithub.Sunucu
	dunya     *sunucuDunyasi
	simdi     *time.Time
	plan      akis.Cikti
	kayit     github.Dagitim
	is, yapit map[string]any
}

// İlk denemenin onay geçmişi koşuda kalır. İkinci denemenin kendi işi,
// yapıtı ve planı olmalı. GitHub'a gönderim yapılmaz.
func teslimKur(t *testing.T) *teslimProvasi {
	t.Helper()
	a, gh, d, _, simdi := kur(t)
	*simdi = saat0.Add(time.Hour)
	a.Dogrulayici.AjanSurumu = akis.AjanSurumu // Kurulu ajan, planın yazıldığı sürümdür.
	g := akis.Girdi{
		Kosu: kosuNo, Deneme: 2, KaynakCommit: sha, AjanSurumu: akis.AjanSurumu,
		Urunler: []akis.Istek{{Ad: "skymail-frontend"}}, Ekip: []string{"ekip"},
		Simdi: saat0.Add(34 * time.Minute),
	}
	o := teslimKaynagi{}
	c, err := akis.Hazirla(t.Context(), g, o)
	if err != nil {
		t.Fatal(err)
	}
	g.Simdi = saat0.Add(50 * time.Minute)
	son, govde, err := akis.TeslimAdayi(t.Context(), g, o, c.Plan, c.Ozet, c.KanitOzeti, func() time.Time { return g.Simdi.Add(time.Second) })
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(son.Plan, c.Plan) || son.Ozet != c.Ozet || son.KanitOzeti != c.KanitOzeti {
		t.Fatal("yeniden doğrulama onaylı planı veya kanıtı değiştirdi")
	}

	// İstekten gelen dört alanı aynen taşı. Kimlik, zaman, SHA ve oluşturan
	// sunucunun yanıtına aittir. İstek seçenekleri yanıtta bulunmaz.
	var alanlar map[string]json.RawMessage
	if err := json.Unmarshal(govde, &alanlar); err != nil || len(alanlar) != 6 ||
		string(alanlar["auto_merge"]) != "false" || string(alanlar["required_contexts"]) != "[]" {
		t.Fatal("teslim isteği beklenen biçimde değil")
	}
	var aday github.Dagitim
	if err := json.Unmarshal(govde, &aday); err != nil {
		t.Fatal(err)
	}
	if aday.Ref != sha || aday.Ortam != "production" || aday.Gorev != "deploy:toplu" || len(aday.Yuk) == 0 {
		t.Fatal("teslim isteğinin kaynak, ortam, görev veya yük alanı eksik")
	}
	aday.ID, aday.SHA, aday.Olusturma = dagitimNo, sha, saat0.Add(51*time.Minute)
	aday.Olusturan = github.Kisi{Login: "skylab-release[bot]", Tur: "Bot"}
	gh.Dagitimlar[aday.Ortam] = []any{aday}
	gh.Zip[78] = sahtegithub.Zip(t, []string{"plan.json"}, map[string][]byte{"plan.json": c.Plan})

	yol := fmt.Sprintf("%s/actions/runs/%d", depoYolu, kosuNo)
	kosu := maps.Clone(gh.Yanit[yol].(map[string]any))
	kosu["run_attempt"], kosu["run_started_at"] = 2, z(30)
	gh.Yanit[yol], gh.Yanit[yol+"/attempts/2"] = kosu, kosu
	is := map[string]any{
		"id": 4, "name": "yayin", "run_id": kosuNo, "run_attempt": 2, "status": "in_progress",
		"created_at": z(36), "started_at": z(50), "runner_id": 14, "steps": adimlar,
	}
	gh.Yanit[yol+"/attempts/2/jobs"] = map[string]any{"total_count": 1, "jobs": []any{is}}
	yapit := map[string]any{
		"id": 78, "name": "plan-2", "size_in_bytes": len(gh.Zip[78]), "created_at": z(35),
		"workflow_run": map[string]any{"id": kosuNo, "head_sha": sha},
	}
	gh.Yanit[yol+"/artifacts"] = map[string]any{"artifacts": []any{yapit}}
	t.Cleanup(func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if gh.YazimSayisi() != 0 || len(d.yazimlar) != 0 || gh.IndirmeKimlikli != 0 {
			t.Error("gölgede dış yazım veya kimlikli yapıt indirmesi")
		}
	})
	return &teslimProvasi{ajan: a, gh: gh, dunya: d, simdi: simdi, plan: c, kayit: aday, is: is, yapit: yapit}
}

func (p *teslimProvasi) reddedildi(t *testing.T, id int64, neden kayit.Neden) {
	t.Helper()
	if len(p.ajan.Yokla(t.Context())) != 0 {
		t.Fatal("geçersiz teslim işlendi")
	}
	k, err := p.ajan.Gunluk.Kayit(id)
	if err != nil {
		t.Fatal(err)
	}
	b, err := k.Bilgi()
	if err != nil || b.Durum != gunluk.DurumReddedildi || b.Neden != string(neden) {
		t.Fatalf("beklenen ret %s, gelen %s (%s)", neden, b.Neden, b.Durum)
	}
}

func TestTopluTeslimGolgede(t *testing.T) {
	p := teslimKur(t)
	a := p.ajan
	ikinci := p.kayit
	ikinci.ID++
	ikinci.Olusturma = ikinci.Olusturma.Add(time.Second)
	p.gh.Dagitimlar[ikinci.Ortam] = []any{ikinci, p.kayit}
	if got := a.Yokla(t.Context()); !slices.Equal(got, []int64{dagitimNo}) {
		t.Fatal("doğrulanan tek teslim işlenmedi")
	}
	k, err := a.Gunluk.Kayit(dagitimNo)
	if err != nil {
		t.Fatal(err)
	}
	b, err := k.Bilgi()
	if err != nil || b.Kip != gunluk.KipGolge || b.Durum != gunluk.DurumSuruyor ||
		b.Kosu != kosuNo || b.Deneme != 2 || b.SHA != sha || b.Tur != politika.Toplu || b.PlanSHA256 != p.plan.Ozet {
		t.Fatal("günlük teslim kaydıyla uyuşmuyor")
	}
	if ham, err := k.Plan(); err != nil || !bytes.Equal(ham, p.plan.Plan) {
		t.Fatal("ajan onaylanan baytları saklamadı")
	}
	for ad, sonuc := range map[string]string{
		"hazirlik-skymail-frontend": gunluk.SonucGecti, "uygula-skymail-frontend": gunluk.SonucAtlandi,
		"dogrulama-skymail-frontend": gunluk.SonucBekle,
	} {
		if s, ok, err := k.SonAdim(ad); err != nil || !ok || s.Sonuc != sonuc {
			t.Fatalf("%s için %s bekleniyordu", ad, sonuc)
		}
	}
	if len(a.Yokla(t.Context())) != 0 {
		t.Fatal("aynı kayıt tekrar işlendi")
	}
	p.reddedildi(t, ikinci.ID, kayit.NedenIslenmis)

	// Sihirbazın hedefe geçtiğini yalnız sahte sunucularda göster.
	p.dunya.mu.Lock()
	p.dunya.ozet, p.dunya.alan = hedef, imaj+"@"+hedef
	p.dunya.mu.Unlock()
	*p.simdi = p.simdi.Add(10 * time.Minute)
	a.SurenleriSur(t.Context(), nil)
	if b, err := k.Bilgi(); err != nil || b.Durum != gunluk.DurumBitti {
		t.Fatal("hedef doğrulanmadı")
	}
	if isler, err := k.Sonra(); err != nil || len(isler) != 0 {
		t.Fatal("planda olmayan denetim zamanlandı")
	}
}

func TestTopluTeslimReddi(t *testing.T) {
	for _, test := range []struct {
		ad    string
		neden kayit.Neden
		boz   func(*testing.T, *teslimProvasi)
	}{
		{"önceki onay yeni işe yetmez", kayit.NedenIs, func(_ *testing.T, p *teslimProvasi) { delete(p.is, "runner_id") }},
		{"kopyalanmış iş", kayit.NedenIs, func(_ *testing.T, p *teslimProvasi) { p.is["run_attempt"] = 1 }},
		{"eski yapıt", kayit.NedenYapit, func(_ *testing.T, p *teslimProvasi) { p.yapit["name"] = "plan-1" }},
		{"eski yükleme", kayit.NedenYapitZamani, func(_ *testing.T, p *teslimProvasi) { p.yapit["created_at"] = z(5) }},
		{"onaydan sonra yükleme", kayit.NedenYapitZamani, func(_ *testing.T, p *teslimProvasi) { p.yapit["created_at"] = z(37) }},
		{"değişen plan", kayit.NedenPlanOzeti, func(t *testing.T, p *teslimProvasi) {
			p.gh.Zip[78] = sahtegithub.Zip(t, []string{"plan.json"}, map[string][]byte{"plan.json": append(p.plan.Plan, ' ')})
		}},
		{"başka ajan sürümü", kayit.NedenAjanSurumu, func(_ *testing.T, p *teslimProvasi) { p.ajan.Dogrulayici.AjanSurumu = "v9.9.9" }},
		{"süresi dolan plan", kayit.NedenPlanSuresi, func(_ *testing.T, p *teslimProvasi) { *p.simdi = saat0.Add(34*time.Minute + politika.EnUzunPlanOmru) }},
	} {
		t.Run(test.ad, func(t *testing.T) {
			p := teslimKur(t)
			test.boz(t, p)
			p.reddedildi(t, dagitimNo, test.neden)
			if ok, err := p.ajan.Gunluk.KosuIslendi(politika.Toplu, kosuNo, 2); err != nil || ok {
				t.Fatal("ret onay hakkını tüketti")
			}
		})
	}
}
