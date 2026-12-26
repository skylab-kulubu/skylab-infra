package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
)

type okuma func(akis.Girdi) ([]akis.Kanit, error)

func (o okuma) Oku(_ context.Context, g akis.Girdi) ([]akis.Kanit, error) { return o(g) }

func kanit(g akis.Girdi) ([]akis.Kanit, error) {
	if len(g.Ekip) != 1 || g.Ekip[0] != "ekip" || len(g.Urunler) != 1 || g.Urunler[0].Ad != "skymail-frontend" {
		return nil, errors.New("girdi uyuşmadı")
	}
	u := plan.Urun{Ad: "skymail-frontend", KaynakSHA: strings.Repeat("a", 40), Agac: strings.Repeat("b", 40), HedefOzet: "sha256:" + strings.Repeat("c", 64), OncekiOzet: "sha256:" + strings.Repeat("d", 64), OncekiProduction: strings.Repeat("e", 40)}
	return []akis.Kanit{{Urun: u, Kapsam: []akis.PR{{No: 12, Yazar: "ornek", Birlestiren: "ekip", SHA: u.KaynakSHA, BasSHA: strings.Repeat("f", 40), KanitOzeti: strings.Repeat("2", 64)}}}}, nil
}

func kosu(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	for ad, icerik := range map[string]string{"ekip.liste": "# ekip\nekip\n", "ozet": "", "cikti": ""} {
		if err := os.WriteFile(ad, []byte(icerik), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for ad, deger := range map[string]string{
		"CD_ACIK": "true", "GITHUB_EVENT_NAME": "workflow_dispatch", "GITHUB_JOB": "plan", "GITHUB_REF": "refs/heads/main",
		"GITHUB_WORKFLOW_REF": politika.TamDepo + "/.github/workflows/toplu-yayin.yml@refs/heads/main",
		"GITHUB_WORKFLOW_SHA": strings.Repeat("1", 40), "GITHUB_SHA": strings.Repeat("1", 40),
		"GITHUB_REPOSITORY": politika.TamDepo, "GITHUB_RUN_ID": "55", "GITHUB_RUN_ATTEMPT": "2",
		"URUNLER": "skymail-frontend", "KAYNAK_SHA": "", "YASAK_GOC": "", "GERI_AL": "false", "DUZELTME": "false",
		"GITHUB_STEP_SUMMARY": "ozet", "GITHUB_OUTPUT": "cikti", "GH_TOKEN": "yerel",
	} {
		t.Setenv(ad, deger)
	}
}

func oku(t *testing.T, yol string) string {
	t.Helper()
	b, err := os.ReadFile(yol)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestGirdi(t *testing.T) {
	kosu(t)
	for ad, deger := range map[string]string{
		"CD_ACIK": "", "GITHUB_JOB": "yayin", "GITHUB_EVENT_NAME": "push", "GITHUB_REF": "refs/heads/yan",
		"GITHUB_WORKFLOW_REF": "yan", "GITHUB_WORKFLOW_SHA": strings.Repeat("2", 40),
		"GITHUB_REPOSITORY": "catal/skylab-infra", "GITHUB_RUN_ID": "0", "GITHUB_RUN_ATTEMPT": "1\nX=2",
		"GITHUB_SHA": "ana", "URUNLER": "skymail-frontend,skymail-frontend", "KAYNAK_SHA": "abcd", "YASAK_GOC": "V1",
		"GERI_AL": "true", "DUZELTME": "evet", "GH_TOKEN": "",
	} {
		t.Run(ad, func(t *testing.T) {
			t.Setenv(ad, deger)
			if err := calistir(t.Context(), "plan", okuma(kanit), nil); err == nil {
				t.Fatal("geçersiz girdi kabul edildi")
			}
			if _, err := os.Stat("plan.json"); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("plan yazıldı")
			}
		})
	}
	t.Setenv("GERI_AL", "true")
	t.Setenv("KAYNAK_SHA", strings.Repeat("a", 40))
	g, err := girdi("plan")
	if err != nil || !g.GeriAl || g.Urunler[0].KaynakSHA != os.Getenv("KAYNAK_SHA") {
		t.Fatal("açık geri alma hedefi taşınmadı")
	}
	if g.Urunler[0].Duzeltme {
		t.Fatal("istenmeyen düzeltme işareti")
	}
	t.Setenv("DUZELTME", "true")
	if g, err = girdi("plan"); err != nil || !g.GeriAl || !g.Urunler[0].Duzeltme {
		t.Fatal("düzeltme işareti taşınmadı")
	}
	if _, err := girdi("yayinla"); err == nil {
		t.Fatal("bilinmeyen kip kabul edildi")
	}
}

func TestPlanDUR(t *testing.T) {
	kosu(t)
	err := calistir(t.Context(), "plan", okuma(func(akis.Girdi) ([]akis.Kanit, error) { return nil, errors.New("gizli-ayrinti") }), nil)
	if err == nil || strings.Contains(err.Error(), "gizli-ayrinti") || oku(t, "ozet") != "" || oku(t, "cikti") != "" {
		t.Fatal("eksik kanıt veya ham hata")
	}
	if err := os.WriteFile("plan.json", []byte("eski"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := calistir(t.Context(), "plan", okuma(kanit), nil); err == nil || oku(t, "plan.json") != "eski" || oku(t, "cikti") != "" {
		t.Fatal("önceki dosya kabul edildi veya değişti")
	}
}

func TestDegisiklikYok(t *testing.T) {
	kosu(t)
	f, err := os.Create("gunluk")
	if err != nil {
		t.Fatal(err)
	}
	eski := os.Stdout
	os.Stdout = f
	err = calistir(t.Context(), "plan", okuma(func(akis.Girdi) ([]akis.Kanit, error) { return nil, akis.ErrDegisiklikYok }), nil)
	os.Stdout = eski
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	if s := oku(t, "gunluk"); s != "Ana dal ile canlı aynı, yayınlanacak değişiklik yok.\n" {
		t.Fatalf("ileti: %q", s)
	}
	// Özetler boş kalınca iş akışı yapıt yüklemez ve onay işini atlar.
	if _, err := os.Stat("plan.json"); !errors.Is(err, os.ErrNotExist) || oku(t, "ozet") != "" || oku(t, "cikti") != "" {
		t.Fatal("yayınlanacak değişiklik yokken plan veya çıktı yazıldı")
	}
}

type yanit func(*http.Request) (*http.Response, error)

func (y yanit) RoundTrip(r *http.Request) (*http.Response, error) { return y(r) }

type prova struct {
	kosu    github.Kosu
	is      github.Is
	yapit   github.Yapit
	onay    string
	yetkili func(string, int64) bool
	ekDosya bool
	cift    bool
	ham     string
}

// GitHub istemcisinin gerçek zip okuyucusunu, ağa çıkmadan ve yalnız GET kabul ederek çalıştır.
func (p *prova) istemci(t *testing.T) *github.Istemci {
	t.Helper()
	iste := func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet {
			t.Fatal("yazma isteği")
		}
		res := &http.Response{Header: make(http.Header), StatusCode: http.StatusOK, Body: http.NoBody}
		if r.URL.Host == "yapit.invalid" {
			if r.Header.Get("Authorization") != "" {
				t.Fatal("jeton imzalı adrese taşındı")
			}
			var b bytes.Buffer
			z := zip.NewWriter(&b)
			w, err := z.Create("plan.json")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(w, p.ham); err != nil {
				t.Fatal(err)
			}
			if p.ekDosya {
				if _, err := z.Create("ek"); err != nil {
					t.Fatal(err)
				}
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			res.Body = io.NopCloser(&b)
			return res, nil
		}
		var veri any
		switch strings.TrimPrefix(r.URL.Path, "/repos/"+politika.TamDepo+"/actions/") {
		case "runs/55":
			veri = p.kosu
		case "runs/55/attempts/2/jobs":
			veri = map[string]any{"jobs": []github.Is{p.is}, "total_count": 1}
		case "runs/55/approvals":
			res.Body = io.NopCloser(strings.NewReader(p.onay))
			return res, nil
		case "runs/55/artifacts":
			if r.URL.Query().Get("name") != "plan-2" {
				t.Fatal("başka deneme")
			}
			liste := []github.Yapit{p.yapit}
			if p.cift {
				liste = append(liste, p.yapit)
			}
			veri = map[string]any{"artifacts": liste}
		case "artifacts/45/zip":
			res.StatusCode = http.StatusFound
			res.Header.Set("Location", "https://yapit.invalid/plan")
			return res, nil
		default:
			t.Fatal("beklenmeyen istek")
		}
		b, err := json.Marshal(veri)
		if err != nil {
			t.Fatal(err)
		}
		res.Body = io.NopCloser(bytes.NewReader(b))
		return res, nil
	}
	return &github.Istemci{Sahip: politika.Sahip, Depo: politika.Depo, HTTP: &http.Client{Transport: yanit(iste)}, Jeton: github.SabitJeton("yerel")}
}

func (p *prova) dogrula(t *testing.T, o akis.Okuyucu) error {
	t.Helper()
	g, err := girdi("dogrula")
	if err != nil {
		t.Fatal(err)
	}
	return (onayDenetimi{gh: p.istemci(t), yetkili: p.yetkili}).dogrula(t.Context(), g, o)
}

func TestYapitVeOnay(t *testing.T) {
	kosu(t)
	if err := calistir(t.Context(), "plan", okuma(kanit), nil); err != nil {
		t.Fatal(err)
	}
	ham := oku(t, "plan.json")
	if _, err := plan.Ayristir([]byte(ham)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(oku(t, "ozet"), plan.Ozet([]byte(ham))) {
		t.Fatal("özet yok")
	}
	for _, s := range strings.Fields(oku(t, "cikti")) {
		ad, deger, _ := strings.Cut(s, "=")
		t.Setenv(strings.ToUpper(ad), deger)
	}
	if os.Getenv("PLAN_SHA256") != plan.Ozet([]byte(ham)) || len(os.Getenv("KANIT_SHA256")) != 64 {
		t.Fatal("bağlayıcı çıktılar yok")
	}
	t.Setenv("GITHUB_JOB", "yayin")
	t.Setenv("YAPIT_ID", "45")
	t.Setenv("GITHUB_STEP_SUMMARY", "sonuc")
	if err := os.WriteFile("sonuc", nil, 0600); err != nil {
		t.Fatal(err)
	}
	an := time.Now().UTC().Truncate(time.Second)
	depo := &github.Depo{TamAd: politika.TamDepo}
	p := prova{
		ham:     ham,
		kosu:    github.Kosu{ID: 55, Deneme: 2, Yol: ".github/workflows/toplu-yayin.yml", Olay: "workflow_dispatch", Dal: "main", SHA: os.Getenv("GITHUB_SHA"), Depo: depo, BasDepo: depo, Baslama: an.Add(-time.Minute)},
		is:      github.Is{ID: 9, Ad: "yayin", KosuID: 55, Deneme: 2, Durum: "in_progress", Olusturma: an, Baslama: &an},
		yapit:   github.Yapit{ID: 45, Ad: "plan-2", Boyut: 512, Olusturma: an},
		onay:    `[{"state":"approved","environments":[{"name":"production"}],"user":{"login":"sahte-onaylayici","id":73}}]`,
		yetkili: func(ad string, id int64) bool { return ad == "sahte-onaylayici" && id == 73 },
	}
	p.is.RunnerID = new(int64)
	*p.is.RunnerID = 1
	p.is.Adimlar = append(p.is.Adimlar, struct {
		Ad string `json:"name"`
	}{"dogrula"})
	p.yapit.Kosu.ID = 55
	p.yapit.Kosu.BasSHA = p.kosu.SHA
	t.Run("eksik denetim", func(t *testing.T) {
		if err := calistir(t.Context(), "dogrula", okuma(kanit), nil); err == nil {
			t.Fatal("istemci olmadan onay verildi")
		}
		var onaylar []github.Onay
		if err := json.Unmarshal([]byte(p.onay), &onaylar); err != nil {
			t.Fatal(err)
		}
		if (onayDenetimi{}).onayli(onaylar) {
			t.Fatal("kural olmadan onay verildi")
		}
	})
	t.Run("gerçek kural sahte hesabı reddeder", func(t *testing.T) {
		err := calistir(t.Context(), "dogrula", okuma(kanit), p.istemci(t))
		if err == nil || err.Error() != "production ortamı için geçerli onay bulunamadı" {
			t.Fatalf("sahte hesap gerçek onay denetiminde durmadı: %v", err)
		}
	})
	for ad, degistir := range map[string]func(*prova){
		"onay yok":       func(p *prova) { p.onay = "[]" },
		"kimlik":         func(p *prova) { p.onay = strings.ReplaceAll(p.onay, `"id":73`, `"id":1`) },
		"ad":             func(p *prova) { p.onay = strings.ReplaceAll(p.onay, "sahte-onaylayici", "baska") },
		"kural yok":      func(p *prova) { p.yetkili = nil },
		"ortam":          func(p *prova) { p.onay = strings.ReplaceAll(p.onay, "production", "production-config") },
		"ret":            func(p *prova) { p.onay = strings.ReplaceAll(p.onay, "approved", "rejected") },
		"deneme":         func(p *prova) { p.kosu.Deneme++ },
		"çatal":          func(p *prova) { p.kosu.BasDepo = nil },
		"koşucu yok":     func(p *prova) { p.is.RunnerID = nil },
		"adım yok":       func(p *prova) { p.is.Adimlar = nil },
		"yanlış iş":      func(p *prova) { p.is.Ad = "eski" },
		"yanlış yapıt":   func(p *prova) { p.yapit.ID++ },
		"önceki koşu":    func(p *prova) { p.yapit.Kosu.ID++ },
		"önceki commit":  func(p *prova) { p.yapit.Kosu.BasSHA = strings.Repeat("2", 40) },
		"geçersiz süre":  func(p *prova) { p.yapit.SuresiDoldu = true },
		"büyük":          func(p *prova) { p.yapit.Boyut = politika.EnBuyukPlan + 1 },
		"erken":          func(p *prova) { p.yapit.Olusturma = an.Add(-time.Hour) },
		"geç":            func(p *prova) { p.yapit.Olusturma = an.Add(time.Second) },
		"çift":           func(p *prova) { p.cift = true },
		"fazladan dosya": func(p *prova) { p.ekDosya = true },
		"değişmiş bayt":  func(p *prova) { p.ham += " " },
	} {
		t.Run(ad, func(t *testing.T) {
			q := p
			degistir(&q)
			if err := q.dogrula(t, okuma(func(akis.Girdi) ([]akis.Kanit, error) {
				t.Fatal("onay veya yapıt geçerli olmadan ürün yeniden okundu")
				return nil, nil
			})); err == nil {
				t.Fatal("geçersiz kayıt kabul edildi")
			}
		})
	}
	t.Run("kanıt özeti", func(t *testing.T) {
		t.Setenv("KANIT_SHA256", strings.Repeat("0", 64))
		if err := p.dogrula(t, okuma(kanit)); err == nil {
			t.Fatal("değişen kanıt geçti")
		}
	})
	if oku(t, "sonuc") != "" {
		t.Fatal("başarısız işte sonuç yazıldı")
	}
	if err := (&yapit{son: time.Now()}).sonucuYaz("eski plan"); err == nil || oku(t, "sonuc") != "" {
		t.Fatal("yeniden okuma sırasında süresi dolan plan onaylandı")
	}
	cikti := oku(t, "cikti")
	sayi := 0
	yeni := okuma(func(g akis.Girdi) ([]akis.Kanit, error) {
		sayi++
		k, err := kanit(g)
		if err == nil {
			k[0].Girmeyen = []int{13}
		}
		return k, err
	})
	if err := p.dogrula(t, yeni); err != nil {
		t.Fatal(err)
	}
	if sayi != 1 || oku(t, "cikti") != cikti || oku(t, "plan.json") != ham {
		t.Fatal("tekrar okuma sayısı, iş çıktısı veya plan değişti")
	}
	if s := oku(t, "sonuc"); !strings.Contains(s, "Ajana teslim edilmedi") || !strings.Contains(s, "Yayın yapılmadı") ||
		!strings.Contains(s, "#13") || strings.Contains(s, `"payload"`) || strings.Contains(s, "deploy:toplu") {
		t.Fatal("gölge sınırı veya sonradan birleşen PR bilgisi yok")
	}
}
