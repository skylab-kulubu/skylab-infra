package akis

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/imaj"
)

// bellekteYayin provaYazari'nın tek uygulamasıdır. Her yazım isteğini kaydeder.
type bellekteYayin struct {
	an                   time.Time
	kayit                dagitim
	yazilan              []string
	durumlar             []github.DagitimDurumu
	bildirim             *durumYaniti
	yanitiBoz            func(*http.Response) error
	pr                   yayinPR
	birlesen             commit
	kosu                 imaj.Kosu
	onay                 politika.Kisi
	yetkili              func(string, int64) bool
	imzaHatasi, surumYok bool
	eksikKosu            int
	imzaSonrasi          func(*yayinPR)
	prBekleme            time.Duration
}

func yeniProva() *bellekteYayin {
	g := istek()
	k, _ := ornek(g)
	u := k[0].Urun
	bas := strings.Repeat("3", 40)
	kaynak := commit{SHA: bas, Agac: u.Agac, Ebeveyn: u.OncekiProduction, Konu: "yayın (toplu 312)"}
	sonuc := kaynak
	sonuc.SHA = strings.Repeat("4", 40)
	bot := github.Kisi{Login: "skylab-deployer[bot]", Tur: "Bot", ID: 12}
	return &bellekteYayin{
		an: g.Simdi, onay: politika.Kisi{Login: "sahte-onaylayici", ID: 73},
		yetkili: func(ad string, id int64) bool { return ad == "sahte-onaylayici" && id == 73 },
		durumlar: []github.DagitimDurumu{
			{Durum: "in_progress", Aciklama: "hazırlık tamam", Olusturan: bot, Olusturma: g.Simdi},
			{Durum: "success", Olusturan: bot, Olusturma: g.Simdi},
		},
		pr: yayinPR{No: 41, Baslik: kaynak.Konu, Aday: kaynak, BasSHA: bas, Taban: "production", Acik: true, Kontroller: "success", Gate: "success",
			Birlestirme: "CLEAN", Production: u.OncekiProduction, Ozet: u.OncekiOzet},
		birlesen: sonuc,
		kosu: imaj.Kosu{
			ID: 2, Numara: 1, Deneme: 1, Ad: "GHCR", Yol: ".github/workflows/ghcr.yml", Olay: "push", Dal: "production",
			SHA: sonuc.SHA, Durum: "completed", Sonuc: "success",
			Isler: []imaj.Is{{Ad: "imaj / derle", Sonuc: "skipped"}, {Ad: "imaj / terfi", Sonuc: "success", Adimlar: []imaj.Adim{
				{Ad: "Test edilmiş imajın kanıtını doğrula (attestation)", Sonuc: "success"},
				{Ad: "Test edilmiş imajı terfi ettir (yeniden derleme yok)", Sonuc: "success"},
			}}},
		},
	}
}

func (y *bellekteYayin) simdi() time.Time { return y.an }

// Prova yalnız yanıt üretir. İstek bilgileri hangi kayda ait olduğunu
// denetlemek için kullanılır. Ağ bağlantısı kurulmaz.
const provaKaydi = "https://api.github.com/repos/skylab-kulubu/skylab-infra/deployments/86"

func (y *bellekteYayin) yanit(ctx context.Context, yontem, yol string, kod int, v any) (*http.Response, error) {
	istek, err := http.NewRequestWithContext(ctx, yontem, yol, nil)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	r := &http.Response{
		Request: istek, StatusCode: kod, Header: make(http.Header),
		Body: io.NopCloser(bytes.NewReader(b)), ContentLength: int64(len(b)),
	}
	if y.yanitiBoz != nil {
		return r, y.yanitiBoz(r)
	}
	return r, nil
}

func (y *bellekteYayin) dagitimAc(ctx context.Context, govde json.RawMessage) (*http.Response, error) {
	if err := json.Unmarshal(govde, &y.kayit); err != nil {
		return nil, err
	}
	y.yazilan = append(y.yazilan, "kayıt")
	var d github.Dagitim
	if err := json.Unmarshal(govde, &d); err != nil {
		return nil, err
	}
	d.ID, d.SHA, d.Olusturma = 86, d.Ref, y.an.Truncate(time.Second)
	d.Olusturan = github.Kisi{Login: "skylab-release[bot]", Tur: "Bot", ID: 11}
	return y.yanit(ctx, "POST", strings.TrimSuffix(provaKaydi, "/86"), 201, kayitYaniti{
		Dagitim: d, URL: provaKaydi, Durumlar: provaKaydi + "/statuses",
	})
}
func (y *bellekteYayin) durumlariOku(ctx context.Context, id int64) (*http.Response, error) {
	if id != 86 {
		return nil, errors.New("başka kayıt")
	}
	d := []durumYaniti{{DagitimDurumu: y.durumlar[0], ID: 101, Kayit: provaKaydi}}
	if y.bildirim != nil {
		d = []durumYaniti{{DagitimDurumu: y.durumlar[1], ID: 103, Kayit: provaKaydi}, *y.bildirim, d[0]}
	}
	return y.yanit(ctx, "GET", provaKaydi+"/statuses?per_page=100", 200, d)
}
func (y *bellekteYayin) prHazirla(u plan.Urun, iz string) (yayinPR, error) {
	y.yazilan = append(y.yazilan, "PR")
	y.an = y.an.Add(y.prBekleme)
	if u.Ad != "skymail-frontend" || iz != "(toplu 312)" {
		return yayinPR{}, errors.New("yanlış ürün veya iz")
	}
	return y.pr, nil
}

func (y *bellekteYayin) prDurumu(no int) (yayinPR, error) {
	if no != y.pr.No {
		return yayinPR{}, errors.New("PR bulunamadı")
	}
	return y.pr, nil
}

func (y *bellekteYayin) squash(no int, basSHA, iz string) (commit, error) {
	y.yazilan = append(y.yazilan, "squash")
	if no != 41 || basSHA != y.pr.Aday.SHA || iz != "(toplu 312)" {
		return commit{}, errors.New("baş değişti")
	}
	return y.birlesen, nil
}
func (y *bellekteYayin) bosCommit(ebeveyn, iz string) (commit, error) {
	y.yazilan = append(y.yazilan, "yeniden tetikle")
	y.kosu.SHA = strings.Repeat("5", 40)
	return commit{SHA: y.kosu.SHA, Ebeveyn: ebeveyn, Agac: y.birlesen.Agac, Konu: "tekrar " + iz}, nil
}
func (y *bellekteYayin) bildir(ctx context.Context, id int64, aciklama string) (*http.Response, error) {
	if id != 86 || aciklama != "terfi tamam" {
		return nil, errors.New("bildirim hatası")
	}
	y.yazilan = append(y.yazilan, "bildir")
	y.bildirim = &durumYaniti{ID: 102, Kayit: provaKaydi, DagitimDurumu: github.DagitimDurumu{
		Durum: "in_progress", Aciklama: aciklama, Olusturma: y.an.Truncate(time.Second),
		Olusturan: github.Kisi{Login: "skylab-release[bot]", Tur: "Bot", ID: 11},
	}}
	return y.yanit(ctx, "POST", provaKaydi+"/statuses", 201, y.bildirim)
}
func (y *bellekteYayin) surum(u plan.Urun, commitSHA string) (bool, error) {
	if commitSHA != y.kosu.SHA || u.Ad != "skymail-frontend" {
		return false, errors.New("sürüm hedefi")
	}
	if y.surumYok {
		return false, nil
	}
	y.yazilan = append(y.yazilan, "sürüm")
	return true, nil
}
func (y *bellekteYayin) Kosular(_ context.Context, s string) ([]imaj.Kosu, error) {
	if s != y.kosu.SHA {
		return nil, errors.New("başka commit")
	}
	if y.eksikKosu > 0 {
		y.eksikKosu--
		y.an = y.an.Add(3 * time.Minute)
		y.durumlar[1].Olusturma = y.an
		return nil, nil
	}
	return []imaj.Kosu{y.kosu}, nil
}
func (y *bellekteYayin) Ozet(context.Context, string, string) (string, error) {
	return "sha256:" + strings.Repeat("c", 64), nil
}
func (y *bellekteYayin) Dogrula(context.Context, string, string) error {
	if y.imzaHatasi {
		return errors.New("imza yok")
	}
	if y.imzaSonrasi != nil {
		y.imzaSonrasi(&y.pr)
	}
	return nil
}
func (y *bellekteYayin) Saglik(context.Context, string) (int, error) {
	panic("terfide sandbox çağrısı yok")
}

func (y *bellekteYayin) calistir(t *testing.T) (string, error) {
	t.Helper()
	g := istek()
	return yayinProvasi(t.Context(), g, okuma(ornek), hazir(t, g), y.onay, y.yetkili, y)
}

func TestTeslimAdayi(t *testing.T) {
	g := istek()
	ilk := hazir(t, g)
	okumaSayisi, saatSayisi := 0, 0
	oku := okuma(func(g Girdi) ([]Kanit, error) {
		okumaSayisi++
		if g.Urunler[0].KaynakSHA != strings.Repeat("a", 40) {
			t.Fatal("onaylanan ürün kaynağı sabitlenmedi")
		}
		return ornek(g)
	})
	saat := func() time.Time {
		saatSayisi++
		if okumaSayisi != 1 {
			t.Fatal("son saat kanıtlar toplanmadan okundu")
		}
		return g.Simdi.Add(politika.EnUzunPlanOmru - time.Nanosecond)
	}
	c, govde, err := TeslimAdayi(t.Context(), g, oku, ilk.Plan, ilk.Ozet, ilk.KanitOzeti, saat)
	if err != nil || okumaSayisi != 1 || saatSayisi != 1 || !bytes.Equal(c.Plan, ilk.Plan) || c.KanitOzeti != ilk.KanitOzeti {
		t.Fatalf("tek yeniden okuma veya plan bağı bozuk: %v", err)
	}
	var d, yuk map[string]json.RawMessage
	if json.Unmarshal(govde, &d) != nil || len(d) != 6 ||
		string(d["ref"]) != `"`+g.KaynakCommit+`"` || string(d["environment"]) != `"production"` ||
		string(d["task"]) != `"deploy:toplu"` || string(d["auto_merge"]) != "false" || string(d["required_contexts"]) != "[]" {
		t.Fatal("teslim taslağının alanları uyuşmadı")
	}
	if json.Unmarshal(d["payload"], &yuk) != nil || len(yuk) != 4 ||
		string(yuk["surum"]) != "1" || string(yuk["kosu"]) != "312" || string(yuk["deneme"]) != "2" ||
		string(yuk["plan_sha256"]) != `"`+plan.Ozet(ilk.Plan)+`"` {
		t.Fatal("yük, onaylanan deneme ve ham planla uyuşmadı")
	}
}

func TestGecersizTeslimAdayi(t *testing.T) {
	g := istek()
	for ad, boz := range map[string]func(*Girdi, *Cikti){
		"koşu":        func(g *Girdi, _ *Cikti) { g.Kosu++ },
		"deneme":      func(g *Girdi, _ *Cikti) { g.Deneme++ },
		"ajan sürümü": func(g *Girdi, _ *Cikti) { g.AjanSurumu = "v9.0.0" },
		"ürün":        func(g *Girdi, _ *Cikti) { g.Urunler[0].Ad = "baska" },
		"ham bayt":    func(_ *Girdi, c *Cikti) { c.Plan = append(c.Plan, ' ') },
		"kanıt":       func(_ *Girdi, c *Cikti) { c.KanitOzeti = c.Ozet },
	} {
		t.Run(ad, func(t *testing.T) {
			x, ilk := istek(), hazir(t, g)
			boz(&x, &ilk)
			c, govde, err := TeslimAdayi(t.Context(), x, okuma(ornek), ilk.Plan, ilk.Ozet, ilk.KanitOzeti, func() time.Time { return g.Simdi })
			if err == nil || govde != nil || c.Plan != nil || c.OnayMetni != "" {
				t.Fatal("geçersiz denemede teslim taslağı üretildi")
			}
		})
	}
	ilk := hazir(t, g)
	ctx, iptal := context.WithCancel(t.Context())
	defer iptal()
	for _, v := range []struct {
		ad   string
		saat func() time.Time
	}{
		{"saat yok", nil},
		{"saat geriledi", func() time.Time { return g.Simdi.Add(-time.Second) }},
		{"yeniden okurken süre doldu", func() time.Time { return g.Simdi.Add(politika.EnUzunPlanOmru) }},
		{"son anda iptal", func() time.Time { iptal(); return g.Simdi }},
	} {
		t.Run(v.ad, func(t *testing.T) {
			c, govde, err := TeslimAdayi(ctx, g, okuma(ornek), ilk.Plan, ilk.Ozet, ilk.KanitOzeti, v.saat)
			if err == nil || govde != nil || c.Plan != nil {
				t.Fatal("geçerlilik sona erdiğinde teslim taslağı üretildi")
			}
		})
	}
}

func TestYayinSirasi(t *testing.T) {
	y := yeniProva()
	sonuc, err := y.calistir(t)
	if err != nil || sonuc != "GEÇTİ" || !slices.Equal(y.yazilan, []string{"kayıt", "PR", "squash", "bildir", "sürüm"}) {
		t.Fatalf("sıra %v: %s %v", y.yazilan, sonuc, err)
	}
	g := istek()
	d := y.kayit
	if d.Ref != g.KaynakCommit || d.Ortam != "production" || d.Gorev != "deploy:toplu" || d.Otomatik || d.Denetimler == nil || len(d.Denetimler) != 0 ||
		d.Yuk.Deneme != g.Deneme || d.Yuk.Kosu != g.Kosu || d.Yuk.Surum != 1 || d.Yuk.PlanSHA256 != hazir(t, g).Ozet {
		t.Fatalf("kayıt uyuşmadı: %+v", d)
	}
	b, _ := json.Marshal(d)
	if !strings.Contains(string(b), `"required_contexts":[]`) || !strings.Contains(string(b), `"payload":{`) || !strings.Contains(string(b), `"auto_merge":false`) {
		t.Fatal("kayıt JSON alanları eksik")
	}
}

func TestYazarIlkHatadaDurur(t *testing.T) {
	for _, v := range []struct {
		ad  string
		son string
		boz func(*bellekteYayin)
	}{
		{"kural yok", "", func(y *bellekteYayin) { y.yetkili = nil }},
		{"gerçek kural sahte hesabı reddeder", "", func(y *bellekteYayin) { y.yetkili = politika.OnaylayiciMi }},
		{"aynı kimlik başka ad", "", func(y *bellekteYayin) { y.onay.Login = "baska" }},
		{"onaysız", "", func(y *bellekteYayin) { y.onay = politika.Kisi{} }},
		{"aynı ad başka hesap", "", func(y *bellekteYayin) { y.onay.ID++ }},
		{"başka durum yazarı", "kayıt", func(y *bellekteYayin) { y.durumlar[0].Olusturan.Login = "baska" }},
		{"hazırlık eski", "kayıt", func(y *bellekteYayin) { y.an = y.an.Add(3*time.Hour + time.Second) }},
		{"hazırlık gelecekte", "kayıt", func(y *bellekteYayin) { y.durumlar[0].Olusturma = y.an.Add(time.Second) }},
		{"hazırlık yok", "kayıt", func(y *bellekteYayin) { y.durumlar[0].Durum = "queued" }},
		{"PR başı değişti", "PR", func(y *bellekteYayin) { y.pr.BasSHA = y.birlesen.SHA }},
		{"ağaç", "PR", func(y *bellekteYayin) { y.pr.Aday.Agac = y.birlesen.SHA }},
		{"ebeveyn", "PR", func(y *bellekteYayin) { y.pr.Aday.Ebeveyn = y.birlesen.SHA }},
		{"kontroller", "PR", func(y *bellekteYayin) { y.pr.Kontroller = "pending" }},
		{"zorunlu iş eksik", "PR", func(y *bellekteYayin) { y.pr.Gate = "" }},
		{"zorunlu iş atlandı", "PR", func(y *bellekteYayin) { y.pr.Gate = "skipped" }},
		{"zorunlu iş kırmızı", "PR", func(y *bellekteYayin) { y.pr.Gate = "failure" }},
		{"kontrol süresi doldu", "PR", func(y *bellekteYayin) { y.prBekleme = 40*time.Minute + time.Second }},
		{"birleştirme", "PR", func(y *bellekteYayin) { y.pr.Birlestirme = "BLOCKED" }},
		{"arada yayın", "PR", func(y *bellekteYayin) { y.pr.Production = y.birlesen.SHA }},
		{"özet kayması", "PR", func(y *bellekteYayin) { y.pr.Ozet = "" }},
		{"imza", "PR", func(y *bellekteYayin) { y.imzaHatasi = true }},
		{"imza sırasında production değişti", "PR", func(y *bellekteYayin) { y.imzaSonrasi = func(p *yayinPR) { p.Production = y.birlesen.SHA } }},
		{"imza sırasında imaj değişti", "PR", func(y *bellekteYayin) {
			y.imzaSonrasi = func(p *yayinPR) { p.Ozet = "sha256:" + strings.Repeat("a", 64) }
		}},
		{"imza sırasında PR başı değişti", "PR", func(y *bellekteYayin) {
			y.imzaSonrasi = func(p *yayinPR) { p.BasSHA = y.birlesen.SHA; p.Aday.SHA = p.BasSHA }
		}},
		{"imza sırasında kontroller düştü", "PR", func(y *bellekteYayin) { y.imzaSonrasi = func(p *yayinPR) { p.Gate = "failure" } }},
		{"imza sırasında hazırlık eskidi", "PR", func(y *bellekteYayin) { y.imzaSonrasi = func(*yayinPR) { y.an = y.an.Add(3*time.Hour + time.Second) } }},
		{"squash izi", "squash", func(y *bellekteYayin) { y.birlesen.Konu = "yayın (toplu 313)" }},
		{"squash ebeveyni", "squash", func(y *bellekteYayin) { y.birlesen.Ebeveyn = y.pr.Aday.SHA }},
		{"yeniden derlendi", "squash", func(y *bellekteYayin) { y.kosu.Isler[0].Sonuc = "success" }},
		{"koşu hiç gelmedi", "yeniden tetikle", func(y *bellekteYayin) { y.eksikKosu = 2 }},
		{"ajan reddetti", "bildir", func(y *bellekteYayin) { y.durumlar[1].Durum = "failure" }},
		{"sahte başarı", "bildir", func(y *bellekteYayin) { y.durumlar[1].Olusturan.Login = "baska" }},
	} {
		t.Run(v.ad, func(t *testing.T) {
			y := yeniProva()
			v.boz(y)
			_, err := y.calistir(t)
			var son string
			if len(y.yazilan) > 0 {
				son = y.yazilan[len(y.yazilan)-1]
			}
			if err == nil || son != v.son {
				t.Fatalf("%v: %v", y.yazilan, err)
			}
		})
	}
}

func TestEksikKosuBirKezTetiklenir(t *testing.T) {
	y := yeniProva()
	y.eksikKosu = 1
	y.surumYok = true
	sonuc, err := y.calistir(t)
	if err != nil || sonuc != "BEKLİYOR" || !slices.Equal(y.yazilan, []string{"kayıt", "PR", "squash", "yeniden tetikle", "bildir"}) {
		t.Fatalf("%v: %s %v", y.yazilan, sonuc, err)
	}
}
