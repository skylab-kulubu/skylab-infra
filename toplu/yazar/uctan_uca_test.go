package yazar

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
	"github.com/skylab-kulubu/skylab-infra/toplu/kaynak"
)

var ikinciSquash = strings.Repeat("d", 40)

const kayitAdresi = "https://api.github.com/repos/skylab-kulubu/skylab-infra/deployments/86"

func (g *sahteGitHub) durumEkle(durum, aciklama, kim string) nesne {
	s := nesne{"id": 100 + len(g.durumlar), "state": durum, "description": aciklama, "created_at": g.an().UTC().Format(time.RFC3339),
		"deployment_url": kayitAdresi, "environment": "production", "creator": nesne{"login": kim, "type": "Bot", "id": len(kim)}}
	g.durumlar = slices.Insert(g.durumlar, 0, any(s))
	return s
}

// kayitli dağıtım kaydını, sunucudaki ajanı ve yayın commit'lerini oynatır.
func (g *sahteGitHub) kayitli(ad string, b nesne) (int, any, bool) {
	switch ad {
	case "POST /deployments":
		d := nesne{"id": 86, "url": kayitAdresi, "statuses_url": kayitAdresi + "/statuses", "sha": b["ref"],
			"created_at": g.an().UTC().Format(time.RFC3339), "creator": nesne{"login": politika.YayinBot, "type": "Bot", "id": len(politika.YayinBot)}}
		for _, k := range []string{"ref", "environment", "task", "payload"} {
			d[k] = b[k]
		}
		g.durumEkle("in_progress", "hazırlık tamam", politika.AjanBot)
		return 201, d, true
	case "GET /deployments/86/statuses":
		return 200, g.durumlar, true
	case "POST /deployments/86/statuses":
		s := g.durumEkle(b["state"].(string), b["description"].(string), politika.YayinBot)
		if b["state"] == "in_progress" {
			g.durumEkle("queued", "kilit: BEKLE — ortak kilit bekleniyor", politika.AjanBot)
			g.durumEkle("success", "", politika.AjanBot)
		}
		return 201, s, true
	case "POST /git/commits":
		c := commitYaniti(adaySHA, b["tree"].(string), b["parents"].([]any)[0].(string), b["message"].(string))
		g.commitler[adaySHA] = c
		return 201, c, true
	case "PUT /pulls/41/merge":
		s, id := squashSHA, 2
		if g.uretim == squashSHA {
			s, id = ikinciSquash, 3
		}
		g.commitler[s] = commitYaniti(s, g.commitler[adaySHA]["tree"].(nesne)["sha"].(string), g.uretim, b["commit_title"].(string)+"\n\n"+b["commit_message"].(string))
		g.etiket["production"] = g.etiket["sha-"+sha(5)[:7]]
		g.pr["state"], g.pr["merged"], g.pr["merge_commit_sha"], g.uretim = "closed", true, s, s
		depo := nesne{"full_name": politika.Sahip + "/" + urunu.Ad}
		g.okunan["/actions/runs"] = append(g.okunan["/actions/runs"].([]any), nesne{"id": id, "run_number": id, "run_attempt": 1, "name": "GHCR",
			"path": ".github/workflows/ghcr.yml", "event": "push", "head_branch": "production", "head_sha": s, "status": "completed",
			"conclusion": "success", "repository": depo, "head_repository": depo})
		is := func(no int, ad, sonuc string, adimlar ...any) nesne {
			return nesne{"id": 10*id + no, "run_id": id, "run_attempt": 1, "head_sha": s, "status": "completed", "name": ad, "conclusion": sonuc, "steps": adimlar}
		}
		g.okunan[fmt.Sprintf("/actions/runs/%d/attempts/1/jobs", id)] = nesne{"total_count": 2, "jobs": []any{is(0, "imaj / derle", "skipped"),
			is(1, "imaj / terfi", "success", nesne{"name": "Test edilmiş imajın kanıtını doğrula (attestation)", "conclusion": "success"},
				nesne{"name": "Test edilmiş imajı terfi ettir (yeniden derleme yok)", "conclusion": "success"})}}
		return 200, nesne{"sha": s, "merged": true}, true
	}
	if c, ok := g.commitler[strings.TrimPrefix(ad, "GET /git/commits/")]; ok {
		return 200, c, true
	}
	return 0, nil, false
}

type kanitlar []akis.Kanit

func (k kanitlar) Oku(context.Context, akis.Girdi) ([]akis.Kanit, error) { return k, nil }

// Akış ve yazar birlikte, yalnız ağ sahte: kayıt, PR, squash, terfi, ajan, sürüm.
func TestYayinUctanUca(t *testing.T) {
	kur := func(t *testing.T) (*Yazar, *sahteGitHub, akis.Girdi, kanitlar, akis.Cikti) {
		y, g := surumDenemesi(t)
		saat := time.Now().UTC().Truncate(time.Second)
		g.an, g.commitler = func() time.Time { return saat }, map[string]nesne{}
		y.simdi = g.an
		y.uyu = func(ctx context.Context, d time.Duration) error { saat = saat.Add(d); return ctx.Err() }
		// Koşu okuyucusu gerçektir, yalnız ağı değişir.
		ag := http.DefaultTransport
		http.DefaultTransport = g
		t.Cleanup(func() { http.DefaultTransport = ag })
		y.kosular = kaynak.Yeni("urun", urunu).UretimKosulari
		eski, yeni := "sha256:"+strings.Repeat("d", 64), "sha256:"+strings.Repeat("c", 64)
		g.etiket = map[string]string{"production": eski, "sha-" + sha(5)[:7]: yeni}
		u := plan.Urun{Ad: urunu.Ad, KaynakSHA: sha(5), Agac: hedefAgac, HedefOzet: yeni, OncekiOzet: eski, OncekiProduction: uretimUcu}
		k := kanitlar{{Urun: u,
			Kapsam: []akis.PR{{No: 8, Yazar: "ekip", Birlestiren: "ekip", SHA: sha(5), BasSHA: sha(7), KanitOzeti: strings.Repeat("2", 64)}},
			Surum:  "v1.1.4", SurumNotu: onayli(u, "v1.1.3", "v1.1.4", onayliDegisiklikler).SurumNotu}}
		girdi := akis.Girdi{Kosu: 312, Deneme: 2, KaynakCommit: strings.Repeat("1", 40), AjanSurumu: akis.AjanSurumu,
			Urunler: []akis.Istek{{Ad: urunu.Ad}}, Ekip: []string{"ekip"}, Gercek: true, Simdi: saat}
		c, err := akis.Hazirla(t.Context(), girdi, k)
		if err != nil {
			t.Fatal(err)
		}
		return y, g, girdi, k, c
	}
	const dal = "release/toplu-312-2-1"
	t.Run("yayında", func(t *testing.T) {
		y, g, girdi, k, c := kur(t)
		s, err := akis.Yayinla(t.Context(), girdi, k, c.Plan, c.Ozet, c.KanitOzeti, y)
		if want := (akis.Sonuc{Evre: akis.EvreYayinda, Kayit: 86, PR: 41, Production: squashSHA, Surum: "v1.1.4"}); err != nil || s != want {
			t.Fatalf("sonuç %+v, hata %v, yazımlar %v", s, err, g.yollar)
		}
		if want := []string{"POST /deployments", "POST /git/commits", "POST /git/refs", "POST /pulls", "PUT /pulls/41/merge",
			"DELETE /git/refs/heads/" + dal, "POST /deployments/86/statuses", "POST /releases"}; !slices.Equal(g.yollar, want) {
			t.Fatalf("yazımlar %q", g.yollar)
		}
		baslik := "Yayın: main (0000000) production'a — skymail-frontend #8 (toplu 312)"
		if b := g.govde["PUT /pulls/41/merge"]; b["commit_title"] != baslik+" (#41)" || b["commit_message"] != fmt.Sprintf("Kaynak %s, ağaç %s.", sha(5), hedefAgac) {
			t.Fatalf("squash %v", b)
		}
	})
	// Koşu var ama head_sha süzgeci göstermiyor. Son koşulara bakılmazsa ilki gereksiz bir ikinci commit açar, ikincisi
	// yayını production ilerlemişken yarıda bırakır.
	for ad, gizli := range map[string]map[string]bool{
		"koşu bir kez gizli": {squashSHA: true},
		"koşu iki kez gizli": {squashSHA: true, ikinciSquash: true},
	} {
		t.Run(ad, func(t *testing.T) {
			y, g, girdi, k, c := kur(t)
			g.gizli = gizli
			s, err := akis.Yayinla(t.Context(), girdi, k, c.Plan, c.Ozet, c.KanitOzeti, y)
			if err != nil || s.Evre != akis.EvreYayinda || s.Production != squashSHA || s.Surum != "v1.1.4" {
				t.Fatalf("sonuç %+v, hata %v, yazımlar %v", s, err, g.yollar)
			}
			if i := slices.Index(g.yollar, "POST /pulls"); slices.Contains(g.yollar[i+1:], "POST /pulls") {
				t.Fatalf("gereksiz ikinci PR: %v", g.yollar)
			}
		})
	}
	t.Run("denetim düşer", func(t *testing.T) {
		y, g, girdi, k, c := kur(t)
		g.isler = []nesne{is("checks", "completed", "failure")}
		s, err := akis.Yayinla(t.Context(), girdi, k, c.Plan, c.Ozet, c.KanitOzeti, y)
		if err == nil || s.Evre != akis.EvreYok || g.uretim != uretimUcu || g.pr["state"] != "closed" || len(g.dallar) != 0 {
			t.Fatalf("sonuç %+v, hata %v, PR %v, dallar %v", s, err, g.pr["state"], g.dallar)
		}
		if son := g.durumlar[0].(nesne); son["state"] != "failure" || slices.Contains(g.yollar, "PUT /pulls/41/merge") {
			t.Fatalf("son durum %v, yazımlar %v", son, g.yollar)
		}
	})
}
