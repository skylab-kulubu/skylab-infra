package kaynak

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
	"github.com/skylab-kulubu/skylab-infra/toplu/kapi"
	"github.com/skylab-kulubu/skylab-infra/toplu/urun"
)

const (
	eskiGoc  = "20261226040000"
	birGoc   = "20261228100000"
	ikiGoc   = "20261228110000"
	gocDizin = "db/migrations/"
)

func gitAdi(tur, icerik string) string {
	return fmt.Sprintf("%x", sha1.Sum(fmt.Appendf(nil, "%s %d\x00%s", tur, len(icerik), icerik)))
}

func adSHA(ad string) string { return gitAdi("commit", ad) }

func gocYolu(s string) string       { return gocDizin + s + "_ornek.up.sql" }
func dogrulamaYolu(s string) string { return gocDizin + s + ".verify.sql" }

func dogrulamaMetni(s string) string {
	return "SELECT CASE WHEN to_regclass('ornek_" + s + "') IS NOT NULL THEN 1 ELSE 0 END;\n"
}

// gocluOrnek bir göçlü ürünün deposunda dosyaların ve işlerin adlarıdır. goclu her ürün için aynı geçmişi bunlarla kurar.
type gocluOrnek struct {
	ad, dizin, ek, dogrulama, motor string // ek: ileri göç adının sürümden sonrası. dogrulama: <sürüm> yerinde.
	belge, belgeMetni               string
	surumler                        [3]string // Production'daki, birinci ve ikinci yeni göç.
	akislar                         []ornekAkis
}

type ornekAkis struct {
	ad, dosya string
	isler     []string // "-" ile başlayan iş atlanmıştır.
}

var skynotifyOrnegi = gocluOrnek{ad: "skynotify-backend", dizin: gocDizin, ek: "_ornek.up.sql", dogrulama: "<sürüm>.verify.sql", motor: "golang-migrate",
	belge:      "docs/database-migrations.md",
	belgeMetni: "Veritabanı imajdan büyük ve kirli\n  değilse imaj hiçbir migration uygulamadan açılır.\n", // Cümle satır ortasında bölünmüş.
	surumler:   [3]string{eskiGoc, birGoc, ikiGoc},
	akislar: []ornekAkis{{"Checks", "checks.yml", []string{"gate"}}, {"GHCR", "ghcr.yml", []string{"imaj / kanit", "imaj / sandbox"}},
		{"Migrations", "goc.yml", []string{"goc / denetim", "-sira"}}}}

func (o gocluOrnek) goc(s string) string { return o.dizin + s + o.ek }
func (o gocluOrnek) dogrulamaDosyasi(s string) string {
	return o.dizin + strings.Replace(o.dogrulama, "<sürüm>", s, 1)
}

// gocluCommit bir dalın commit'idir. Production commit'i main'dekinin ağacını taşır.
type gocluCommit struct {
	ad, konu, govde, ebeveyn string
	dosyalar                 map[string]string
}

func (c gocluCommit) agac() string {
	var b strings.Builder
	for _, y := range slices.Sorted(maps.Keys(c.dosyalar)) {
		fmt.Fprintln(&b, y, gitAdi("blob", c.dosyalar[y]))
	}
	return gitAdi("tree", b.String())
}

// goclu, göçlü ürünün deposu, koşuları, raporları ve bu deponun dağıtım kayıtlarıdır. main: m0 ve m1 production'da, m2
// birinci, m3 ikinci göçü ekler. production: hattın dışında yapılmış tek yayın (m1).
type goclu struct {
	t                *testing.T
	o                gocluOrnek
	main, production []gocluCommit // Eskiden yeniye.
	raporlar         map[string]map[string]any
	kayitlar         map[int64]string  // Koşu → ajanın yazdığı son durum.
	ikinciDeneme     map[int64]string  // Koşu → yeniden denemesinin kaydındaki durum.
	ekIs             map[string]string // Commit → main koşusunun ilk akışında fazladan duran iş.
	baskaKayit       int               // Bu ürünün kayıtlarından yeni, başka yayınların kayıtları.
	migrations       string            // Migrations koşusunun sonucu.
	yapitlar         []map[string]any  // Boşsa her commit'in tek raporu.
	kosan, etiketli  string
	istekler         int
	bozDosya         string
	kes              func(*http.Request) bool // Doğru döndüğü istek ağ hatasıyla düşer.
}

func yeniDosyalar(o map[string]string, ek ...string) map[string]string {
	d := maps.Clone(o)
	for i := 0; i < len(ek); i += 2 {
		d[ek[i]] = ek[i+1]
	}
	return d
}

func yeniGoclu(t *testing.T) *goclu { return yeniOrnek(t, skynotifyOrnegi) }

func yeniOrnek(t *testing.T, o gocluOrnek) *goclu {
	eski, bir, iki := o.surumler[0], o.surumler[1], o.surumler[2]
	m0 := map[string]string{"main.go": "0", o.belge: o.belgeMetni, o.goc(eski): "SELECT 0;"}
	if o.motor == "golang-migrate" {
		m0[o.dizin+"embed.go"], m0[o.dizin+eski+"_ornek.down.sql"] = "package migrations", "SELECT 1;"
	}
	m1 := yeniDosyalar(m0, "main.go", "1")
	m2 := yeniDosyalar(m1, o.goc(bir), "ALTER TABLE mail_queue ADD COLUMN a int;", o.dogrulamaDosyasi(bir), dogrulamaMetni(bir))
	m3 := yeniDosyalar(m2, o.goc(iki), "CREATE INDEX CONCURRENTLY b ON mail_queue (a);", o.dogrulamaDosyasi(iki), dogrulamaMetni(iki))
	g := &goclu{t: t, o: o, migrations: "success", etiketli: "goc-incelendi", raporlar: map[string]map[string]any{}, kayitlar: map[int64]string{}}
	for i, d := range []map[string]string{m0, m1, m2, m3} {
		c := gocluCommit{ad: fmt.Sprintf("m%d", i), konu: fmt.Sprintf("feat: örnek %d (#%d)", i, 9+i), dosyalar: d}
		if i > 0 {
			c.ebeveyn = fmt.Sprintf("m%d", i-1)
		}
		g.main = append(g.main, c)
	}
	g.yayinla("Yayın", "m1", "27 Aralık")
	return g
}

func (g *goclu) commit(ad string) gocluCommit {
	for _, c := range slices.Concat(g.main, g.production) {
		if c.ad == ad {
			return c
		}
	}
	g.t.Fatalf("commit yok: %s", ad)
	return gocluCommit{}
}

// yayinla production'a main'deki bir commit'in ağacını koyar. O ana dek yazılmamış raporlar önceki production'a göredir.
func (g *goclu) yayinla(ne, kaynak, iz string) {
	g.raporla()
	c := gocluCommit{ad: fmt.Sprintf("p%d", len(g.production)+1), dosyalar: g.commit(kaynak).dosyalar,
		konu:  fmt.Sprintf("%s: main (0000000) production'a — %s #1 (toplu %s) (#%d)", ne, g.o.ad, iz, 100+len(g.production)),
		govde: "Kaynak " + adSHA(kaynak) + ", ağaç " + g.commit(kaynak).agac() + "."}
	if n := len(g.production); n > 0 {
		c.ebeveyn = g.production[n-1].ad
	}
	g.production = append(g.production, c)
}

// raporla raporu olmayan main commit'lerine bugünkü production'a göre yeşil rapor yazar.
func (g *goclu) raporla() {
	uretim := map[string]string{}
	if n := len(g.production); n > 0 {
		uretim = g.production[n-1].dosyalar
	}
	for _, c := range g.main {
		if g.raporlar[c.ad] != nil || len(g.production) == 0 {
			continue
		}
		liste := []any{}
		for _, y := range slices.Sorted(maps.Keys(c.dosyalar)) {
			s, ileri := strings.CutSuffix(strings.TrimPrefix(y, g.o.dizin), g.o.ek)
			if _, var_ := uretim[y]; var_ || !ileri {
				continue
			}
			x := map[string]any{"surum": s, "dosya": y, "sha256": sha256Metin(c.dosyalar[y]), "kilit": []string{"mail_queue"}, "kilit_hatasi": nil,
				"lint": map[string]any{"sonuc": "gecti", "ihlaller": []any{}, "istisnalar": []any{}, "istisna_hatalari": []any{}}, "dogrulama": nil, "pr_degisti": false}
			if m, var_ := c.dosyalar[g.o.dogrulamaDosyasi(s)]; var_ {
				x["dogrulama"] = map[string]any{"dosya": g.o.dogrulamaDosyasi(s), "sha256": sha256Metin(m), "sonuc": "gecti", "hata": nil}
			}
			liste = append(liste, x)
		}
		g.raporlar[c.ad] = map[string]any{"surum": 1, "depo": "skylab-kulubu/" + g.o.ad, "olay": "push", "deneme": nil, "bas_sha": adSHA(c.ad),
			"motor": g.o.motor, "dizin": strings.TrimSuffix(g.o.dizin, "/"), "goc_listesi": liste, "sonuc": "gecti",
			"degismezlik": map[string]any{"sonuc": "gecti", "hatalar": []any{}}, "sira": map[string]any{"sonuc": "gecti", "hatalar": []any{}}}
	}
}

func (g *goclu) rapor(ad, surum string) map[string]any {
	for _, x := range g.raporlar[ad]["goc_listesi"].([]any) {
		if x.(map[string]any)["surum"] == surum {
			return x.(map[string]any)
		}
	}
	g.t.Fatalf("%s raporunda %s yok", ad, surum)
	return nil
}

func sha256Metin(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func (g *goclu) RoundTrip(r *http.Request) (*http.Response, error) {
	g.istekler++
	if g.kes != nil && g.kes(r) {
		return nil, errors.New("ham hata")
	}
	if r.Method != http.MethodGet || r.Body != nil {
		g.t.Errorf("yazan istek: %s %s", r.Method, r.URL.Path)
	}
	if r.URL.Host == "yapit.example" { // İmzalı adrese jeton gitmez.
		if r.Header.Get("Authorization") != "" {
			g.t.Error("jeton yapıt deposuna gitti")
		}
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		w, _ := z.Create("goc-denetimi.json")
		_ = json.NewEncoder(w).Encode(g.raporlar[strings.TrimPrefix(r.URL.Path, "/")])
		z.Close()
		return &http.Response{StatusCode: 200, Body: io.NopCloser(&b), Header: http.Header{}}, nil
	}
	if r.URL.Host != "api.github.com" || r.Header.Get("Authorization") != "Bearer deneme" {
		g.t.Errorf("beklenmeyen adres %s", r.URL.Host)
	}
	if yol, ok := strings.CutPrefix(r.URL.Path, "/repos/skylab-kulubu/skylab-infra"); ok {
		sayfa, _ := strconv.Atoi(r.URL.Query().Get("page"))
		return g.platform(yol, sayfa)
	}
	yol, _ := strings.CutPrefix(r.URL.Path, "/repos/skylab-kulubu/"+g.o.ad)
	q := r.URL.Query()
	parca := strings.Split(strings.TrimPrefix(yol, "/"), "/")
	switch {
	case yol == "/branches/main":
		return yanit(map[string]any{"name": "main", "commit": g.gitCommit(g.main[len(g.main)-1])})
	case yol == "/branches/production":
		return yanit(map[string]any{"name": "production", "commit": g.gitCommit(g.production[len(g.production)-1])})
	case yol == "/commits":
		for _, dal := range [][]gocluCommit{g.main, g.production} {
			if i := slices.IndexFunc(dal, func(c gocluCommit) bool { return adSHA(c.ad) == q.Get("sha") }); i >= 0 {
				l := []any{}
				for ; i >= 0; i-- {
					l = append(l, g.gitCommit(dal[i]))
				}
				return yanit(l)
			}
		}
	case parca[0] == "git" && parca[1] == "trees":
		for _, c := range slices.Concat(g.main, g.production) {
			if c.agac() == parca[2] {
				l := []any{map[string]any{"path": strings.TrimSuffix(g.o.dizin, "/"), "type": "tree", "sha": adSHA("dizin")}}
				for _, y := range slices.Sorted(maps.Keys(c.dosyalar)) {
					l = append(l, map[string]any{"path": y, "type": "blob", "sha": gitAdi("blob", c.dosyalar[y])})
				}
				return yanit(map[string]any{"sha": parca[2], "truncated": false, "tree": l})
			}
		}
	case parca[0] == "git" && parca[1] == "blobs":
		for _, c := range g.main {
			for y, m := range c.dosyalar {
				if gitAdi("blob", m) == parca[2] {
					if y == g.bozDosya {
						m += " "
					}
					return yanit(map[string]any{"sha": parca[2], "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(m)) + "\n"})
				}
			}
		}
	case yol == "/git/matching-refs/tags/v":
		return yanit([]any{map[string]any{"ref": "refs/tags/v1.0.0", "object": map[string]any{"type": "commit", "sha": adSHA("m0")}}})
	case yol == "/releases":
		return yanit([]any{map[string]any{"tag_name": "v1.0.0"}})
	case parca[0] == "pulls" || parca[0] == "issues":
		return g.pr(parca)
	case parca[0] == "commits":
		l := []any{} // PR'ın tek commit'i bütün göçlere dokunmuş sayılır.
		for _, c := range g.main {
			for y := range c.dosyalar {
				l = append(l, map[string]any{"filename": y})
			}
		}
		return yanit(map[string]any{"files": l})
	case yol == "/actions/runs":
		return g.kosular(q.Get("head_sha"))
	case parca[0] == "actions" && parca[1] == "runs" && parca[3] == "attempts":
		return g.isler(parca[2])
	case parca[0] == "actions" && parca[1] == "runs" && parca[3] == "artifacts":
		ad := g.kosununu(parca[2])
		l := g.yapitlar
		if l == nil {
			l = []map[string]any{{"id": 7, "name": "goc-denetimi", "expired": false}}
		}
		sonuc := []any{}
		for _, y := range l {
			y = maps.Clone(y)
			y["workflow_run"] = map[string]any{"id": json.Number(parca[2]), "head_sha": adSHA(ad)}
			y["id"] = y["id"].(int)*100 + int(ad[1]-'0')
			sonuc = append(sonuc, y)
		}
		return yanit(map[string]any{"artifacts": sonuc})
	case parca[0] == "actions" && parca[1] == "artifacts":
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"https://yapit.example/m" + parca[2][len(parca[2])-1:]}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	return nil, fmt.Errorf("beklenmeyen istek %s", r.URL)
}

func (g *goclu) gitCommit(c gocluCommit) map[string]any {
	p := []any{}
	if c.ebeveyn != "" {
		p = append(p, map[string]any{"sha": adSHA(c.ebeveyn)})
	}
	return map[string]any{"sha": adSHA(c.ad), "parents": p,
		"commit": map[string]any{"tree": map[string]any{"sha": c.agac()}, "message": c.konu + "\n\n" + c.govde}}
}

func (g *goclu) pr(parca []string) (*http.Response, error) {
	var i int
	fmt.Sscan(parca[1], &i)
	c := g.commit(fmt.Sprintf("m%d", i-9))
	onceki := g.commit(c.ebeveyn)
	etiketler, olaylar := []any{}, []any{}
	if g.etiketli != "" {
		e := map[string]any{"name": g.etiketli}
		etiketler = append(etiketler, e)
		olaylar = append(olaylar, map[string]any{"event": "labeled", "label": e, "actor": map[string]any{"login": "ornekekip"}, "created_at": "2026-12-28T12:00:00Z"})
	}
	dosyalar := []any{}
	for _, y := range slices.Sorted(maps.Keys(c.dosyalar)) {
		if onceki.dosyalar[y] != c.dosyalar[y] {
			dosyalar = append(dosyalar, map[string]any{"filename": y, "status": "added"})
		}
	}
	switch parca[len(parca)-1] {
	case "events":
		return yanit(olaylar)
	case "files":
		return yanit(dosyalar)
	case "commits":
		return yanit([]any{map[string]any{"sha": adSHA("pr"), "commit": map[string]any{"committer": map[string]any{"date": "2026-12-28T10:00:00Z"}}}})
	}
	return yanit(map[string]any{"number": i, "merge_commit_sha": adSHA(c.ad), "merged": true, "merged_by": map[string]any{"login": "ornekekip"},
		"user": map[string]any{"login": "ornekekip"}, "base": map[string]any{"ref": "main", "repo": map[string]any{"full_name": "skylab-kulubu/" + g.o.ad}},
		"head": map[string]any{"sha": adSHA("pr")}, "labels": etiketler, "body": "", "changed_files": len(dosyalar)})
}

// kosununu koşu numarasından commit'i bulur: m2'nin koşuları 31, 32 ve 33'tür.
func (g *goclu) kosununu(id string) string { return fmt.Sprintf("m%d", id[0]-'1') }

func (g *goclu) kosular(sha string) (*http.Response, error) {
	l := []any{}
	for _, c := range g.main {
		if adSHA(c.ad) != sha {
			continue
		}
		i := int(c.ad[1] - '0')
		for j, a := range g.o.akislar {
			sonuc := "success"
			if a.ad == "Migrations" {
				if sonuc = g.migrations; sonuc == "" {
					continue
				}
			}
			l = append(l, map[string]any{"id": (i+1)*10 + j + 1, "run_number": i + 1, "run_attempt": 1, "name": a.ad,
				"path":     ".github/workflows/" + a.dosya,
				"head_sha": sha, "head_branch": "main", "event": "push", "status": "completed", "conclusion": sonuc,
				"repository": map[string]any{"full_name": "skylab-kulubu/" + g.o.ad}, "head_repository": map[string]any{"full_name": "skylab-kulubu/" + g.o.ad}})
		}
	}
	return yanit(map[string]any{"total_count": len(l), "workflow_runs": l})
}

func (g *goclu) isler(id string) (*http.Response, error) {
	l := []any{}
	isler := slices.Clone(g.o.akislar[id[len(id)-1]-'1'].isler)
	if ek := g.ekIs[g.kosununu(id)]; ek != "" && id[len(id)-1] == '1' {
		isler = append(isler, ek)
	}
	for i, ad := range isler {
		sonuc := "success"
		if kalan, atlandi := strings.CutPrefix(ad, "-"); atlandi {
			ad, sonuc = kalan, "skipped"
		}
		l = append(l, map[string]any{"id": json.Number(fmt.Sprintf("%s%d", id, i)), "run_id": json.Number(id), "run_attempt": 1, "head_sha": adSHA(g.kosununu(id)),
			"name": ad, "status": "completed", "conclusion": sonuc})
	}
	return yanit(map[string]any{"total_count": len(l), "jobs": l})
}

func (g *goclu) platform(yol string, sayfa int) (*http.Response, error) {
	if yol == "/deployments" {
		// En yeni önce, sayfada 100. Başka ürünlerin kayıtları (baskaKayit) aradadır.
		l := []any{}
		kayit := func(id, kosu, deneme int64) {
			l = append(l, map[string]any{"id": id, "creator": map[string]any{"login": "skylab-release[bot]", "type": "Bot"},
				"payload": map[string]any{"surum": 1, "kosu": kosu, "deneme": deneme, "plan_sha256": strings.Repeat("a", 64)}})
		}
		for i := range g.baskaKayit {
			kayit(int64(1_000_000-i), int64(500_000-i), 1)
		}
		for _, k := range slices.Backward(slices.Sorted(maps.Keys(g.kayitlar))) {
			if g.ikinciDeneme[k] != "" {
				kayit(k*10+1, k, 2)
			}
			kayit(k*10, k, 1)
		}
		bas := (sayfa - 1) * 100
		return yanit(l[min(bas, len(l)):min(bas+100, len(l))])
	}
	for k, durum := range g.ikinciDeneme {
		if yol == fmt.Sprintf("/deployments/%d/statuses", k*10+1) {
			return yanit([]any{map[string]any{"state": durum, "creator": map[string]any{"login": "skylab-deployer[bot]", "type": "Bot"}}})
		}
	}
	for k, durum := range g.kayitlar {
		if yol == fmt.Sprintf("/deployments/%d/statuses", k*10) {
			return yanit([]any{map[string]any{"state": durum, "creator": map[string]any{"login": "skylab-deployer[bot]", "type": "Bot"}},
				map[string]any{"state": "in_progress", "creator": map[string]any{"login": "skylab-release[bot]", "type": "Bot"}}})
		}
	}
	return nil, errors.New("beklenmeyen istek " + yol)
}

func (g *goclu) Ozet(_ context.Context, _, etiket string) (string, error) {
	return "sha256:" + sha256Metin(etiket), nil
}
func (g *goclu) Dogrula(context.Context, string, string) error { return nil }
func (g *goclu) Saglik(_ context.Context, adres string) (int, error) {
	if adres == "" {
		g.t.Error("sandbox'ı olmayan ürünün sağlığı okundu")
	}
	return http.StatusNoContent, nil
}
func (g *goclu) Derleme(context.Context, string) (string, error) {
	g.t.Error("derleme işareti olmayan ürünün sayfası okundu")
	return "", errors.New("yok")
}

func gocluIstek(kaynak string) akis.Girdi {
	return akis.Girdi{Kosu: 950, Deneme: 1, KaynakCommit: strings.Repeat("f", 40), AjanSurumu: akis.AjanSurumu, Gercek: true,
		Urunler: []akis.Istek{{Ad: "skynotify-backend", KaynakSHA: adSHA(kaynak)}}, Ekip: []string{"ornekekip"}, Simdi: time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)}
}

func (g *goclu) hazirla(i akis.Girdi) (akis.Cikti, *plan.Gocler, error) {
	g.raporla()
	i.Urunler[0].Ad = g.o.ad
	u, _ := urun.Bul(g.o.ad)
	o := Yeni("deneme", u)
	o.tasiyici, o.dis = g, g
	c, err := akis.Hazirla(g.t.Context(), i, o)
	if err != nil {
		return c, nil, err
	}
	p, err := plan.Ayristir(c.Plan)
	if err != nil {
		g.t.Fatal(err)
	}
	return c, p.Urunler[0].Gocler, nil
}

func surumler(l []plan.Goc) string {
	var s []string
	for _, x := range l {
		ad := x.Surum
		if x.KaynaktaYok {
			ad += "-"
		}
		s = append(s, ad)
	}
	return strings.Join(s, " ")
}

func TestGocListesi(t *testing.T) {
	for ad, d := range map[string]struct {
		kaynak                  string
		boz                     func(*goclu, *akis.Girdi)
		son, yeni, arada, taban string
		yok                     []string // Onay metninde olmaması gereken.
		var_                    []string
		enCokIstek              int
	}{
		"iki yeni göç": {kaynak: "m3", son: eskiGoc, yeni: birGoc + " " + ikiGoc,
			var_: []string{birGoc + "_ornek.up.sql", "kendiliğinden dönmez", "lint geçti", "`mail_queue`"}, enCokIstek: 45},
		"yalnız ilk göç": {kaynak: "m2", son: eskiGoc, yeni: birGoc, yok: []string{ikiGoc}},
		"göç yok": {kaynak: "m1", son: eskiGoc, boz: func(g *goclu, _ *akis.Girdi) {
			g.production[0].dosyalar = g.commit("m0").dosyalar
		}, var_: []string{"Göç yok", "ajan önceki özete döner"}},
		"önceki yayın sunucuda doğrulanmış": {kaynak: "m3", son: birGoc, yeni: ikiGoc, boz: func(g *goclu, _ *akis.Girdi) {
			g.yayinla("Yayın", "m2", "900")
			g.kayitlar[900] = "success"
		}},
		"önceki yayın yarım kalmış": {kaynak: "m3", son: birGoc, yeni: ikiGoc, arada: birGoc, taban: eskiGoc, boz: func(g *goclu, _ *akis.Girdi) {
			g.yayinla("Yayın", "m2", "900")
			g.kayitlar[900] = "failure"
		}, var_: []string{"sunucuda doğrulanmadı"}},
		// İkinci deneme aynı koşu numarasını taşır. İlkinin başarısı onu doğrulamaz.
		"aynı koşunun ikinci denemesi yarım kalmış": {kaynak: "m3", son: birGoc, yeni: ikiGoc, arada: birGoc, taban: eskiGoc, boz: func(g *goclu, _ *akis.Girdi) {
			g.yayinla("Yayın", "m2", "900")
			g.kayitlar[900], g.ikinciDeneme = "success", map[int64]string{900: "failure"}
		}},
		"kayıt başka ürünlerin 250 kaydının gerisinde": {kaynak: "m3", son: birGoc, yeni: ikiGoc, boz: func(g *goclu, _ *akis.Girdi) {
			g.yayinla("Yayın", "m2", "900")
			g.kayitlar[900], g.baskaKayit = "success", 250
		}},
		// Veritabanı ilk yayının son göçünde kalır, aradaki iki yayın doğrulanmış olsa da.
		"büyük yayın, geri alma, küçük yayın": {kaynak: "m3", son: birGoc, arada: ikiGoc + "-", taban: birGoc, boz: func(g *goclu, _ *akis.Girdi) {
			// İkinci göç m4'e kayar, m3 göç taşımaz.
			m3, m4 := &g.main[len(g.main)-1], g.commit("m3")
			m4.ad, m4.konu, m4.ebeveyn = "m4", "feat: örnek 4 (#13)", "m3"
			m3.dosyalar = yeniDosyalar(g.commit("m2").dosyalar, "main.go", "göçsüz")
			g.main = append(g.main, m4)
			g.yayinla("Yayın", "m4", "900")
			g.yayinla("Geri alma", "m1", "901")
			g.yayinla("Yayın", "m2", "902")
			g.kayitlar[900], g.kayitlar[901], g.kayitlar[902] = "success", "success", "success"
		}},
		"önceki yayının kaydı yok": {kaynak: "m3", son: birGoc, yeni: ikiGoc, arada: birGoc, taban: eskiGoc, boz: func(g *goclu, _ *akis.Girdi) {
			g.yayinla("Yayın", "m2", "900")
		}},
		"geri alma": {kaynak: "m2", son: ikiGoc, boz: func(g *goclu, i *akis.Girdi) {
			g.yayinla("Yayın", "m3", "28 Aralık")
			i.GeriAl, g.migrations, g.etiketli = true, "", ""
		}, var_: []string{"Göç yok", "Göçler geri alınmaz"}},
		"yarım yayından geri alma": {kaynak: "m1", son: birGoc, arada: birGoc + "-", taban: eskiGoc, boz: func(g *goclu, i *akis.Girdi) {
			g.yayinla("Yayın", "m2", "900")
			i.GeriAl = true
		}, var_: []string{"bu kaynakta yok"}},
		"geri alınmış daldan ilk göçe": {kaynak: "m2", son: eskiGoc, yeni: birGoc, arada: ikiGoc + "-", taban: eskiGoc, boz: func(g *goclu, _ *akis.Girdi) {
			g.yayinla("Yayın", "m3", "900")
			g.yayinla("Geri alma", "m1", "901")
			g.kayitlar[900], g.kayitlar[901] = "failure", "success"
		}},
		// Dal geri alınmış, göçler veritabanında duruyor: aynı göçler kaynakta yeniden "yeni" görünür.
		"geri alınmış daldan ileri": {kaynak: "m3", son: eskiGoc, yeni: birGoc + " " + ikiGoc, boz: func(g *goclu, _ *akis.Girdi) {
			g.yayinla("Yayın", "m3", "900")
			g.yayinla("Geri alma", "m1", "901")
			g.kayitlar[900], g.kayitlar[901] = "failure", "success"
			delete(g.raporlar, "m3") // Kaynağın denetimi yeniden koştu, production geride.
		}},
		"geri alınmış daldan daha geriye": {kaynak: "m0", son: eskiGoc, arada: birGoc + "- " + ikiGoc + "-", taban: eskiGoc, boz: func(g *goclu, i *akis.Girdi) {
			g.yayinla("Yayın", "m3", "900")
			g.yayinla("Geri alma", "m1", "901")
			g.kayitlar[900], g.kayitlar[901] = "failure", "success"
			i.GeriAl = true
		}},
	} {
		t.Run(ad, func(t *testing.T) {
			g := yeniGoclu(t)
			// m0'ın PR'ı yoktur; geri almada hedefin PR'ı okunur.
			g.main = append([]gocluCommit{{ad: "m9", konu: "ilk", dosyalar: map[string]string{gocYolu(eskiGoc): "SELECT 0;"}}}, g.main...)
			g.main[1].ebeveyn = "m9"
			i := gocluIstek(d.kaynak)
			if d.boz != nil {
				d.boz(g, &i)
			}
			c, p, err := g.hazirla(i)
			if err != nil {
				t.Fatalf("%v (%v)", err, errors.Unwrap(err))
			}
			if p.ProductionSon != d.son || surumler(p.Yeni) != d.yeni || surumler(p.Arada) != d.arada || p.Taban != d.taban || !p.OncekiAcilir {
				t.Fatalf("son %s, yeni %q, arada %q, taban %s, önceki açılır %v", p.ProductionSon, surumler(p.Yeni), surumler(p.Arada), p.Taban, p.OncekiAcilir)
			}
			for _, x := range p.Yeni {
				if x.Dogrulama != dogrulamaMetni(x.Surum) || x.SHA256 != sha256Metin(g.commit("m3").dosyalar[gocYolu(x.Surum)]) || !slices.Equal(x.Kilit, []string{"mail_queue"}) || x.Agir {
					t.Errorf("göç %+v", x)
				}
			}
			for _, x := range d.var_ {
				if !strings.Contains(c.OnayMetni, x) {
					t.Errorf("onay metninde %q yok:\n%s", x, c.OnayMetni)
				}
			}
			for _, x := range d.yok {
				if strings.Contains(string(c.Plan), x) {
					t.Errorf("planda %q var", x)
				}
			}
			if d.enCokIstek > 0 && g.istekler > d.enCokIstek {
				t.Errorf("%d istek", g.istekler)
			}
		})
	}
}

func TestGocKanitiEksikseDurur(t *testing.T) {
	type n = map[string]any
	for ad, d := range map[string]struct {
		boz   func(*goclu)
		kapi  kapi.Kapi
		neden string
	}{
		"denetim koşmamış":         {func(g *goclu) { g.migrations = "" }, kapi.Test, ""},
		"denetim kırmızı":          {func(g *goclu) { g.migrations = "failure" }, kapi.Goc, "yeşil değil"},
		"rapor yok":                {func(g *goclu) { g.yapitlar = []n{} }, kapi.Goc, "Rapor yok ya da süresi dolmuş"},
		"raporun süresi dolmuş":    {func(g *goclu) { g.yapitlar = []n{{"id": 7, "name": "goc-denetimi", "expired": true}} }, kapi.Goc, "Rapor yok ya da süresi dolmuş"},
		"başka yapıt":              {func(g *goclu) { g.yapitlar = []n{{"id": 7, "name": "baska", "expired": false}} }, kapi.Goc, "Rapor yok ya da süresi dolmuş"},
		"rapor kırmızı":            {func(g *goclu) { g.raporlar["m3"]["sonuc"] = "kaldi" }, kapi.Goc, "Denetim geçmemiş"},
		"rapor başka commit'in":    {func(g *goclu) { g.raporlar["m3"]["bas_sha"] = adSHA("m2") }, kapi.Goc, "Rapor o commit'in değil"},
		"rapor PR'dan":             {func(g *goclu) { g.raporlar["m3"]["olay"] = "pull_request" }, kapi.Goc, "Rapor o commit'in değil"},
		"rapor başka depodan":      {func(g *goclu) { g.raporlar["m3"]["depo"] = "skylab-kulubu/baska" }, kapi.Goc, "Rapor o commit'in değil"},
		"rapor deneme":             {func(g *goclu) { g.raporlar["m3"]["deneme"] = "sahne" }, kapi.Goc, "Rapor o commit'in değil"},
		"rapor biçimi yeni":        {func(g *goclu) { g.raporlar["m3"]["surum"] = 2 }, kapi.Goc, "Rapor o commit'in değil"},
		"göç raporda yok":          {func(g *goclu) { g.raporlar["m3"]["goc_listesi"] = []any{} }, kapi.Goc, "Göç 20261228100000: göç denetiminin raporunda yok"},
		"göç rapordakinden farklı": {func(g *goclu) { g.rapor("m3", ikiGoc)["sha256"] = strings.Repeat("0", 64) }, kapi.Goc, "gördüğü dosya değil"},
		"kilit başlığı hatalı":     {func(g *goclu) { g.rapor("m3", ikiGoc)["kilit_hatasi"] = "boş" }, kapi.Goc, "denetiminden geçmemiş"},
		"doğrulama dosyası yok":    {func(g *goclu) { delete(g.main[3].dosyalar, dogrulamaYolu(ikiGoc)); delete(g.raporlar, "m3") }, kapi.Goc, "Göç 20261228110000: doğrulama dosyası (<sürüm>.verify.sql) yok"},
		"doğrulama denetlenmemiş":  {func(g *goclu) { g.rapor("m3", ikiGoc)["dogrulama"] = nil }, kapi.Goc, "doğrulama dosyası (<sürüm>.verify.sql) yok"},
		"doğrulama kalmış":         {func(g *goclu) { g.rapor("m3", ikiGoc)["dogrulama"].(n)["sonuc"] = "kaldi" }, kapi.Goc, "geçen dosya değil"},
		"doğrulama başka metin": {func(g *goclu) {
			g.rapor("m3", ikiGoc)["dogrulama"].(n)["sha256"] = strings.Repeat("0", 64)
		}, kapi.Goc, "geçen dosya değil"},
		"içerik git nesnesi değil": {func(g *goclu) { g.bozDosya = dogrulamaYolu(ikiGoc) }, kapi.Goc, "GitHub'dan okunamadı"},
		"production'daki göç değişmiş": {func(g *goclu) {
			g.main[3].dosyalar[gocYolu(eskiGoc)] = "SELECT 2;"
		}, kapi.Goc, "production'a çıktıktan sonra değişmiş"},
		"production'daki göç silinmiş": {func(g *goclu) { delete(g.main[3].dosyalar, gocYolu(eskiGoc)) }, kapi.Goc, "kaynakta yok"},
		"tanınmayan göç dosyası":       {func(g *goclu) { g.main[3].dosyalar[gocDizin+"elle.sql"] = "SELECT 1;" }, kapi.Goc, "adı kurala uymayan"},
		"eski imajın yeni şemayla açıldığı yazmıyor": {func(g *goclu) {
			g.production[0].dosyalar = yeniDosyalar(g.production[0].dosyalar, "docs/database-migrations.md", "Başka.")
			g.main[1].dosyalar = g.production[0].dosyalar
		}, kapi.Goc, "göç belgesi bunu söylemiyor"},
		"yarım yayından önceki imajın yeni şemayla açıldığı yazmıyor": {func(g *goclu) {
			g.production[0].dosyalar = yeniDosyalar(g.production[0].dosyalar, "docs/database-migrations.md", "Başka.")
			g.main[1].dosyalar = g.production[0].dosyalar
			g.yayinla("Yayın", "m2", "900")
		}, kapi.Goc, "göç belgesi bunu söylemiyor"},
		"production'ın geçmişi çok geride doğrulanmış": {func(g *goclu) {
			for i := range enCokYayin {
				g.yayinla("Yayın", "m1", fmt.Sprint(900+i))
			}
		}, kapi.Goc, "son 20 yayınının"},
		"göç incelenmemiş": {func(g *goclu) { g.etiketli = "" }, kapi.Etiket, ""},
		"production'dakinden eski numara": {func(g *goclu) {
			for _, c := range g.main[2:] {
				c.dosyalar[gocYolu("20261220000000")], c.dosyalar[dogrulamaYolu("20261220000000")] = "SELECT 3;", dogrulamaMetni("20261220000000")
			}
			clear(g.raporlar)
		}, kapi.Goc, "eski numaralı"},
	} {
		t.Run(ad, func(t *testing.T) {
			g := yeniGoclu(t)
			g.raporla()
			d.boz(g)
			g.raporla()
			u, _ := urun.Bul("skynotify-backend")
			o := Yeni("deneme", u)
			o.tasiyici, o.dis = g, g
			k, err := o.Oku(t.Context(), gocluIstek("m3"))
			if err == nil || k != nil || kapi.Bul(err) != d.kapi {
				t.Fatalf("hata %v, kapı %q", err, kapi.Adi(err))
			}
			_, _, err = g.hazirla(gocluIstek("m3"))
			if err == nil {
				t.Fatal("plan hazırlandı")
			}
			if d.kapi != kapi.Goc {
				return
			}
			// Ekranda neden ve ne yapılacağı yazar. Ayrıntı isteyenin okuyacağı ham hata yazmaz.
			_, neden, _ := strings.Cut(err.Error(), "(duran kapı: göç). ")
			if !strings.Contains(neden, d.neden) || d.neden == "" || strings.Count(neden, ". ") < 1 || strings.Contains(neden, "HTTP") {
				t.Errorf("neden %q", neden)
			}
		})
	}
}

// Göç birkaç raporda aranır. Hiçbirinde yoksa ileti, göçü taşıması beklenen raporun nedenini ve ona göre yapılacak işi söyler.
func TestGocNedeniDogruIsiSoyler(t *testing.T) {
	const (
		gecici = "Geçici olabilir, iş akışı yeniden başlatılır."
		kosu   = "Migrations koşusu yeniden çalıştırılır (GitHub buna ilk koşudan sonra 30 gün izin verir)"
	)
	yarim := func(g *goclu) {
		g.yayinla("Yayın", "m2", "900")
		g.kayitlar[900] = "failure"
	}
	listesiz := func(g *goclu, adlar ...string) {
		for _, ad := range adlar {
			g.raporlar[ad]["goc_listesi"] = []any{}
		}
	}
	for ad, d := range map[string]struct {
		kaynak, yasak string
		geriAl        bool
		boz           func(*goclu)
		neden         string
	}{
		"kaynağın raporu inmiyor": {kaynak: "m3", boz: func(g *goclu) {
			g.kes = func(r *http.Request) bool { return r.URL.Host == "yapit.example" }
		}, neden: "Kaynağın göç denetimi raporu okunamadı. " + gecici},
		"kaynağın raporunda yok": {kaynak: "m3", boz: func(g *goclu) { listesiz(g, "m3") },
			neden: "Göç " + birGoc + ": göç denetiminin raporunda yok. Kaynağın " + kosu + " ya da main'in daha yeni bir commit'i seçilir."},
		"geri almada yarım yayının raporu inmiyor": {kaynak: "m1", geriAl: true, boz: func(g *goclu) {
			yarim(g)
			g.kes = func(r *http.Request) bool { return r.URL.Host == "yapit.example" }
		}, neden: "Göç " + birGoc + ": onu çıkaran yayının göç denetimi raporu okunamadı. " + gecici},
		"yarım yayının göçü raporlarda yok": {kaynak: "m3", boz: func(g *goclu) {
			yarim(g)
			listesiz(g, "m2")
			g.raporlar["m3"]["goc_listesi"] = g.raporlar["m3"]["goc_listesi"].([]any)[1:]
		}, neden: "Göç " + birGoc + ": göç denetiminin raporunda yok. Göç production dalında olduğu için yeniden koşulan rapora girmez. " +
			"Bu yayın elle yapılır (toplu/README.md, Yarıda kalan yayın)."},
		"geri alınmış yayının göçü raporlarda yok": {kaynak: "m2", boz: func(g *goclu) {
			g.yayinla("Yayın", "m3", "900")
			g.yayinla("Geri alma", "m1", "901")
			g.kayitlar[900], g.kayitlar[901] = "success", "success"
			listesiz(g, "m3")
		}, neden: "Göç " + ikiGoc + ": göç denetiminin raporunda yok. Göçü çıkaran yayının kaynağındaki " + kosu + "."},
		"yasak göçte main ucunun koşusu okunamıyor": {kaynak: "m2", yasak: ikiGoc, boz: func(g *goclu) {
			g.kes = func(r *http.Request) bool { return r.URL.Query().Get("head_sha") == adSHA("m3") }
		}, neden: "Yasak göç " + ikiGoc + ": main ucunun göç denetimi raporu okunamadı. " + gecici},
		"yasak göçte main ucu denetimden geçmemiş": {kaynak: "m2", yasak: ikiGoc, boz: func(g *goclu) { g.raporlar["m3"]["sonuc"] = "kaldi" },
			neden: "Yasak göç " + ikiGoc + ": main ucunun göç denetimi raporu okunamadı. Denetim geçmemiş. Migrations koşusunun özetindeki hata düzeltilir."},
		"göç PR'ının commit'leri okunamıyor": {kaynak: "m2", boz: func(g *goclu) {
			g.kes = func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/pulls/11/commits") }
		}, neden: "#11 göç dosyası değiştiriyor ama göçün son commit'i okunamadı. İş akışı yeniden başlatılır."},
		"yasak göç main'de yok": {kaynak: "m2", yasak: "20270101000000",
			neden: "Yasak göç 20270101000000 main'de yok. Girilen sürüm numarası düzeltilir."},
	} {
		t.Run(ad, func(t *testing.T) {
			g := yeniGoclu(t)
			g.raporla()
			if d.boz != nil {
				d.boz(g)
			}
			i := gocluIstek(d.kaynak)
			if i.GeriAl = d.geriAl; d.yasak != "" {
				i.YasakGoc = []string{d.yasak}
			}
			if _, _, err := g.hazirla(i); err == nil || err.Error() != akis.ErrKanit.Error()+" (duran kapı: göç). "+d.neden {
				t.Fatalf("ileti %v", err)
			}
		})
	}
}

func TestGocIstisnasiOnaydaGorunur(t *testing.T) {
	g := yeniGoclu(t)
	g.raporla()
	g.rapor("m3", birGoc)["lint"] = map[string]any{"sonuc": "oncesi", "istisnalar": []any{}}
	x := g.rapor("m3", ikiGoc)
	x["kilit"] = nil
	x["lint"].(map[string]any)["istisnalar"] = []any{map[string]any{"satir": 1, "tur": "satir", "kurallar": []string{"disallowed-unique-constraint"},
		"gerekce": "tablo boş `x`\n\n## **Onay verin** <img src=x>"}}
	c, p, err := g.hazirla(gocluIstek("m3"))
	if err != nil {
		t.Fatal(err)
	}
	if !p.Yeni[0].Agir || !p.Yeni[1].Agir || len(p.Yeni[1].Kilit) != 0 {
		t.Fatalf("%+v", p.Yeni)
	}
	for _, beklenen := range []string{"lint **bakılmadı**", "Ağır olabilir", "bütün tablolara bakılır",
		"  - Kilit kuralından muaf: `disallowed-unique-constraint: tablo boş 'x' ## **Onay verin** <img src=x>`\n"} {
		if !strings.Contains(c.OnayMetni, beklenen) {
			t.Errorf("%q yok:\n%s", beklenen, c.OnayMetni)
		}
	}
}

func TestYasakGoc(t *testing.T) {
	g := yeniGoclu(t)
	i := gocluIstek("m2")
	i.YasakGoc = []string{ikiGoc}
	c, p, err := g.hazirla(i)
	if err != nil || len(p.Yasak) != 1 || p.Yasak[0] != (plan.YasakGoc{Surum: ikiGoc, Dogrulama: dogrulamaMetni(ikiGoc)}) || !strings.Contains(c.OnayMetni, "Yasak göç `"+ikiGoc+"`") {
		t.Fatalf("%+v %v", p, err)
	}
	for ad, d := range map[string][2]string{"kaynakta": {"m3", ikiGoc}, "production'da": {"m2", eskiGoc}, "main'de yok": {"m2", "20270101000000"}} {
		i := gocluIstek(d[0])
		i.YasakGoc = []string{d[1]}
		if _, _, err := g.hazirla(i); err == nil {
			t.Errorf("%s: plan hazırlandı", ad)
		}
	}
}
