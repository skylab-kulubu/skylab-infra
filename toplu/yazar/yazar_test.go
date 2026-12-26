package yazar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
	"github.com/skylab-kulubu/skylab-infra/toplu/urun"
)

type nesne = map[string]any

var (
	uretimUcu = strings.Repeat("a", 40)
	hedefAgac = strings.Repeat("1", 40)
	adaySHA   = strings.Repeat("b", 40)
	squashSHA = strings.Repeat("c", 40)
)

var urunu, _ = urun.Bul("skymail-frontend")

const dal = "release/toplu-7-1-1"

// sahteGitHub iki deponun yazılan kısmını bellekte tutar.
type sahteGitHub struct {
	t       *testing.T
	yollar  []string // Yazan istekler, sırasıyla.
	govde   map[string]nesne
	dallar  map[string]string
	pr      nesne
	isler   []nesne
	uretim  string
	yanitla func(yol string) (int, bool) // İşlemeden bu kodu döndür (0: ağ hatası).
	kaybet  func(yol string) bool        // İsteği işle ama yanıtı kaybet.
	eksik   int
	iptal   func()         // Birleştirme işlenirken çağrılır.
	okunan  map[string]any // Sabit GET yanıtları.
	etiket  map[string]string
	an      func() time.Time
	gizli   map[string]bool // head_sha süzgecinin göstermediği commit'ler.
	// Doluysa dağıtım kaydı ve commit'ler de bellekte tutulur.
	commitler map[string]nesne
	durumlar  []any
}

func (g *sahteGitHub) Ozet(_ context.Context, imaj, etiket string) (string, error) {
	if g.etiket != nil {
		return g.etiket[etiket], nil
	}
	return imaj + ":" + etiket, nil
}
func (g *sahteGitHub) Dogrula(context.Context, string, string) error { return nil }
func (g *sahteGitHub) Saglik(context.Context, string) (int, error)   { return 200, nil }
func (g *sahteGitHub) Derleme(context.Context, string) (string, error) {
	return "", errors.New("yazar sandbox'a bakmaz")
}

func commitYaniti(sha, agac, ebeveyn, mesaj string) nesne {
	return nesne{"sha": sha, "tree": nesne{"sha": agac}, "parents": []any{nesne{"sha": ebeveyn}}, "message": mesaj}
}

func (g *sahteGitHub) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	depo, belirtec := politika.Sahip+"/"+urunu.Ad, "urun"
	if strings.Contains(r.URL.Path, "/deployments") {
		depo, belirtec = politika.TamDepo, "platform"
	}
	yol, ok := strings.CutPrefix(r.URL.Path, "/repos/"+depo)
	if !ok || r.URL.Scheme != "https" || r.URL.Host != "api.github.com" || r.Header.Get("Authorization") != "Bearer "+belirtec {
		g.t.Errorf("beklenmeyen istek ya da belirteç: %s %s", r.Method, r.URL.Path)
	}
	ad := r.Method + " " + yol
	b := nesne{}
	if r.Method != http.MethodGet {
		g.yollar = append(g.yollar, ad)
		if r.Body != nil {
			if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
				g.t.Errorf("%s gövdesi: %v", ad, err)
			}
			g.govde[ad] = b
		}
	}
	if g.yanitla != nil {
		if kod, var_ := g.yanitla(ad); var_ {
			if kod == 0 {
				return nil, errors.New("gizli-adres")
			}
			return yanit(r, kod, nesne{"message": "gizli-govde"})
		}
	}
	kod, v := g.isle(r, ad, b)
	if g.kaybet != nil && g.kaybet(ad) {
		return nil, errors.New("gizli-adres")
	}
	return yanit(r, kod, v)
}

func yanit(r *http.Request, kod int, v any) (*http.Response, error) {
	b, err := json.Marshal(v)
	return &http.Response{Request: r, StatusCode: kod, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(b)), ContentLength: int64(len(b))}, err
}

func (g *sahteGitHub) isle(r *http.Request, ad string, b nesne) (int, any) {
	if ad == "GET /actions/runs" {
		s, l := r.URL.Query().Get("head_sha"), []any{}
		for _, k := range slices.Backward(g.okunan["/actions/runs"].([]any)) { // En yenisi başta.
			if s == "" || k.(nesne)["head_sha"] == s && !g.gizli[s] {
				l = append(l, k)
			}
		}
		l = l[:min(100, len(l))]
		return 200, nesne{"total_count": len(l), "workflow_runs": l}
	}
	if v, ok := g.okunan[strings.TrimPrefix(ad, "GET ")]; ok {
		return 200, v
	}
	if ad == "POST /releases" {
		return 201, g.surumAcildi(b)
	}
	if g.commitler != nil {
		if kod, v, ok := g.kayitli(ad, b); ok {
			return kod, v
		}
	}
	switch ad {
	case "POST /git/commits":
		return 201, commitYaniti(adaySHA, b["tree"].(string), b["parents"].([]any)[0].(string), b["message"].(string))
	case "GET /git/commits/" + adaySHA:
		return 200, commitYaniti(adaySHA, hedefAgac, uretimUcu, "Yayın\n\ngövde")
	case "GET /git/commits/" + squashSHA:
		return 200, commitYaniti(squashSHA, hedefAgac, uretimUcu, "Yayın (#41)")
	case "POST /git/refs":
		g.dallar[b["ref"].(string)] = b["sha"].(string)
		return 201, nesne{}
	case "POST /pulls":
		depo := nesne{"full_name": politika.Sahip + "/" + urunu.Ad}
		g.pr = nesne{"number": 41, "state": "open", "merged": false, "title": b["title"], "mergeable_state": "clean",
			"head": nesne{"ref": b["head"], "sha": adaySHA, "repo": depo}, "base": nesne{"ref": b["base"], "sha": g.uretim, "repo": depo}}
		return 201, g.pr
	case "GET /pulls":
		if q := r.URL.Query(); q.Get("head") != politika.Sahip+":"+dal || q.Get("base") != "production" || q.Get("state") != "open" {
			g.t.Errorf("PR araması %v", q)
		}
		if g.pr == nil || g.pr["state"] != "open" {
			return 200, []any{}
		}
		return 200, []any{g.pr}
	case "GET /pulls/41":
		return 200, g.pr
	case "PATCH /pulls/41":
		if g.pr["merged"] == false {
			g.pr["state"] = b["state"]
		}
		return 200, g.pr
	case "PUT /pulls/41/merge":
		if g.iptal != nil {
			g.iptal()
		}
		g.pr["state"], g.pr["merged"], g.pr["merge_commit_sha"], g.uretim = "closed", true, squashSHA, squashSHA
		return 200, nesne{"sha": squashSHA, "merged": true}
	case "GET /commits/" + adaySHA + "/check-runs":
		return 200, nesne{"total_count": len(g.isler) + g.eksik, "check_runs": g.isler}
	case "GET /branches/production":
		return 200, nesne{"name": "production", "commit": nesne{"sha": g.uretim}}
	}
	if silinen, ok := strings.CutPrefix(ad, "DELETE /git/"); ok {
		delete(g.dallar, silinen)
		return 204, nil
	}
	if g.okunan != nil && r.Method == http.MethodGet {
		return 404, nesne{}
	}
	return 201, nesne{"id": 5}
}

func is(ad, durum, sonuc string) nesne {
	return nesne{"name": ad, "head_sha": adaySHA, "status": durum, "conclusion": sonuc, "app": nesne{"id": 15368}}
}

func deneme(t *testing.T) (*Yazar, *sahteGitHub) {
	g := &sahteGitHub{t: t, an: time.Now, govde: map[string]nesne{}, dallar: map[string]string{}, uretim: uretimUcu,
		isler: []nesne{is("checks", "completed", "success"), is("e2e", "completed", "skipped")}}
	h := &http.Client{Transport: g}
	return &Yazar{DisKaynak: g,
		platform: api{http: h, depo: politika.TamDepo, jeton: github.SabitJeton("platform")},
		urun:     api{http: h, depo: politika.Sahip + "/" + urunu.Ad, jeton: github.SabitJeton("urun")},
		hedef:    urunu,
		simdi:    time.Now,
		uyu:      func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
	}, g
}

var istek = akis.PRIstegi{Dal: dal, Baslik: "Yayın", Govde: "gövde", Agac: hedefAgac, Ebeveyn: uretimUcu}

func temiz(t *testing.T, err error) {
	t.Helper()
	if err != nil && strings.Contains(err.Error(), "gizli") {
		t.Fatalf("hata yanıtı ya da adresi taşıyor: %v", err)
	}
}

func TestYayinPR(t *testing.T) {
	y, g := deneme(t)
	no, err := y.PRAc(t.Context(), istek)
	if err != nil || no != 41 || g.dallar["refs/heads/"+dal] != adaySHA {
		t.Fatalf("PR %d, dallar %v, hata %v", no, g.dallar, err)
	}
	if b := g.govde["POST /git/commits"]; b["tree"] != hedefAgac || fmt.Sprint(b["parents"]) != "["+uretimUcu+"]" || b["message"] != "Yayın" {
		t.Fatalf("commit isteği %v", b)
	}
	if b := g.govde["POST /pulls"]; b["base"] != "production" || b["head"] != dal || b["body"] != "gövde" {
		t.Fatalf("PR isteği %v", b)
	}
	aday := akis.Commit{SHA: adaySHA, Agac: hedefAgac, Ebeveyn: uretimUcu, Konu: "Yayın"}
	pr, err := y.PRDurumu(t.Context(), 41)
	if want := (akis.YayinPR{No: 41, Aday: aday, Baslik: "Yayın", BasSHA: adaySHA, Taban: "production", Acik: true, Kontroller: "success",
		Gate: "success", Birlestirme: "clean", Production: uretimUcu, Ozet: "ghcr.io/skylab-kulubu/skymail-frontend:production"}); err != nil || pr != want {
		t.Fatalf("PR %+v, hata %v", pr, err)
	}
	son, err := y.Birlestir(t.Context(), 41, adaySHA, "Yayın (#41)", "Kaynak")
	if want := (akis.Commit{SHA: squashSHA, Agac: hedefAgac, Ebeveyn: uretimUcu, Konu: "Yayın (#41)"}); err != nil || son != want {
		t.Fatalf("birleşen %+v, hata %v", son, err)
	}
	if b := g.govde["PUT /pulls/41/merge"]; b["merge_method"] != "squash" || b["sha"] != adaySHA || b["commit_title"] != "Yayın (#41)" || b["commit_message"] != "Kaynak" {
		t.Fatalf("birleştirme isteği %v", b)
	}
	if err := y.Temizle(t.Context(), 41); err != nil || len(g.dallar) != 0 || slices.Contains(g.yollar, "PATCH /pulls/41") {
		t.Fatalf("dallar %v, hata %v", g.dallar, err)
	}
}

func TestPRAcilamaz(t *testing.T) {
	bozuk := istek
	bozuk.Dal = "main"
	y, g := deneme(t)
	if _, err := y.PRAc(t.Context(), bozuk); err == nil || len(g.yollar) != 0 {
		t.Fatal("başka bir dala yazıldı")
	}
	for _, yol := range []string{"POST /git/commits", "POST /git/refs", "POST /pulls"} {
		for _, kod := range []int{0, 422, 502} {
			y, g := deneme(t)
			g.yanitla = func(ad string) (int, bool) { return kod, ad == yol }
			no, err := y.PRAc(t.Context(), istek)
			temiz(t, err)
			if err == nil || no != 0 || len(g.dallar) != 0 || (yol != "POST /git/commits") != slices.Contains(g.yollar, "DELETE /git/refs/heads/"+dal) {
				t.Fatalf("%s %d: PR %d, yazımlar %v, hata %v", yol, kod, no, g.yollar, err)
			}
		}
	}
	// Aranan dalda başka commit'i gösteren PR kullanılmaz.
	y, g = deneme(t)
	g.kaybet = func(ad string) bool {
		if ad == "POST /pulls" {
			g.pr["head"].(nesne)["sha"] = squashSHA
		}
		return ad == "POST /pulls"
	}
	if no, err := y.PRAc(t.Context(), istek); err == nil || no != 0 {
		t.Fatal("başka commit'in PR'ı kullanıldı")
	}
	// PR açıldı, yanıtı kayboldu.
	y, g = deneme(t)
	g.kaybet = func(ad string) bool { return ad == "POST /pulls" }
	if no, err := y.PRAc(t.Context(), istek); err != nil || no != 41 || len(g.dallar) != 1 {
		t.Fatalf("PR %d, hata %v", no, err)
	}
}

// Akış PR'ın durumunu bu alanlardan okur. İptal edilen koşu da dalını siler.
func TestPRAlanlari(t *testing.T) {
	y, g := deneme(t)
	if _, err := y.PRAc(t.Context(), istek); err != nil {
		t.Fatal(err)
	}
	g.pr["draft"] = true
	if pr, err := y.PRDurumu(t.Context(), 41); err != nil || pr.Birlestirme != "draft" || !pr.Acik {
		t.Fatalf("%+v %v", pr, err)
	}
	g.pr["state"] = "closed"
	if pr, err := y.PRDurumu(t.Context(), 41); err != nil || pr.Acik {
		t.Fatalf("%+v %v", pr, err)
	}
	g.pr["head"].(nesne)["sha"] = squashSHA // Başka commit taşıyan PR.
	if _, err := y.PRDurumu(t.Context(), 41); err == nil {
		t.Fatal("denetimleri okunamayan commit kabul edildi")
	}
	iki := gitCommit{SHA: adaySHA, Ebeveynler: []struct {
		SHA string `json:"sha"`
	}{{uretimUcu}, {squashSHA}}}
	if k := iki.commit(); k.Ebeveyn != "" {
		t.Fatalf("birleştirme commit'inin ebeveyni %q", k.Ebeveyn)
	}
	ctx, iptal := context.WithCancel(t.Context())
	y, g = deneme(t)
	g.yanitla = func(ad string) (int, bool) {
		if ad == "POST /pulls" {
			iptal()
		}
		return 0, ad == "POST /pulls"
	}
	if _, err := y.PRAc(ctx, istek); err == nil || len(g.dallar) != 0 {
		t.Fatalf("dallar %v, hata %v", g.dallar, err)
	}
}

func TestDenetimler(t *testing.T) {
	baska := is("checks", "completed", "success")
	baska["app"] = nesne{"id": 99}
	for ad, d := range map[string]struct {
		isler       []nesne
		hepsi, gate string
	}{
		"daha yok":                   {nil, "pending", ""},
		"sürüyor":                    {[]nesne{is("checks", "in_progress", ""), is("e2e", "completed", "success")}, "pending", "pending"},
		"düştü, öbürü sürüyor":       {[]nesne{is("e2e", "queued", ""), is("verify", "completed", "failure")}, "failure", ""},
		"iptal":                      {[]nesne{is("checks", "completed", "success"), is("e2e", "completed", "cancelled")}, "failure", "success"},
		"gate atlandı":               {[]nesne{is("checks", "completed", "skipped")}, "success", "skipped"},
		"gate iki kez, biri kırmızı": {[]nesne{is("checks", "completed", "failure"), is("checks", "completed", "success")}, "failure", "failure"},
		"gate'i başkası yazdı":       {[]nesne{baska}, "success", ""},
	} {
		t.Run(ad, func(t *testing.T) {
			y, g := deneme(t)
			g.isler = d.isler
			if hepsi, gate, err := y.denetimler(t.Context(), adaySHA); err != nil || hepsi != d.hepsi || gate != d.gate {
				t.Fatalf("%q %q %v", hepsi, gate, err)
			}
		})
	}
	y, g := deneme(t)
	g.isler[1]["head_sha"] = uretimUcu
	if _, _, err := y.denetimler(t.Context(), adaySHA); err == nil {
		t.Fatal("başka commit'in denetimi kabul edildi")
	}
	y, g = deneme(t)
	g.eksik = 1
	if _, _, err := y.denetimler(t.Context(), adaySHA); err == nil {
		t.Fatal("eksik liste kabul edildi")
	}
}

func TestBirlestirmeBelirsiz(t *testing.T) {
	const birlestir = "PUT /pulls/41/merge"
	ac := func(t *testing.T) (*Yazar, *sahteGitHub) {
		y, g := deneme(t)
		if _, err := y.PRAc(t.Context(), istek); err != nil {
			t.Fatal(err)
		}
		return y, g
	}
	for _, kod := range []int{403, 405, 409, 422} {
		y, g := ac(t)
		g.yanitla = func(ad string) (int, bool) { return kod, ad == birlestir }
		if _, err := y.Birlestir(t.Context(), 41, adaySHA, "b", "g"); !errors.Is(err, akis.ErrBirlesmedi) {
			t.Fatalf("HTTP %d: %v", kod, err)
		}
	}
	t.Run("birleşti, yanıt kayboldu", func(t *testing.T) {
		y, g := ac(t)
		g.kaybet = func(ad string) bool { return ad == birlestir }
		if c, err := y.Birlestir(t.Context(), 41, adaySHA, "b", "g"); err != nil || c.SHA != squashSHA {
			t.Fatalf("%+v %v", c, err)
		}
	})
	t.Run("birleşirken koşu iptal edildi", func(t *testing.T) {
		y, g := ac(t)
		ctx, iptal := context.WithCancel(t.Context())
		g.iptal, g.kaybet = iptal, func(ad string) bool { return ad == birlestir }
		if c, err := y.Birlestir(ctx, 41, adaySHA, "b", "g"); err != nil || c.SHA != squashSHA {
			t.Fatalf("%+v %v", c, err)
		}
	})
	t.Run("GitHub birleştirdim demedi", func(t *testing.T) {
		y, g := ac(t)
		g.yanitla = func(ad string) (int, bool) { return 200, ad == birlestir }
		if _, err := y.Birlestir(t.Context(), 41, adaySHA, "b", "g"); !errors.Is(err, akis.ErrBirlesmedi) {
			t.Fatal(err)
		}
	})
	t.Run("istek ulaşmadı, PR kapanınca kesinleşir", func(t *testing.T) {
		y, g := ac(t)
		g.yanitla = func(ad string) (int, bool) { return 502, ad == birlestir }
		_, err := y.Birlestir(t.Context(), 41, adaySHA, "b", "g")
		if !errors.Is(err, akis.ErrBirlesmedi) || g.pr["state"] != "closed" || g.uretim != uretimUcu {
			t.Fatalf("PR %v, hata %v", g.pr["state"], err)
		}
	})
	t.Run("hiçbir şey okunamıyor", func(t *testing.T) {
		y, g := ac(t)
		g.yanitla = func(string) (int, bool) { return 0, true }
		_, err := y.Birlestir(t.Context(), 41, adaySHA, "b", "g")
		temiz(t, err)
		if err == nil || errors.Is(err, akis.ErrBirlesmedi) {
			t.Fatalf("belirsiz sonuç kesin sayıldı: %v", err)
		}
	})
	t.Run("PR'ın ucu değişti", func(t *testing.T) {
		y, g := ac(t)
		g.yanitla = func(ad string) (int, bool) { return 502, ad == birlestir }
		g.pr["head"].(nesne)["sha"] = squashSHA
		if _, err := y.Birlestir(t.Context(), 41, adaySHA, "b", "g"); err == nil || errors.Is(err, akis.ErrBirlesmedi) {
			t.Fatal(err)
		}
	})
	t.Run("belirteç alınamadı ya da koşu iptal", func(t *testing.T) {
		y, g := ac(t)
		n := len(g.yollar)
		ctx, iptal := context.WithCancel(t.Context())
		iptal()
		if _, err := y.Birlestir(ctx, 41, adaySHA, "b", "g"); !errors.Is(err, akis.ErrBirlesmedi) {
			t.Fatal(err)
		}
		y.urun.jeton = &github.Uygulama{}
		if _, err := y.Birlestir(t.Context(), 41, adaySHA, "b", "g"); !errors.Is(err, akis.ErrBirlesmedi) || len(g.yollar) != n {
			t.Fatalf("yazımlar %v, hata %v", g.yollar[n:], err)
		}
	})
}

func TestTemizleYalnizKendiPRini(t *testing.T) {
	for ad, boz := range map[string]func(nesne){
		"":       func(nesne) {},
		"dal":    func(p nesne) { p["head"].(nesne)["ref"] = "ozellik/baska" },
		"taban":  func(p nesne) { p["base"].(nesne)["ref"] = "main" },
		"çatal":  func(p nesne) { p["head"].(nesne)["repo"] = nesne{"full_name": "baska/skymail-frontend"} },
		"numara": func(p nesne) { p["number"] = 42 },
	} {
		y, g := deneme(t)
		if _, err := y.PRAc(t.Context(), istek); err != nil {
			t.Fatal(err)
		}
		boz(g.pr)
		n := len(g.yollar)
		err := y.Temizle(t.Context(), 41)
		if want := []string{"PATCH /pulls/41", "DELETE /git/refs/heads/" + dal}; ad == "" && (err != nil || !slices.Equal(g.yollar[n:], want)) ||
			ad != "" && (err == nil || len(g.yollar) != n) {
			t.Fatalf("%q: yazımlar %v, hata %v", ad, g.yollar[n:], err)
		}
	}
}

func TestDagitimYazimlari(t *testing.T) {
	y, g := deneme(t)
	for ad, f := range map[string]func() (*http.Response, error){
		"POST /deployments": func() (*http.Response, error) {
			return y.DagitimAc(t.Context(), json.RawMessage(`{"ref":"x"}`))
		},
		"POST /deployments/5/statuses": func() (*http.Response, error) {
			return y.DurumYaz(t.Context(), 5, "in_progress", "terfi tamam")
		},
		"GET /deployments/5/statuses": func() (*http.Response, error) { return y.DurumlariOku(t.Context(), 5) },
	} {
		r, err := f()
		if err != nil || r.StatusCode != 201 || r.Request.Method+" "+strings.TrimPrefix(r.Request.URL.Path, "/repos/"+politika.TamDepo) != ad {
			t.Fatalf("%s: %v", ad, err)
		}
		r.Body.Close()
	}
	if b := g.govde["POST /deployments/5/statuses"]; b["state"] != "in_progress" || b["description"] != "terfi tamam" || b["auto_inactive"] != false {
		t.Fatalf("durum isteği %v", b)
	}
	if b := g.govde["POST /deployments"]; len(b) != 1 || b["ref"] != "x" {
		t.Fatalf("kayıt isteği %v", b)
	}
}

// Gerçek kurucu iki depoya iki ayrı ve dar belirteç bağlar.
func TestYeniDarBelirtecler(t *testing.T) {
	y := Yeni(github.Kimlik{}, "is", urunu)
	for depo, a := range map[string]api{politika.Depo: y.platform, urunu.Ad: y.urun} {
		u := a.jeton.(*github.Uygulama)
		if a.depo != politika.Sahip+"/"+depo || !slices.Equal(u.Depolar, []string{depo}) || a.http.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
			t.Fatalf("%s: %v", depo, u.Depolar)
		}
	}
	if u := y.platform.jeton.(*github.Uygulama); len(u.Izinler) != 2 || u.Izinler["deployments"] != "write" || u.Izinler["metadata"] != "read" {
		t.Fatalf("izinler %v", u.Izinler)
	}
	if u := y.urun.jeton.(*github.Uygulama); u.Izinler["deployments"] != "" || u.Izinler["administration"] != "" {
		t.Fatalf("izinler %v", u.Izinler)
	}
}
