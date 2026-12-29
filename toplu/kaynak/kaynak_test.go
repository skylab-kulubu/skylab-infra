package kaynak

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
	"github.com/skylab-kulubu/skylab-infra/toplu/imaj"
)

type gozlem struct {
	imza     string
	kosan    string // Sandbox'ın çalıştırdığı commit, boşsa imzası az önce doğrulanan.
	istekler []string
	adaylar  []string
}

func (g *gozlem) Ozet(_ context.Context, _, etiket string) (string, error) {
	if etiket == "production" {
		return "sha256:" + strings.Repeat("8", 64), nil
	}
	return "sha256:" + strings.Repeat("9", 64), nil
}
func (g *gozlem) Dogrula(_ context.Context, sha, _ string) error { g.imza = sha; return nil }
func (g *gozlem) Saglik(context.Context, string) (int, error)    { return 200, nil }

func (g *gozlem) Derleme(context.Context, string) (string, error) {
	return cmp.Or(g.kosan, g.imza), nil
}

func girdi(sha string) akis.Girdi {
	return akis.Girdi{Urunler: []akis.Istek{{Ad: "skymail-frontend", KaynakSHA: sha}}, Ekip: []string{"ornekyazar", "ornekekip"}}
}

func deneme(t *testing.T, m map[string]any) (*Istemci, *gozlem) {
	t.Helper()
	i := Yeni("ornek", urunu)
	g := &gozlem{}
	i.dis = g
	i.tasiyici = tasiyiciIslev(func(r *http.Request) (*http.Response, error) {
		yol, ok := strings.CutPrefix(r.URL.Path, "/repos/"+ornekDepo)
		if !ok || r.Method != "GET" || r.URL.Scheme != "https" || r.URL.Host != "api.github.com" || r.Header.Get("Authorization") != "Bearer ornek" || r.Body != nil {
			t.Fatal("pilot dışında, kimliksiz veya yazan istek")
		}
		g.istekler = append(g.istekler, yol)
		q := r.URL.Query()
		switch yol {
		case "/commits":
			if s := q.Get("sha"); s != anaSHA && s != g.imza { // Sürüm aralığı kaynaktan geriye okunur.
				t.Fatal("geçmiş main ucuna ya da kaynağa sabitlenmedi")
			}
		case "/actions/runs":
			if !q.Has("head_sha") { // Son koşular: süzgecin gizlediği koşu aranıyor.
				break
			}
			g.adaylar = append(g.adaylar, q.Get("head_sha"))
			if q.Get("branch") != "main" || q.Get("event") != "push" || q.Has("status") {
				t.Fatal("yanlış koşu süzgeci")
			}
		}
		if strings.HasPrefix(yol, "/git/trees/") && q.Get("recursive") != "1" {
			t.Fatal("ağaç eksik okunuyor")
		}
		v, varMi := m[yol]
		if !varMi {
			t.Fatalf("beklenmeyen yol %s", yol)
		}
		return yanit(v)
	})
	return i, g
}

func TestSabitKaynakVeIlkEbeveyn(t *testing.T) {
	m := sahteGitHub(anaSHA)
	gecmis := m["/commits"].([]any)
	// Liste tarih sırasıyla gelir, yan dalın commit'i ilk ebeveyn zincirine giremez.
	m["/commits"] = slices.Insert(gecmis, 1, any(map[string]any{
		"sha": strings.Repeat("f", 40), "commit": map[string]any{"message": "yan dal (#20)", "tree": map[string]any{"sha": uretimAgac}}, "parents": []any{},
	}))
	i, g := deneme(t, m)
	k, err := i.Oku(t.Context(), girdi(""))
	if err != nil {
		t.Fatal(err)
	}
	if len(k) != 1 || k[0].Urun.KaynakSHA != anaSHA || k[0].Urun.Agac != anaAgac || k[0].Urun.OncekiProduction != uretimSHA || g.imza != anaSHA ||
		len(k[0].Kapsam) != 2 || k[0].Kapsam[0].No != 11 || k[0].Kapsam[1].No != 12 {
		t.Fatal("ana dal, production ve PR kanıtları eşleşmedi")
	}
	if _, err := i.Oku(t.Context(), girdi(strings.Repeat("f", 40))); err == nil {
		t.Fatal("yan dal seçilebildi")
	}
}

func TestSonYesilSecilirAmaAcikKaynakDegismez(t *testing.T) {
	m := sahteGitHub(oncekiSHA)
	i, g := deneme(t, m)
	g.kosan = anaSHA // Sandbox, denetimleri daha bitmemiş yeni commit'i çalıştırıyor olabilir.
	ilk := i.tasiyici
	i.tasiyici = tasiyiciIslev(func(r *http.Request) (*http.Response, error) {
		if r.URL.Query().Get("head_sha") == anaSHA {
			g.adaylar = append(g.adaylar, anaSHA)
			return yanit(map[string]any{"total_count": 0, "workflow_runs": []any{}})
		}
		return ilk.RoundTrip(r)
	})
	k, err := i.Oku(t.Context(), girdi(""))
	if err != nil {
		t.Fatal(err)
	}
	if len(k) != 1 || !slices.Equal(g.adaylar, []string{anaSHA, oncekiSHA}) || k[0].Urun.KaynakSHA != oncekiSHA || g.imza != oncekiSHA ||
		!slices.Equal(k[0].Girmeyen, []int{12}) || slices.Contains(g.istekler, "/pulls/12") {
		t.Fatal("son yeşil kaynak veya kapsam hatalı")
	}
	g.adaylar = nil
	if k, err := i.Oku(t.Context(), girdi(anaSHA)); err == nil || k != nil || !slices.Equal(g.adaylar, []string{anaSHA}) {
		t.Fatal("sabit kaynak başka denemeye kaydı")
	}
}

func TestYanlisVeyaEksikKanitDurur(t *testing.T) {
	type n = map[string]any
	kosu := func(m n) n { return m["/actions/runs"].(n)["workflow_runs"].([]any)[0].(n) }
	is := func(m n) n { return m["/actions/runs/21/attempts/2/jobs"].(n)["jobs"].([]any)[0].(n) }
	for ad, boz := range map[string]func(n){
		"yanlış dal":      func(m n) { m["/branches/main"].(n)["name"] = "yan" },
		"yanlış geçmiş":   func(m n) { m["/commits"] = m["/commits"].([]any)[1:] },
		"kopuk geçmiş":    func(m n) { m["/commits"].([]any)[0].(n)["parents"] = []any{} },
		"yanlış birleşme": func(m n) { m["/pulls/11"].(n)["merge_commit_sha"] = anaSHA },
		"başka PR":        func(m n) { m["/pulls/11"].(n)["number"] = 12 },
		"başka depo":      func(m n) { m["/pulls/11"].(n)["base"].(n)["repo"] = n{"full_name": "baska/depo"} },
		"eksik etiketler": func(m n) { delete(m["/pulls/11"].(n), "labels") },
		"eksik olaylar":   func(m n) { m["/issues/11/events"] = nil },
		"tarihsiz etiket": func(m n) {
			l := n{"name": "yayina-hazir"}
			m["/pulls/11"].(n)["labels"] = []any{l}
			m["/issues/11/events"] = []any{n{"event": "labeled", "actor": n{"login": "ornekyazar"}, "label": l}}
		},
		"taşınan dosyanın eski adı eksik": func(m n) { m["/pulls/11/files"].([]any)[0].(n)["status"] = "renamed" },
		"eksik dosyalar":                  func(m n) { m["/pulls/11"].(n)["changed_files"] = 2 },
		"göçün eski yolu":                 func(m n) { m["/pulls/11/files"].([]any)[0].(n)["previous_filename"] = "drizzle/001.sql" },
		"eksik ağaç":                      func(m n) { m["/git/trees/"+anaAgac].(n)["truncated"] = true },
		"yanlış ağaç":                     func(m n) { m["/git/trees/"+anaAgac].(n)["sha"] = oncekiAgac },
		"production göçü":                 func(m n) { m["/git/trees/"+uretimAgac].(n)["tree"].([]any)[0].(n)["path"] = "db/migrations/001.sql" },
		"koşu deposu":                     func(m n) { kosu(m)["repository"] = n{"full_name": "baska/depo"} },
		"çatal":                           func(m n) { kosu(m)["head_repository"] = n{"full_name": "baska/depo"} },
		"koşu SHA":                        func(m n) { kosu(m)["head_sha"] = oncekiSHA },
		"tanınmayan durum":                func(m n) { kosu(m)["status"] = "geçersiz"; kosu(m)["conclusion"] = nil },
		"iş SHA":                          func(m n) { is(m)["head_sha"] = oncekiSHA },
		"başka koşunun işi":               func(m n) { is(m)["run_id"] = 22 },
		"başka denemenin işi":             func(m n) { is(m)["run_attempt"] = 1 },
		"eksik iş":                        func(m n) { m["/actions/runs/21/attempts/2/jobs"].(n)["total_count"] = 2 },
		"eksik koşu":                      func(m n) { m["/actions/runs"].(n)["total_count"] = 3 },
		"eksik koşu sayısı":               func(m n) { delete(m["/actions/runs"].(n), "total_count") },
	} {
		t.Run(ad, func(t *testing.T) {
			m := sahteGitHub(anaSHA)
			boz(m)
			i, g := deneme(t, m)
			if k, err := i.Oku(t.Context(), girdi("")); err == nil || k != nil || len(g.adaylar) > 1 {
				t.Fatalf("hatalı kanıt kabul edildi veya eski kaynak denendi, hata %v", err)
			}
		})
	}
}

func TestGeriAlmaKaynakPRiniOkur(t *testing.T) {
	m := sahteGitHub(oncekiSHA)
	m["/branches/production"].(map[string]any)["commit"].(map[string]any)["commit"].(map[string]any)["tree"] = map[string]any{"sha": anaAgac}
	i, g := deneme(t, m)
	istek := girdi(oncekiSHA)
	istek.GeriAl = true
	k, err := i.Oku(t.Context(), istek)
	if err != nil || len(k) != 1 || k[0].Urun.KaynakSHA != oncekiSHA || len(k[0].Kapsam) != 1 || k[0].Kapsam[0].No != 11 || k[0].Surum != "" ||
		!slices.Contains(g.istekler, "/git/trees/"+anaAgac) || slices.Contains(g.istekler, "/pulls/12") {
		t.Fatalf("geri alma kapsamı yanlış, hata %v", err)
	}
}

// Geri alınmış bir yayın yeniden çıkarken kaynağın sürümü zaten açıktır. Yeni not yazılmaz.
func TestKaynaginSurumuVar(t *testing.T) {
	m := sahteGitHub(anaSHA)
	m["/releases"] = append(m["/releases"].([]any), map[string]any{"tag_name": "v1.0.1"})
	m["/commits/v1.0.1"] = map[string]any{"sha": anaSHA}
	i, _ := deneme(t, m)
	if k, err := i.Oku(t.Context(), girdi("")); err != nil || k[0].Surum != "v1.0.1" || k[0].SurumNotu != "" {
		t.Fatalf("%+v %v", k, err)
	}
}

func TestEskiYesilYeniSonucuOrtemez(t *testing.T) {
	type n = map[string]any
	for _, durum := range []string{"failure", "skipped", "yinelenen", "başka SHA"} {
		t.Run(durum, func(t *testing.T) {
			m := sahteGitHub(anaSHA)
			son := m["/actions/runs/22/attempts/2/jobs"].(n)
			isler := son["jobs"].([]any)
			ilk := []any{}
			for j, v := range isler {
				x := maps.Clone(v.(n))
				x["id"], x["run_attempt"] = 120+j, 1
				ilk = append(ilk, x)
			}
			m["/actions/runs/22/attempts/1/jobs"] = n{"total_count": 2, "jobs": ilk}
			son["jobs"], son["total_count"] = isler[:1], 1
			switch durum {
			case "başka SHA":
				ilk[1].(n)["head_sha"] = oncekiSHA
			case "yinelenen":
				ikinci := maps.Clone(isler[0].(n))
				ikinci["id"] = 225
				son["jobs"], son["total_count"] = []any{isler[0], ikinci}, 2
			default:
				isler[0].(n)["conclusion"] = durum
			}
			i, _ := deneme(t, m)
			if k, err := i.Oku(t.Context(), girdi(anaSHA)); err == nil || k != nil {
				t.Fatal("eski veya başka denemenin sonucu kabul edildi")
			}
		})
	}
}

// Production koşusunun bütün işleri okunur, her işin son sonucu geçerlidir.
func TestUretimKosulari(t *testing.T) {
	type n = map[string]any
	kosu := func(id int, ad string) n {
		return n{"id": id, "run_number": 5, "run_attempt": 2, "name": ad, "path": ".github/workflows/" + strings.ToLower(ad) + ".yml",
			"head_sha": uretimSHA, "head_branch": "production", "event": "push", "status": "completed", "conclusion": "success",
			"repository": n{"full_name": ornekDepo}, "head_repository": n{"full_name": ornekDepo}}
	}
	is := func(id, deneme int, ad, sonuc string) n {
		return n{"id": id, "run_id": 31, "run_attempt": deneme, "head_sha": uretimSHA, "name": ad, "status": "completed", "conclusion": sonuc}
	}
	m := n{
		"/actions/runs": n{"total_count": 2, "workflow_runs": []any{kosu(31, "GHCR"), kosu(32, "Checks")}},
		"/actions/runs/31/attempts/1/jobs": n{"total_count": 3, "jobs": []any{
			is(1, 1, "imaj / derle", "skipped"), is(2, 1, "imaj / hazirlik", "success"), is(3, 1, "imaj / terfi", "failure")}},
		"/actions/runs/31/attempts/2/jobs": n{"total_count": 1, "jobs": []any{is(4, 2, "imaj / terfi", "success")}},
	}
	i := Yeni("ornek", urunu)
	i.tasiyici = tasiyiciIslev(func(r *http.Request) (*http.Response, error) {
		yol := strings.TrimPrefix(r.URL.Path, "/repos/"+ornekDepo)
		if q := r.URL.Query(); yol == "/actions/runs" && (q.Get("branch") != "production" || q.Get("head_sha") != uretimSHA || q.Get("event") != "push") {
			t.Fatal("yanlış koşu süzgeci")
		}
		if m[yol] == nil {
			t.Fatalf("beklenmeyen yol %s", yol)
		}
		return yanit(m[yol])
	})
	kosular, err := i.UretimKosulari(t.Context(), uretimSHA)
	if err != nil || len(kosular) != 2 || len(kosular[1].Isler) != 0 {
		t.Fatalf("koşular %v, hata %v", kosular, err)
	}
	var isler []string
	for _, x := range kosular[0].Isler {
		isler = append(isler, x.Ad+" "+x.Sonuc)
	}
	if want := []string{"imaj / terfi success", "imaj / derle skipped", "imaj / hazirlik success"}; !slices.Equal(isler, want) {
		t.Fatalf("işler %q", isler)
	}
	// Production'a push yalnız imaj akışını başlatır. Checks koşusu aranmaz.
	hepsi := m["/actions/runs"]
	m["/actions/runs"] = n{"total_count": 1, "workflow_runs": hepsi.(n)["workflow_runs"].([]any)[:1]}
	if kosular, err := i.UretimKosulari(t.Context(), uretimSHA); err != nil || len(kosular) != 1 {
		t.Fatalf("yalnız GHCR: koşular %v, hata %v", kosular, err)
	}
	m["/actions/runs"] = hepsi
	m["/actions/runs"].(n)["workflow_runs"].([]any)[1].(n)["head_branch"] = "main"
	if _, err := i.UretimKosulari(t.Context(), uretimSHA); err == nil {
		t.Fatal("başka dalın koşusu kabul edildi")
	}
	if _, err := Yeni("", urunu).UretimKosulari(t.Context(), uretimSHA); err == nil {
		t.Fatal("kimliksiz okuma")
	}
}

// head_sha süzgeci var olan koşuyu gizlerse son koşularda tam SHA aranır. Başka commit'in, dalın ya da olayın koşusu alınmaz.
func TestSuzgecinGizledigiKosu(t *testing.T) {
	type n = map[string]any
	for _, gorunen := range []string{"", "Checks", "GHCR"} { // Süzgecin gösterdiği tek koşu.
		m := sahteGitHub(anaSHA)
		l := m["/actions/runs"].(n)
		hepsi := l["workflow_runs"].([]any)
		suzulen := slices.DeleteFunc(slices.Clone(hepsi), func(k any) bool { return k.(n)["name"] != gorunen })
		baska := func(alan, deger string) n {
			k := maps.Clone(hepsi[1].(n))
			k["id"], k["run_number"], k["conclusion"], k[alan] = 90, 99, "failure", deger
			return k
		}
		i, _ := deneme(t, m)
		ilk := i.tasiyici
		i.tasiyici = tasiyiciIslev(func(r *http.Request) (*http.Response, error) {
			if q := r.URL.Query(); q.Has("head_sha") {
				return yanit(n{"total_count": len(suzulen), "workflow_runs": suzulen})
			} else if r.URL.Path == "/repos/"+ornekDepo+"/actions/runs" && len(q) > 1 {
				t.Fatalf("son koşular süzgeçle okundu: %v", q)
			}
			return ilk.RoundTrip(r)
		})
		l["workflow_runs"] = append([]any{baska("head_sha", oncekiSHA), baska("head_branch", "production"), baska("event", "workflow_dispatch")}, hepsi...)
		if k, err := i.Oku(t.Context(), girdi(anaSHA)); err != nil || k[0].Urun.KaynakSHA != anaSHA {
			t.Fatalf("görünen %q: %v", gorunen, err)
		}
		// Koşulardan biri son listede de yoksa liste eksiktir. Kendiliğinden seçim de eski commit'e geçmez.
		for j := range hepsi {
			l["workflow_runs"] = hepsi[j : j+1]
			if gorunen != "" && hepsi[j].(n)["name"] != gorunen {
				continue // İkisi birlikte listeyi tamamlıyor.
			}
			for _, kaynak := range []string{anaSHA, ""} {
				if _, err := i.Oku(t.Context(), girdi(kaynak)); err == nil || errors.Is(err, imaj.ErrCI) {
					t.Fatalf("görünen %q, kaynak %.7s: eksik liste kabul edildi, hata %v", gorunen, kaynak, err)
				}
			}
		}
	}
}

func TestSayfalarTamVeSabit(t *testing.T) {
	type n = map[string]any
	const kosuYolu = "/actions/runs"
	const isYolu = "/actions/runs/21/attempts/2/jobs"
	m := sahteGitHub(oncekiSHA)
	// Zincir, iki zorunlu koşu, checks işi ve son PR dosyası ikinci sayfada.
	gecmis := m["/commits"].([]any)
	m["/commits"] = gecmis[1:]
	m["/pulls/11"].(n)["changed_files"] = 101
	kosular := m[kosuYolu].(n)
	kosular["total_count"] = 102
	isler := m[isYolu].(n)
	isler["total_count"] = 101
	yan := []any{gecmis[0]}
	var diger, ek, dosyalar []any
	for j := range 100 {
		if j > 0 {
			c := maps.Clone(gecmis[2].(n))
			c["sha"] = fmt.Sprintf("%040x", 1000+j)
			yan = append(yan, c)
		}
		k := maps.Clone(kosular["workflow_runs"].([]any)[0].(n))
		k["id"], k["name"], k["path"] = 1000+j, "diğer", ".github/workflows/diger.yml"
		diger = append(diger, k)
		x := maps.Clone(isler["jobs"].([]any)[0].(n))
		x["id"], x["name"] = 2000+j, "diğer"
		ek = append(ek, x)
		dosyalar = append(dosyalar, n{"filename": fmt.Sprintf("src/%d", j), "status": "added"})
	}
	ilk := n{"/commits": yan, kosuYolu: n{"total_count": 102, "workflow_runs": diger}, isYolu: n{"total_count": 101, "jobs": ek}, "/pulls/11/files": dosyalar}
	i, _ := deneme(t, m)
	tasiyici := i.tasiyici
	i.tasiyici = tasiyiciIslev(func(r *http.Request) (*http.Response, error) {
		yol := strings.TrimPrefix(r.URL.Path, "/repos/"+ornekDepo)
		if v, varMi := ilk[yol]; varMi {
			q := r.URL.Query()
			if q.Get("per_page") != "100" || (yol == "/commits" && q.Get("sha") != anaSHA && q.Get("sha") != oncekiSHA) || (yol == kosuYolu && q.Get("head_sha") != oncekiSHA) {
				t.Fatal("sayfalama sabit kaynağa bağlı değil")
			}
			if q.Get("page") == "1" {
				return yanit(v)
			}
			if q.Get("page") != "2" {
				t.Fatal("sayfa numarası yanlış")
			}
		}
		return tasiyici.RoundTrip(r)
	})
	if _, err := i.Oku(t.Context(), girdi(oncekiSHA)); err != nil {
		t.Fatal(err)
	}
	kosular["total_count"] = 101
	if _, err := i.Oku(t.Context(), girdi(oncekiSHA)); err == nil {
		t.Fatal("sayfalar arasında kayıt sayısı değişti")
	}
	kosular["total_count"] = 102
	m["/pulls/11/files"].([]any)[0].(n)["filename"] = "migrations/001.sql"
	if _, err := i.Oku(t.Context(), girdi(oncekiSHA)); err == nil {
		t.Fatal("ikinci sayfada göç atlandı")
	}
}

func TestYanlisIstekVeYonlendirme(t *testing.T) {
	for _, g := range []akis.Girdi{{}, girdi("kisa"), {Urunler: []akis.Istek{{Ad: "baska"}}}, {Urunler: girdi("").Urunler, GeriAl: true}} {
		i, b := deneme(t, nil)
		if _, err := i.Oku(t.Context(), g); err == nil || len(b.istekler) != 0 {
			t.Fatal("yanlış girdide GitHub'a istek yapıldı")
		}
	}
	for _, kod := range []int{0, 200, 302, 403} {
		i, _ := deneme(t, nil)
		sayi := 0
		i.tasiyici = tasiyiciIslev(func(r *http.Request) (*http.Response, error) {
			sayi++
			if sayi > 1 {
				t.Fatal("yönlendirme izlendi")
			}
			if kod == 0 {
				return nil, errors.New("gizli")
			}
			return &http.Response{StatusCode: kod, Header: http.Header{"Location": {"https://example.invalid/gizli"}}, Body: io.NopCloser(strings.NewReader("gizli"))}, nil
		})
		if _, err := i.Oku(t.Context(), girdi("")); err == nil || strings.Contains(err.Error(), "gizli") || sayi != 1 {
			t.Fatal("ağ hatası doğru sınırlandırılmadı")
		}
	}
}
