package yazar

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
)

func sha(n int) string { return fmt.Sprintf("%040x", n) }

const yayinOzeti = "sha256:yeni"

var yayinlanan = plan.Urun{Ad: urunu.Ad, KaynakSHA: sha(5), Agac: hedefAgac, HedefOzet: yayinOzeti}

const onayliDegisiklikler = "### Düzeltme\n\n- ilk (#7)\n- **liste:** boş kutu (#8)\n\n"

// onayli onay metninde görünen sürüm ve nottur.
func onayli(u plan.Urun, onceki, ad, degisiklikler string) akis.Kanit {
	return akis.Kanit{Urun: u, Surum: ad, SurumNotu: fmt.Sprintf("production <birleşince belli olur> (ağaç %s) = main %s\n"+
		"production özeti: ghcr.io/skylab-kulubu/skymail-frontend@%s\n\n%sÖnceki sürüm: %s · https://github.com/skylab-kulubu/skymail-frontend/compare/%[5]s...%[6]s\n",
		u.Agac, u.KaynakSHA, u.HedefOzet, degisiklikler, onceki, ad)}
}

var onay = onayli(yayinlanan, "v1.1.3", "v1.1.4", onayliDegisiklikler)

func mainCommiti(n int, mesaj string) nesne {
	return nesne{"sha": sha(n), "commit": nesne{"message": mesaj}, "parents": []any{nesne{"sha": sha(n - 1)}}}
}

func akisDosyasi(yol, icerik string) nesne {
	b := base64.StdEncoding.EncodeToString([]byte(icerik))
	return nesne{"path": yol, "content": b[:10] + "\n" + b[10:]}
}

// surumAcildi Release'in başlattığı akışı ve onun eklediği imaj etiketlerini yazar.
func (g *sahteGitHub) surumAcildi(b nesne) nesne {
	ad := b["tag_name"].(string)
	g.okunan["/commits/"+ad] = nesne{"sha": b["target_commitish"]}
	g.okunan["/actions/runs"] = append(g.okunan["/actions/runs"].([]any), nesne{"head_sha": b["target_commitish"], "path": surumAkisi, "event": "release", "head_branch": ad,
		"status": "completed", "conclusion": "success", "created_at": g.an().UTC().Format(time.RFC3339)})
	for _, e := range []string{ad, ad[:strings.LastIndex(ad, ".")], "v1", "latest"} {
		g.etiket[e] = g.etiket["production"]
	}
	return nesne{}
}

// surumDenemesi: main 5 ← 4 ← 3 (v1.1.3) ← 2 ← 1 (v1.1.2).
func surumDenemesi(t *testing.T) (*Yazar, *sahteGitHub) {
	y, g := deneme(t)
	ref := func(ad string, n int) nesne {
		return nesne{"ref": "refs/tags/" + ad, "object": nesne{"type": "commit", "sha": sha(n)}}
	}
	eski := nesne{"head_sha": sha(5), "path": ".github/workflows/ghcr.yml", "event": "push", "head_branch": "main", "status": "completed",
		"conclusion": "success", "created_at": "2026-01-01T00:00:00Z"}
	g.etiket = map[string]string{"production": yayinOzeti}
	g.okunan = map[string]any{
		"/git/matching-refs/tags/v": []any{ref("v1.1.2", 1), ref("v1.1.3", 3), ref("v1.1.4-rc.1", 4)},
		"/releases": []any{nesne{"tag_name": "v1.1.4-rc.1", "prerelease": true}, nesne{"tag_name": "v1.1.2"}, nesne{"tag_name": "v1.1.3"},
			nesne{"tag_name": "v9.0.0", "draft": true}, nesne{"tag_name": "v8.0.0", "prerelease": true}},
		"/commits": []any{mainCommiti(5, "fix(liste): boş kutu (#8)\n\ngövde"), mainCommiti(4, "fix: ilk (#7)"), mainCommiti(3, "feat: eski (#6)"),
			mainCommiti(2, "fix: daha eski (#5)"), mainCommiti(1, "docs: ilk (#4)")},
		"/contents/.github/workflows": []any{nesne{"path": surumAkisi}, nesne{"path": ".github/workflows/ghcr.yml"}, nesne{"path": ".github/workflows/README.md"}},
		"/contents/" + surumAkisi:     akisDosyasi(surumAkisi, "on:\n  release:\n    types: [published]\njobs:\n  etiket:\n    uses: org/x/.github/workflows/surum-etiketi.yml@abc\n"),
		"/contents/.github/workflows/ghcr.yml": akisDosyasi(".github/workflows/ghcr.yml",
			"name: GHCR\n# release\non:\n  push:\n    branches: [main, production] # tags yok\n\npermissions: {}\njobs:\n  tags: {}\n"),
		"/actions/runs": []any{eski},
	}
	return y, g
}

func TestSurum(t *testing.T) {
	y, g := surumDenemesi(t)
	ad, err := y.Surum(t.Context(), onay, uretimUcu)
	if err != nil || ad != "v1.1.4" {
		t.Fatalf("%q %v", ad, err)
	}
	b := g.govde["POST /releases"]
	not := fmt.Sprintf("production %s (ağaç %s) = main %s\nproduction özeti: ghcr.io/skylab-kulubu/skymail-frontend@sha256:yeni\n\n"+
		"### Düzeltme\n\n- ilk (#7)\n- **liste:** boş kutu (#8)\n\n"+
		"Önceki sürüm: v1.1.3 · https://github.com/skylab-kulubu/skymail-frontend/compare/v1.1.3...v1.1.4\n", uretimUcu, hedefAgac, sha(5))
	if b["tag_name"] != "v1.1.4" || b["name"] != "v1.1.4" || b["target_commitish"] != sha(5) || b["make_latest"] != "true" ||
		b["draft"] != false || b["prerelease"] != false || b["body"] != not {
		t.Fatalf("Release %v\n%s", b, b["body"])
	}
	if len(g.yollar) != 1 {
		t.Fatalf("yazımlar %v", g.yollar)
	}
}

func TestSurumZatenVar(t *testing.T) {
	y, g := surumDenemesi(t)
	u := yayinlanan
	u.KaynakSHA = sha(3)
	g.etiket["v1.1.3"], g.etiket["v1.1"], g.etiket["v1"], g.etiket["latest"] = yayinOzeti, yayinOzeti, yayinOzeti, yayinOzeti
	if ad, err := y.Surum(t.Context(), akis.Kanit{Urun: u, Surum: "v1.1.3"}, uretimUcu); err != nil || ad != "v1.1.3" || len(g.yollar) != 0 {
		t.Fatalf("%q %v %v", ad, err, g.yollar)
	}
	g.etiket["v1.1.3"] = "sha256:eski"
	if ad, err := y.Surum(t.Context(), akis.Kanit{Urun: u, Surum: "v1.1.3"}, uretimUcu); err == nil || ad != "v1.1.3" {
		t.Fatalf("%q %v", ad, err)
	}
}

// Önceki sürüm main'e girmemiş bir acil düzeltmeyse not, geçmişteki en yeni sürümden başlar.
func TestSurumAcilDuzeltmedenSonra(t *testing.T) {
	for durum, olur := range map[string]bool{"diverged": true, "ahead": true, "behind": false, "identical": false, "": false} {
		y, g := surumDenemesi(t)
		g.okunan["/releases"] = append(g.okunan["/releases"].([]any), nesne{"tag_name": "v1.1.4"})
		g.okunan["/git/matching-refs/tags/v"] = append(g.okunan["/git/matching-refs/tags/v"].([]any),
			nesne{"ref": "refs/tags/v1.1.4", "object": nesne{"type": "tag", "sha": sha(98)}})
		g.okunan["/commits/v1.1.4"] = nesne{"sha": sha(99)} // Açıklamalı etiket.
		g.okunan["/compare/main..."+sha(99)] = nesne{"status": durum}
		ad, err := y.Surum(t.Context(), onayli(yayinlanan, "v1.1.4", "v1.1.5", onayliDegisiklikler), uretimUcu)
		if olur != (err == nil && ad == "v1.1.5") || !olur && len(g.yollar) != 0 {
			t.Fatalf("%q: %q %v", durum, ad, err)
		}
		if not, _ := g.govde["POST /releases"]["body"].(string); olur && (!strings.Contains(not, "compare/v1.1.4...v1.1.5") || strings.Contains(not, "#6")) {
			t.Fatalf("not:\n%s", not)
		}
	}
}

// Yayın sürerken önceki sürümler ya da kaynağın durumu değiştiyse onaylanandan başka bir sürüm açılmaz.
func TestSurumOnaydakindenFarkli(t *testing.T) {
	etiketli := func(g *sahteGitHub, ad string, n int) {
		g.okunan["/releases"] = append(g.okunan["/releases"].([]any), nesne{"tag_name": ad})
		g.okunan["/commits/"+ad] = nesne{"sha": sha(n)}
		for _, e := range []string{ad, "v1.1", "v1.2", "v1", "latest"} {
			g.etiket[e] = yayinOzeti
		}
	}
	baskaNot := onayli(yayinlanan, "v1.1.3", "v1.1.4", "### Düzeltme\n\n- ilk (#7)\n\n")
	for ad, d := range map[string]struct {
		boz  func(*sahteGitHub)
		k    akis.Kanit
		var_ bool // Kaynağın sürümü onaydaki adla zaten açık.
	}{
		"araya sürüm girdi":             {func(g *sahteGitHub) { etiketli(g, "v1.1.4", 4) }, onay, false},
		"kaynak başka adla etiketlendi": {func(g *sahteGitHub) { etiketli(g, "v1.2.0", 5) }, onay, false},
		"yalnız not farklı":             {func(*sahteGitHub) {}, baskaNot, false},
		"yalnız ad farklı":              {func(*sahteGitHub) {}, akis.Kanit{Urun: yayinlanan, Surum: "v1.2.0", SurumNotu: onay.SurumNotu}, false},
		"açık sürüm silinmiş":           {func(*sahteGitHub) {}, akis.Kanit{Urun: yayinlanan, Surum: "v1.1.4"}, false},
		"aynı sürüm elle açılmış":       {func(g *sahteGitHub) { etiketli(g, "v1.1.4", 5) }, onay, true},
	} {
		y, g := surumDenemesi(t)
		d.boz(g)
		s, err := y.Surum(t.Context(), d.k, uretimUcu)
		if temiz(t, err); len(g.yollar) != 0 || (err == nil) != d.var_ || err != nil && (s != "" || !strings.Contains(err.Error(), "onaylanandan farklı")) {
			t.Errorf("%s: %q %v, yazımlar %v", ad, s, err, g.yollar)
		}
	}
}

func TestSurumDurur(t *testing.T) {
	const ghcr = "/contents/.github/workflows/ghcr.yml"
	kosu := func(yol, olay, dal, sonuc string) func(*sahteGitHub) {
		return func(g *sahteGitHub) {
			g.kaybet = func(ad string) bool {
				if ad == "POST /releases" {
					l := g.okunan["/actions/runs"].([]any)
					k := l[len(l)-1].(nesne)
					k["path"], k["event"], k["head_branch"], k["conclusion"] = yol, olay, dal, sonuc
				}
				return false
			}
		}
	}
	for ad, d := range map[string]struct {
		boz    func(*sahteGitHub)
		acildi bool   // Release açılmış olarak döner.
		neden  string // Hatanın içinde geçer.
	}{
		"önceki sürüm yok":    {func(g *sahteGitHub) { g.okunan["/releases"] = []any{} }, false, "ilk sürüm"},
		"etiketler okunamadı": {func(g *sahteGitHub) { delete(g.okunan, "/git/matching-refs/tags/v") }, false, "okunamadı"},
		"Release'siz etiket": {func(g *sahteGitHub) {
			g.okunan["/git/matching-refs/tags/v"].([]any)[2].(nesne)["ref"] = "refs/tags/v1.1.4"
		}, false, "zaten var"},
		"taslak Release": {func(g *sahteGitHub) { g.okunan["/releases"].([]any)[3].(nesne)["tag_name"] = "v1.1.4" }, false, "zaten var"},
		"birleştirme commit'i": {func(g *sahteGitHub) {
			g.okunan["/commits"].([]any)[1].(nesne)["parents"] = []any{nesne{"sha": sha(3)}, nesne{"sha": sha(9)}}
		}, false, "tek ebeveynli"},
		"sürüm geçmişte yok": {func(g *sahteGitHub) { g.okunan["/commits"] = g.okunan["/commits"].([]any)[:1] }, false, "bulunamadı"},
		"not çok uzun": {func(g *sahteGitHub) {
			g.okunan["/commits"].([]any)[0].(nesne)["commit"].(nesne)["message"] = "fix: " + strings.Repeat("x", 60000)
		}, false, "çok uzun"},
		"sürüm akışı yok": {func(g *sahteGitHub) {
			g.okunan["/contents/.github/workflows"] = []any{nesne{"path": ".github/workflows/ghcr.yml"}}
		}, false, "sürüm akışı yok"},
		"etiketle derleyen akış": {func(g *sahteGitHub) {
			g.okunan[ghcr] = akisDosyasi(".github/workflows/ghcr.yml", "on:\n  push:\n    branches: [main]\n    tags: ['v*']\njobs: {}\n")
		}, false, "ghcr.yml"},
		"Release'le başlayan akış": {func(g *sahteGitHub) {
			g.okunan[ghcr] = akisDosyasi(".github/workflows/ghcr.yml", "'on': [workflow_dispatch, release]\njobs: {}\n")
		}, false, "ghcr.yml"},
		"sürüm akışı derliyor": {func(g *sahteGitHub) {
			g.okunan["/contents/"+surumAkisi] = akisDosyasi(surumAkisi, "on:\n  release:\n    types: [published]\njobs: {}\n")
		}, false, "surum.yml"},
		"tetiği okunamayan akış": {func(g *sahteGitHub) {
			g.okunan[ghcr] = akisDosyasi(".github/workflows/ghcr.yml", "{on: {push: {tags: ['v*']}}, jobs: {}}\n")
		}, false, "ghcr.yml"},
		"dal süzgeçsiz push": {func(g *sahteGitHub) {
			g.okunan[ghcr] = akisDosyasi(".github/workflows/ghcr.yml", "on: push\njobs:\n  branches: {}\n")
		}, false, "ghcr.yml"},
		"production değişti":   {func(g *sahteGitHub) { g.etiket["production"] = "sha256:baska" }, false, "production etiketi"},
		"Release reddedildi":   {func(g *sahteGitHub) { g.yanitla = func(ad string) (int, bool) { return 422, ad == "POST /releases" } }, false, "HTTP 422"},
		"Release bilinmiyor":   {func(g *sahteGitHub) { g.yanitla = func(ad string) (int, bool) { return 502, ad == "POST /releases" } }, false, "bilinmiyor"},
		"akış düştü":           {kosu(surumAkisi, "release", "v1.1.4", "failure"), true, "başarısız"},
		"akış başlamadı":       {kosu(surumAkisi, "release", "v1.1.3", "success"), true, "süresinde"},
		"elle başlatılan akış": {kosu(surumAkisi, "workflow_dispatch", "v1.1.4", "success"), true, "süresinde"},
		"başka akış başladı":   {kosu(".github/workflows/ghcr.yml", "push", "v1.1.4", "success"), true, "beklenmeyen"},
		"başka commit'in akışı": {func(g *sahteGitHub) {
			g.kaybet = func(ad string) bool {
				if ad == "POST /releases" {
					l := g.okunan["/actions/runs"].([]any)
					l[len(l)-1].(nesne)["head_sha"] = sha(4)
				}
				return false
			}
		}, true, "süresinde"},
		"etiket başka commit": {func(g *sahteGitHub) {
			g.kaybet = func(ad string) bool {
				if ad == "POST /releases" {
					g.okunan["/commits/v1.1.4"] = nesne{"sha": sha(4)}
				}
				return false
			}
		}, true, "commit'i göstermiyor"},
		"imaj etiketi eski": {func(g *sahteGitHub) {
			g.kaybet = func(ad string) bool {
				if ad == "POST /releases" {
					g.etiket["latest"] = "sha256:eski"
				}
				return false
			}
		}, true, "latest"},
	} {
		t.Run(ad, func(t *testing.T) {
			y, g := surumDenemesi(t)
			d.boz(g)
			ctx, iptal := context.WithCancel(t.Context())
			defer iptal()
			uyku := 0
			y.uyu = func(ctx context.Context, _ time.Duration) error {
				if uyku++; uyku > 50 {
					iptal()
				}
				return ctx.Err()
			}
			s, err := y.Surum(ctx, onay, uretimUcu)
			temiz(t, err)
			if err == nil || !strings.Contains(err.Error(), d.neden) || (s == "v1.1.4") != d.acildi || !d.acildi && s != "" {
				t.Fatalf("%q %v", s, err)
			}
		})
	}
}

// head_sha süzgeci Release'in başlattığı koşuyu göstermezse son koşularda bulunur, sonucu da oradan okunur.
func TestSurumKosusuGizli(t *testing.T) {
	for sonuc, olur := range map[string]bool{"success": true, "failure": false} {
		y, g := surumDenemesi(t)
		g.gizli = map[string]bool{sha(5): true}
		g.kaybet = func(ad string) bool {
			if l := g.okunan["/actions/runs"].([]any); ad == "POST /releases" {
				l[len(l)-1].(nesne)["conclusion"] = sonuc
			}
			return false
		}
		y.uyu = func(context.Context, time.Duration) error { return context.DeadlineExceeded }
		if ad, err := y.Surum(t.Context(), onay, uretimUcu); ad != "v1.1.4" || (err == nil) != olur || !olur && !strings.Contains(err.Error(), "başarısız") {
			t.Fatalf("%s: %q %v", sonuc, ad, err)
		}
	}
}

// Depoda çok koşu varsa sürümün koşusu son listenin dışında kalabilir. Süzgeç onu gösterir.
func TestSurumKosusuSonListedeYok(t *testing.T) {
	y, g := surumDenemesi(t)
	g.kaybet = func(ad string) bool {
		if ad == "POST /releases" {
			for range 100 {
				g.okunan["/actions/runs"] = append(g.okunan["/actions/runs"].([]any), nesne{"head_sha": sha(9), "event": "push"})
			}
		}
		return false
	}
	y.uyu = func(context.Context, time.Duration) error { return context.DeadlineExceeded }
	if ad, err := y.Surum(t.Context(), onay, uretimUcu); err != nil || ad != "v1.1.4" {
		t.Fatalf("%q %v", ad, err)
	}
}

func TestSurumYanitiKayboldu(t *testing.T) {
	y, g := surumDenemesi(t)
	g.kaybet = func(ad string) bool { return ad == "POST /releases" }
	if ad, err := y.Surum(t.Context(), onay, uretimUcu); err != nil || ad != "v1.1.4" {
		t.Fatalf("%q %v", ad, err)
	}
}
