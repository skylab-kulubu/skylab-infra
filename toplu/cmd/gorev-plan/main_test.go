package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/gorev"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
)

var (
	simdi = time.Date(2027, 1, 5, 9, 0, 0, 0, time.UTC)
	sha   = strings.Repeat("1", 40)
	kok   = func() string { d, _ := filepath.Abs("../../.."); return d }()
)

func kosu(t *testing.T, ad, tanim, dosya, metin string) {
	t.Helper()
	t.Chdir(t.TempDir())
	dizin := filepath.Join(gorev.Dizin, ad)
	if err := os.MkdirAll(dizin, 0o755); err != nil {
		t.Fatal(err)
	}
	for yol, icerik := range map[string]string{filepath.Join(dizin, "gorev.json"): tanim, filepath.Join(dizin, dosya): metin, "ozet": "", "cikti": ""} {
		if err := os.WriteFile(yol, []byte(icerik), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for ad, deger := range map[string]string{
		"GOREV_ACIK": "true", "GOREV": ad, "GITHUB_EVENT_NAME": "workflow_dispatch", "GITHUB_JOB": "plan", "GITHUB_REF": "refs/heads/main",
		"GITHUB_WORKFLOW_REF": politika.TamDepo + "/" + isAkisi + "@refs/heads/main", "GITHUB_WORKFLOW_SHA": sha, "GITHUB_SHA": sha,
		"GITHUB_REPOSITORY": politika.TamDepo, "GITHUB_RUN_ID": "55", "GITHUB_RUN_ATTEMPT": "2", "GITHUB_STEP_SUMMARY": "ozet", "GITHUB_OUTPUT": "cikti",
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

const (
	betikTanimi = `{"surum": 1, "aciklama": "Önbelleği siler.", "kip": "betik", "sirlar": ["a", "b"], "sure_dk": 5, "cikti": [{"ad": "silinen"}, {"ad": "durum", "sinif": ["temiz", "bozuk"]}]}`
	betikMetni  = "# ``` ve ````\necho \"silinen 3\" # <b>\n"
)

func TestPlan(t *testing.T) {
	kosu(t, "olgu", betikTanimi, "betik.sh", betikMetni)
	if err := calistir(simdi); err != nil {
		t.Fatal(err)
	}
	ham := []byte(oku(t, "plan.json"))
	p, err := plan.Ayristir(ham)
	if err != nil {
		t.Fatal(err)
	}
	g, err := gorev.Oku(gorev.Dizin, "olgu")
	if err != nil {
		t.Fatal(err)
	}
	if p.Tur != "gorev" || p.Ortam != "production-config" || p.Kosu != 55 || p.Deneme != 2 || p.KaynakCommit != sha || p.AjanSurumu != akis.AjanSurumu ||
		!p.Olusturma.Equal(simdi) || !p.SonGecerlilik.Equal(simdi.Add(12*time.Hour)) || *p.Gorev != (plan.Gorev{Ad: "olgu", Ozet: g.Ozet}) {
		t.Errorf("%+v", p)
	}
	if c := oku(t, "cikti"); c != "plan_sha256="+plan.Ozet(ham)+"\ndeneme=2\n" {
		t.Errorf("çıktı %q", c)
	}
	m := oku(t, "ozet")
	for _, bek := range []string{"## Tek seferlik görev: `olgu`\n\nÖnbelleği siler.\n", "en çok 5 dakika", "- **Kullandığı sırlar:** `a`, `b`\n", "  - `silinen`: sayı\n  - `durum`: `temiz`, `bozuk`\n",
		"Onay 05.01.2027 21.00 UTC'ye kadar geçerli", plan.Ozet(ham), "### Koşacak dosya: `gorevler/olgu/betik.sh`\n\n`````sh\n" + betikMetni + "`````\n"} {
		if !strings.Contains(m, bek) {
			t.Errorf("onay metninde %q yok:\n%s", bek, m)
		}
	}
	// Var olan planın üstüne yazılmaz.
	if err := calistir(simdi); err == nil {
		t.Error("ikinci plan yazıldı")
	}
}

func TestTeshisMetni(t *testing.T) {
	kosu(t, "olgu", `{"surum": 1, "aciklama": "Sayar.", "kip": "teshis", "veritabani": "skynotify", "cikti": [{"ad": "satir"}]}`, "sorgu.sql", "SELECT 'satir', 1")
	if err := calistir(simdi); err != nil {
		t.Fatal(err)
	}
	m := oku(t, "ozet")
	for _, bek := range []string{"salt okur bir sorgu, production'daki `skynotify` veritabanında", "  - `satir`: sayı, yalnız sunucudaki günlükte\n", "```sql\nSELECT 'satir', 1\n```\n"} {
		if !strings.Contains(m, bek) {
			t.Errorf("%q yok:\n%s", bek, m)
		}
	}
	if strings.Contains(m, "betik") || strings.Contains(m, "sırlar") {
		t.Errorf("teşhis betik gibi anlatılıyor:\n%s", m)
	}
}

func TestPlanDurur(t *testing.T) {
	for ad, d := range map[string][2]string{
		"kapalı":            {"GOREV_ACIK", ""},
		"başka tetikleyici": {"GITHUB_EVENT_NAME", "push"},
		"başka dal":         {"GITHUB_REF", "refs/heads/x"},
		"başka depo":        {"GITHUB_REPOSITORY", "x/skylab-infra"},
		"başka iş":          {"GITHUB_JOB", "gorev"},
		"başka akış":        {"GITHUB_WORKFLOW_REF", politika.TamDepo + "/.github/workflows/x.yml@refs/heads/main"},
		"akış başka commit": {"GITHUB_WORKFLOW_SHA", strings.Repeat("2", 40)},
		"koşu yok":          {"GITHUB_RUN_ID", ""},
		"deneme sıfır":      {"GITHUB_RUN_ATTEMPT", "0"},
		"tanımı olmayan ad": {"GOREV", "yok"},
		"dizinden çıkan ad": {"GOREV", "../olgu"},
	} {
		t.Run(ad, func(t *testing.T) {
			kosu(t, "olgu", betikTanimi, "betik.sh", betikMetni)
			t.Setenv(d[0], d[1])
			if err := calistir(simdi); err == nil {
				t.Error("plan yazıldı")
			}
			if _, err := os.Stat("plan.json"); err == nil || oku(t, "cikti") != "" || oku(t, "ozet") != "" {
				t.Error("yarım çıktı kaldı")
			}
		})
	}
}

// Depodaki her görev kurallara uyar ve iş akışının seçeneklerinde bir kez geçer; akışta tanımı olmayan görev yoktur.
func TestDepodakiGorevler(t *testing.T) {
	es, err := os.ReadDir(filepath.Join(kok, gorev.Dizin))
	if err != nil {
		t.Fatal(err)
	}
	var tanimli []string
	for _, e := range es {
		if !e.IsDir() {
			continue
		}
		if _, err := gorev.Oku(filepath.Join(kok, gorev.Dizin), e.Name()); err != nil {
			t.Errorf("%s: %v", e.Name(), err)
		}
		tanimli = append(tanimli, e.Name())
	}
	_, y, _ := strings.Cut(oku(t, filepath.Join(kok, isAkisi)), "\n        options:\n")
	var secenek []string
	for _, x := range regexp.MustCompile(`(?m)\A(?:          - \S+\n)+`).FindAllString(y, 1) {
		secenek = strings.Fields(strings.ReplaceAll(x, "- ", ""))
	}
	if len(tanimli) == 0 || !slices.Equal(tanimli, secenek) {
		t.Errorf("tanımlı görevler %v, akıştaki seçenekler %v", tanimli, secenek)
	}
}
