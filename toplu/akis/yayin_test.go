package akis

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/kilit"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/toplu/imaj"
)

// bellekteYayin Yazar'ın bellekteki halidir. Saat yalnız Uyu ile ilerler. Her yazım isteğini kaydeder.
type bellekteYayin struct {
	an      time.Time
	kayit   dagitim
	kayitAn time.Time

	yazilan    []string // Yayını ilerleten yazımlar.
	toparlanan []string // Duran yayının kapattıkları.
	aciklama   string   // Yayının kaydı kapatırken yazdığı açıklama.

	// Ajanın yazdıkları: hazırlık ve sonuç. Hazırlık kayıttan, sonuç bildirimden bu kadar sonra görünür.
	hazirlik, sonuc     github.DagitimDurumu
	hazirGec, sonucGec  time.Duration
	kilitte             bool // Ajan hazırlıktan önce kilidi beklediğini yazar.
	bildirim            *durumYaniti
	bildirimiYut        int // Bu kadar bildirim GitHub'a hiç ulaşmaz.
	yanitiBoz           func(*http.Response) error
	pr                  YayinPR
	prGec               time.Duration // PR'ın denetimleri açıldıktan bu kadar sonra yeşil olur.
	prAn                time.Time
	prHatasi, prOkunmaz error
	prBoz               func(*YayinPR)
	istekler            []PRIstegi
	birlesme            func(*Commit) error
	kosu                imaj.Kosu
	kosuGec             time.Duration // GHCR koşusu birleşmeden bu kadar sonra biter.
	kosuYok             int           // Bu kadar birleşme hiç koşu başlatmaz.
	birlesmeAn          time.Time
	imzaHatasi          int // Bu kadar imza okuması düşer.
	imzaSonrasi         func(*bellekteYayin)
	surumHatasi         error
	production          string
}

var (
	ajanBot  = github.Kisi{Login: "skylab-deployer[bot]", Tur: "Bot", ID: 12}
	yayinBot = github.Kisi{Login: "skylab-release[bot]", Tur: "Bot", ID: 11}
)

func yeniProva() *bellekteYayin {
	g := istek()
	k, _ := ornek(g)
	return &bellekteYayin{
		an: g.Simdi, production: k[0].Urun.OncekiProduction,
		hazirlik: github.DagitimDurumu{Durum: "in_progress", Aciklama: "hazırlık tamam", Olusturan: ajanBot},
		sonuc:    github.DagitimDurumu{Durum: "success", Olusturan: ajanBot},
		pr: YayinPR{Taban: "production", Acik: true, Kontroller: "success", Gate: "success", Birlestirme: "clean",
			Ozet: k[0].Urun.OncekiOzet},
		kosu: imaj.Kosu{
			ID: 2, Numara: 1, Deneme: 1, Ad: "GHCR", Yol: ".github/workflows/ghcr.yml", Olay: "push", Dal: "production",
			Durum: "completed", Sonuc: "success",
			Isler: []imaj.Is{{Ad: "imaj / derle", Sonuc: "skipped"}, {Ad: "imaj / terfi", Sonuc: "success", Adimlar: []imaj.Adim{
				{Ad: "Test edilmiş imajın kanıtını doğrula (attestation)", Sonuc: "success"},
				{Ad: "Test edilmiş imajı terfi ettir (yeniden derleme yok)", Sonuc: "success"},
			}}},
		},
	}
}

func (y *bellekteYayin) Simdi() time.Time { return y.an }

func (y *bellekteYayin) Uyu(ctx context.Context, d time.Duration) error {
	y.an = y.an.Add(d)
	return ctx.Err()
}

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

func (y *bellekteYayin) DagitimAc(ctx context.Context, govde json.RawMessage) (*http.Response, error) {
	if err := json.Unmarshal(govde, &y.kayit); err != nil {
		return nil, err
	}
	y.yazilan = append(y.yazilan, "kayıt")
	y.kayitAn = y.an.Truncate(time.Second)
	var d github.Dagitim
	if err := json.Unmarshal(govde, &d); err != nil {
		return nil, err
	}
	d.ID, d.SHA, d.Olusturma, d.Olusturan = 86, d.Ref, y.kayitAn, yayinBot
	return y.yanit(ctx, "POST", strings.TrimSuffix(provaKaydi, "/86"), 201, kayitYaniti{
		Dagitim: d, URL: provaKaydi, Durumlar: provaKaydi + "/statuses",
	})
}

func (y *bellekteYayin) DurumlariOku(ctx context.Context, id int64) (*http.Response, error) {
	if id != 86 {
		return nil, errors.New("başka kayıt")
	}
	liste := []durumYaniti{}
	ekle := func(id int64, d github.DagitimDurumu, an time.Time) {
		if d.Olusturma.IsZero() {
			d.Olusturma = an
		}
		liste = slices.Insert(liste, 0, durumYaniti{ID: id, Kayit: provaKaydi, DagitimDurumu: d})
	}
	if y.kilitte {
		ekle(100, github.DagitimDurumu{Durum: "queued", Aciklama: "kilit: BEKLE — ortak kilit bekleniyor", Olusturan: ajanBot}, y.kayitAn)
	}
	if !y.an.Before(y.kayitAn.Add(y.hazirGec)) {
		ekle(101, y.hazirlik, y.kayitAn.Add(y.hazirGec))
	}
	if y.bildirim != nil {
		liste = slices.Insert(liste, 0, *y.bildirim)
		if an := y.bildirim.Olusturma.Add(y.sonucGec); !y.an.Before(an) {
			ekle(103, y.sonuc, an)
		}
	}
	return y.yanit(ctx, "GET", provaKaydi+"/statuses?per_page=100", 200, liste)
}

func (y *bellekteYayin) DurumYaz(ctx context.Context, id int64, durum, aciklama string) (*http.Response, error) {
	if id != 86 || ctx.Err() != nil {
		return nil, errors.New("başka kayıt ya da iptal")
	}
	s := &durumYaniti{ID: 102, Kayit: provaKaydi, DagitimDurumu: github.DagitimDurumu{
		Durum: durum, Aciklama: aciklama, Olusturma: y.an.Truncate(time.Second), Olusturan: yayinBot,
	}}
	if durum == "failure" {
		y.toparlanan, y.aciklama = append(y.toparlanan, "kayıt"), aciklama
		return y.yanit(ctx, "POST", provaKaydi+"/statuses", 201, s)
	}
	if durum != "in_progress" || aciklama != "terfi tamam" {
		return nil, errors.New("bildirim hatası")
	}
	y.yazilan = append(y.yazilan, "bildir")
	if y.bildirimiYut > 0 {
		y.bildirimiYut--
		return nil, errors.New("gizli")
	}
	y.bildirim = s
	return y.yanit(ctx, "POST", provaKaydi+"/statuses", 201, s)
}

func (y *bellekteYayin) PRAc(_ context.Context, i PRIstegi) (int, error) {
	y.yazilan = append(y.yazilan, "PR")
	y.istekler = append(y.istekler, i)
	if y.prHatasi != nil {
		return 0, y.prHatasi
	}
	n := len(y.istekler)
	y.prAn = y.an
	y.pr.No, y.pr.Baslik, y.pr.BasSHA, y.pr.Production = 40+n, i.Baslik, strings.Repeat("3", 39)+strconv.Itoa(n), y.production
	y.pr.Aday = Commit{SHA: y.pr.BasSHA, Agac: i.Agac, Ebeveyn: i.Ebeveyn, Konu: i.Baslik}
	return y.pr.No, nil
}

func (y *bellekteYayin) PRDurumu(_ context.Context, no int) (YayinPR, error) {
	if no != y.pr.No {
		return YayinPR{}, errors.New("PR bulunamadı")
	}
	if y.prOkunmaz != nil {
		return YayinPR{}, y.prOkunmaz
	}
	pr := y.pr
	if y.prBoz != nil {
		y.prBoz(&pr)
	}
	if y.an.Before(y.prAn.Add(y.prGec)) {
		pr.Kontroller, pr.Gate, pr.Birlestirme = "pending", "", "unknown"
	}
	return pr, nil
}

func (y *bellekteYayin) Birlestir(_ context.Context, no int, basSHA, baslik, _ string) (Commit, error) {
	y.yazilan = append(y.yazilan, "squash")
	if no != y.pr.No || basSHA != y.pr.BasSHA {
		return Commit{}, ErrBirlesmedi
	}
	c := Commit{SHA: strings.Repeat("4", 39) + strconv.Itoa(len(y.istekler)), Agac: y.pr.Aday.Agac, Ebeveyn: y.production, Konu: baslik}
	y.production, y.birlesmeAn = c.SHA, y.an
	if y.birlesme != nil {
		if err := y.birlesme(&c); err != nil {
			return Commit{}, err
		}
	}
	return c, nil
}

func (y *bellekteYayin) Temizle(_ context.Context, no int) error {
	y.toparlanan = append(y.toparlanan, "PR "+strconv.Itoa(no))
	return nil
}

func (y *bellekteYayin) Surum(_ context.Context, k Kanit, production string) (string, error) {
	if production != y.production || k.Urun.Ad != "skymail-frontend" || k.Surum != "v1.2.0" || k.SurumNotu != "### Yeni\n\n- örnek (#32)\n" {
		return "", errors.New("sürüm hedefi")
	}
	y.yazilan = append(y.yazilan, "sürüm")
	return "v1.2.0", y.surumHatasi
}

func (y *bellekteYayin) Kosular(_ context.Context, s string) ([]imaj.Kosu, error) {
	if s != y.production {
		return nil, errors.New("başka commit")
	}
	if len(y.istekler) <= y.kosuYok {
		return nil, nil
	}
	k := y.kosu
	k.SHA = s
	if y.an.Before(y.birlesmeAn.Add(y.kosuGec)) {
		k.Durum, k.Sonuc = "in_progress", ""
	}
	return []imaj.Kosu{k}, nil
}

func (y *bellekteYayin) Ozet(context.Context, string, string) (string, error) {
	return "sha256:" + strings.Repeat("c", 64), nil
}

func (y *bellekteYayin) Dogrula(context.Context, string, string) error {
	if y.imzaHatasi > 0 {
		y.imzaHatasi--
		return errors.New("imza yok")
	}
	if y.imzaSonrasi != nil {
		y.imzaSonrasi(y)
	}
	return nil
}

func (y *bellekteYayin) Saglik(context.Context, string) (int, error) {
	panic("terfide sandbox çağrısı yok")
}

func (y *bellekteYayin) Derleme(context.Context, string) (string, error) {
	panic("terfide sandbox çağrısı yok")
}

// GitHub 256 karakterden uzun başlığı reddeder. PR numaraları sığmazsa sayıları yazılır, hepsi gövdede kalır.
func TestUzunBaslik(t *testing.T) {
	for _, d := range []struct {
		pr   int
		kisa bool
	}{{1, false}, {27, false}, {28, true}, {200, true}} {
		v := yayin{u: plan.Urun{Ad: "skymail-frontend", KaynakSHA: strings.Repeat("a", 40)}, iz: "(toplu 123456789012)", c: Cikti{Kanitlar: []Kanit{{}}}}
		for no := range d.pr {
			v.c.Kanitlar[0].Kapsam = append(v.c.Kanitlar[0].Kapsam, PR{No: 1000 + no})
		}
		baslik, govde := v.metin(strings.Repeat("e", 40))
		son := fmt.Sprintf(" #%d (toplu 123456789012)", 999+d.pr)
		if d.kisa {
			son = fmt.Sprintf(" — skymail-frontend %d PR (toplu 123456789012)", d.pr)
		}
		if n := utf8.RuneCountInString(baslik + " (#12345)"); n > 256 || !strings.HasSuffix(baslik, son) || strings.Count(govde, "- #") != d.pr {
			t.Errorf("%d PR, %d karakter: %s", d.pr, n, baslik)
		}
	}
}

func TestYayinPRiGocleriSayar(t *testing.T) {
	yeni, geride := plan.Goc{Surum: "20261228100000"}, plan.Goc{Surum: "20261227100000", KaynaktaYok: true}
	v := yayin{u: plan.Urun{Ad: "skynotify-backend", Gocler: &plan.Gocler{Yeni: []plan.Goc{yeni}, Arada: []plan.Goc{geride}}},
		c: Cikti{Kanitlar: []Kanit{{Gocler: []Goc{{Goc: geride, Dosya: "20261227100000_b.up.sql"}, {Goc: yeni, Dosya: "20261228100000_a.up.sql"}}}}}}
	if _, govde := v.metin(""); !strings.Contains(govde, "\nGöçler: `20261228100000_a.up.sql`.\n") {
		t.Error(govde)
	}
	v.u.Gocler.Yeni = nil
	if _, govde := v.metin(""); !strings.Contains(govde, "\nGöç yok.\n") {
		t.Error(govde)
	}
}

func (y *bellekteYayin) calistir(t *testing.T) (Sonuc, error) {
	t.Helper()
	g := gercekIstek()
	c := hazir(t, g)
	return Yayinla(t.Context(), g, okuma(ornek), c.Plan, c.Ozet, c.KanitOzeti, y)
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
	s, err := y.calistir(t)
	if err != nil || !slices.Equal(y.yazilan, []string{"kayıt", "PR", "squash", "bildir", "sürüm"}) ||
		s != (Sonuc{Evre: EvreYayinda, Kayit: 86, PR: 41, Production: y.production, Surum: "v1.2.0"}) {
		t.Fatalf("sıra %v: %+v %v", y.yazilan, s, err)
	}
	if !slices.Equal(y.toparlanan, []string{"PR 41"}) {
		t.Fatalf("birleşen PR'ın dalı silinmedi ya da kayıt kapatıldı: %v", y.toparlanan)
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
	i := y.istekler[0]
	if i.Dal != "release/toplu-312-2-1" || i.Baslik != "Yayın: main (aaaaaaa) production'a — skymail-frontend #32 (toplu 312)" ||
		i.Agac != strings.Repeat("b", 40) || i.Ebeveyn != strings.Repeat("e", 40) ||
		!strings.Contains(i.Govde, "- #32\n") || !strings.Contains(i.Govde, "https://github.com/skylab-kulubu/skylab-infra/actions/runs/312") {
		t.Fatalf("PR isteği: %+v", i)
	}
}

// Beklenen her adım gecikir, hiçbiri hata sayılmaz.
func TestYayinBekler(t *testing.T) {
	y := yeniProva()
	bas := y.an
	y.hazirGec, y.kilitte = 60*time.Minute, true
	y.prGec, y.kosuGec, y.sonucGec = 30*time.Minute, 20*time.Minute, 3*time.Hour
	y.imzaHatasi = 2
	if _, err := y.calistir(t); err != nil {
		t.Fatalf("%v: %v", y.yazilan, err)
	}
	if gecen := y.an.Sub(bas); gecen < 290*time.Minute || gecen > 295*time.Minute {
		t.Fatalf("beklenen süre %v", gecen)
	}
}

// Bütün beklemeler sınırına dayansa bile iş, GitHub'ın iş süresinden (360 dakika) önce biter ve kaydı kapatabilir.
func TestEnUzunYayin(t *testing.T) {
	// PR, birleşme ve terfi hazırlığın ömrü içindedir: eskimiş hazırlığın üstüne bildirim yazılmaz.
	if ara := 2*prSuresi + kosuArama + kosuSuresi; ara > politika.HazirlikOmru {
		t.Fatalf("ara beklemeler %v", ara)
	}
	toplam := hazirlikSuresi + politika.HazirlikOmru + ajanPayi + surumSuresi
	if toplam > 350*time.Minute {
		t.Fatalf("beklemelerin toplamı %v", toplam)
	}
	if ajanPayi <= kilit.VarsayilanBekleme().EnCok {
		t.Fatal("ajanın kilit beklemesi kapsanmadı")
	}
	y := yeniProva()
	y.hazirGec, y.sonucGec = 90*time.Minute, 24*time.Hour
	bas := y.an
	if s, err := y.calistir(t); err == nil || s.Evre != EvreTeslim || len(y.toparlanan) != 1 {
		t.Fatalf("%+v %v %v", s, err, y.toparlanan)
	}
	if gecen := y.an.Sub(bas); gecen < 335*time.Minute || gecen > 336*time.Minute {
		t.Fatalf("ajan %v beklendi", gecen)
	}
}

func TestYayinDurur(t *testing.T) {
	onceki := strings.Repeat("9", 40)
	bozSonra := func(f func(*bellekteYayin)) func(*bellekteYayin) {
		return func(y *bellekteYayin) { y.imzaSonrasi = f }
	}
	const degismedi, ilerledi = "toplu yayın durdu, production dalı değişmedi", "toplu yayın durdu, production dalı ilerledi, sunucuya bildirilmedi"
	for _, v := range []struct {
		ad       string
		yazilan  []string
		evre     Evre
		aciklama string // Boşsa kaydı yayın kapatmaz.
		acikPR   bool
		boz      func(*bellekteYayin)
	}{
		{"başka durum yazarı", []string{"kayıt"}, EvreYok, degismedi, false, func(y *bellekteYayin) { y.hazirlik.Olusturan.Login = "baska" }},
		{"hazırlık gelecekte", []string{"kayıt"}, EvreYok, degismedi, false, func(y *bellekteYayin) { y.hazirlik.Olusturma = y.an.Add(2 * time.Minute) }},
		{"hazırlık gelmedi", []string{"kayıt"}, EvreYok, degismedi, false, func(y *bellekteYayin) { y.hazirGec = 2 * time.Hour }},
		{"ajan kilitte kaldı", []string{"kayıt"}, EvreYok, degismedi, false, func(y *bellekteYayin) { y.hazirGec, y.kilitte = 2*time.Hour, true }},
		{"ajan hazırlıkta durdu", []string{"kayıt"}, EvreYok, "", false, func(y *bellekteYayin) { y.hazirlik.Durum = "failure" }},
		{"PR açılamadı", []string{"kayıt", "PR"}, EvreYok, degismedi, false, func(y *bellekteYayin) { y.prHatasi = errors.New("gizli") }},
		{"PR okunamadı", []string{"kayıt", "PR"}, EvreYok, degismedi, true, func(y *bellekteYayin) { y.prOkunmaz = errors.New("gizli") }},
		{"denetimler bitmedi", []string{"kayıt", "PR"}, EvreYok, degismedi, true, func(y *bellekteYayin) { y.prGec = 41 * time.Minute }},
		{"denetim kırmızı", []string{"kayıt", "PR"}, EvreYok, degismedi, true, func(y *bellekteYayin) { y.pr.Kontroller = "failure" }},
		{"zorunlu iş hiç gelmedi", []string{"kayıt", "PR"}, EvreYok, degismedi, true, func(y *bellekteYayin) { y.pr.Gate = "" }},
		{"zorunlu iş atlandı", []string{"kayıt", "PR"}, EvreYok, degismedi, true, func(y *bellekteYayin) { y.pr.Gate = "skipped" }},
		{"çakışma", []string{"kayıt", "PR"}, EvreYok, degismedi, true, func(y *bellekteYayin) { y.pr.Birlestirme = "dirty" }},
		{"dal koruması bırakmadı", []string{"kayıt", "PR"}, EvreYok, degismedi, true, func(y *bellekteYayin) { y.pr.Birlestirme = "blocked" }},
		{"arada yayın", []string{"kayıt", "PR"}, EvreYok, degismedi, true, func(y *bellekteYayin) { y.production = onceki }},
		{"PR başka ağaç taşıyor", []string{"kayıt", "PR"}, EvreYok, degismedi, true, func(y *bellekteYayin) { y.prBoz = func(p *YayinPR) { p.Aday.Agac = onceki } }},
		{"PR production'ın üstünde değil", []string{"kayıt", "PR"}, EvreYok, degismedi, true, func(y *bellekteYayin) { y.prBoz = func(p *YayinPR) { p.Aday.Ebeveyn = onceki } }},
		{"PR ucu okunan commit değil", []string{"kayıt", "PR"}, EvreYok, degismedi, true, func(y *bellekteYayin) { y.prBoz = func(p *YayinPR) { p.BasSHA = onceki } }},
		{"özet kayması", []string{"kayıt", "PR"}, EvreYok, degismedi, true, func(y *bellekteYayin) { y.pr.Ozet = "" }},
		{"imaj önceden terfi etmiş", []string{"kayıt", "PR"}, EvreYok, degismedi, true, func(y *bellekteYayin) { y.pr.Ozet = "sha256:" + strings.Repeat("c", 64) }},
		{"imza", []string{"kayıt", "PR"}, EvreYok, degismedi, true, func(y *bellekteYayin) { y.imzaHatasi = 3 }},
		{"imza sırasında production değişti", []string{"kayıt", "PR"}, EvreYok, degismedi, true, bozSonra(func(y *bellekteYayin) { y.pr.Production = onceki })},
		{"imza sırasında imaj değişti", []string{"kayıt", "PR"}, EvreYok, degismedi, true, bozSonra(func(y *bellekteYayin) { y.pr.Ozet = "sha256:" + strings.Repeat("a", 64) })},
		{"imza sırasında PR başı değişti", []string{"kayıt", "PR"}, EvreYok, degismedi, true, bozSonra(func(y *bellekteYayin) { y.pr.BasSHA, y.pr.Aday.SHA = onceki, onceki })},
		{"imza sırasında PR kapandı", []string{"kayıt", "PR"}, EvreYok, degismedi, true, bozSonra(func(y *bellekteYayin) { y.pr.Acik = false })},
		{"imza sırasında denetimler düştü", []string{"kayıt", "PR"}, EvreYok, degismedi, true, bozSonra(func(y *bellekteYayin) { y.pr.Gate = "failure" })},
		{"imza sırasında hazırlık eskidi", []string{"kayıt", "PR"}, EvreYok, degismedi, true, bozSonra(func(y *bellekteYayin) { y.an = y.an.Add(3*time.Hour + time.Second) })},
		{"imza sırasında ajan durdu", []string{"kayıt", "PR"}, EvreYok, "", true, bozSonra(func(y *bellekteYayin) { y.hazirlik.Durum = "failure" })},
		{"GitHub birleştirmeyi reddetti", []string{"kayıt", "PR", "squash"}, EvreYok, degismedi, true, func(y *bellekteYayin) {
			y.birlesme = func(*Commit) error { return ErrBirlesmedi }
		}},
		{"birleşme belirsiz", []string{"kayıt", "PR", "squash"}, EvreBirlesti, ilerledi, false, func(y *bellekteYayin) {
			y.birlesme = func(*Commit) error { return errors.New("gizli") }
		}},
		{"squash izi", []string{"kayıt", "PR", "squash"}, EvreBirlesti, ilerledi, false, func(y *bellekteYayin) {
			y.birlesme = func(c *Commit) error { c.Konu = "yayın (toplu 313)"; return nil }
		}},
		{"squash ağacı", []string{"kayıt", "PR", "squash"}, EvreBirlesti, ilerledi, false, func(y *bellekteYayin) {
			y.birlesme = func(c *Commit) error { c.Agac = onceki; return nil }
		}},
		{"squash ebeveyni", []string{"kayıt", "PR", "squash"}, EvreBirlesti, ilerledi, false, func(y *bellekteYayin) {
			y.birlesme = func(c *Commit) error { c.Ebeveyn = onceki; return nil }
		}},
		{"yeniden derlendi", []string{"kayıt", "PR", "squash"}, EvreBirlesti, ilerledi, false, func(y *bellekteYayin) { y.kosu.Isler[0].Sonuc = "success" }},
		{"terfi koşusu kırmızı", []string{"kayıt", "PR", "squash"}, EvreBirlesti, ilerledi, false, func(y *bellekteYayin) { y.kosu.Sonuc = "failure" }},
		{"terfi koşusu bitmedi", []string{"kayıt", "PR", "squash"}, EvreBirlesti, ilerledi, false, func(y *bellekteYayin) { y.kosuGec = time.Hour }},
		{"koşu hiç gelmedi", []string{"kayıt", "PR", "squash", "PR", "squash"}, EvreBirlesti, ilerledi, false, func(y *bellekteYayin) { y.kosuYok = 2 }},
		{"bildirim hiç ulaşmadı", []string{"kayıt", "PR", "squash", "bildir", "bildir", "bildir"}, EvreBirlesti, ilerledi, false, func(y *bellekteYayin) { y.bildirimiYut = 3 }},
		{"ajan geri aldı", []string{"kayıt", "PR", "squash", "bildir"}, EvreTeslim, "", false, func(y *bellekteYayin) { y.sonuc.Durum = "failure" }},
		{"sahte başarı", []string{"kayıt", "PR", "squash", "bildir"}, EvreTeslim, "", false, func(y *bellekteYayin) { y.sonuc.Olusturan.Login = "baska" }},
		{"ajan yanıt vermedi", []string{"kayıt", "PR", "squash", "bildir"}, EvreTeslim, "", false, func(y *bellekteYayin) { y.sonucGec = 5 * time.Hour }},
		{"sürüm açılamadı", []string{"kayıt", "PR", "squash", "bildir", "sürüm"}, EvreYayinda, "", false, func(y *bellekteYayin) { y.surumHatasi = errors.New("etiket zaten var") }},
	} {
		t.Run(v.ad, func(t *testing.T) {
			y := yeniProva()
			v.boz(y)
			s, err := y.calistir(t)
			if err == nil || strings.Contains(err.Error(), "gizli") || !slices.Equal(y.yazilan, v.yazilan) || s.Evre != v.evre {
				t.Fatalf("evre %d, yazılan %v: %v", s.Evre, y.yazilan, err)
			}
			if y.aciklama != v.aciklama || slices.Contains(y.toparlanan, "kayıt") != (v.aciklama != "") {
				t.Fatalf("kaydın kapanışı %q, beklenen %q", y.aciklama, v.aciklama)
			}
			acik := len(y.toparlanan) > 0 && y.toparlanan[len(y.toparlanan)-1] == "PR "+strconv.Itoa(s.PR)
			if v.evre == EvreYok && acik != v.acikPR {
				t.Fatalf("yarım kalan PR kapatılmadı: %v", y.toparlanan)
			}
		})
	}
}

// Beklemenin düzeltmeyeceği bir PR sonucu süre dolmadan durdurur.
func TestKirmiziPRBeklenmez(t *testing.T) {
	for ad, boz := range map[string]func(*YayinPR){
		"denetim": func(p *YayinPR) { p.Kontroller = "failure" },
		"gate":    func(p *YayinPR) { p.Gate = "cancelled" },
		"çakışma": func(p *YayinPR) { p.Birlestirme = "dirty" },
	} {
		y := yeniProva()
		bas := y.an
		boz(&y.pr)
		if _, err := y.calistir(t); err == nil || y.an.Sub(bas) > time.Minute {
			t.Fatalf("%s: %v sonra %v", ad, y.an.Sub(bas), err)
		}
	}
}

func TestAjaninNedeniSuzulur(t *testing.T) {
	for aciklama, beklenen := range map[string]string{
		"sonuc: KALDI — geri alındı": "sonuc: KALDI — geri alındı",
		"":                           rapor.GizliIleti,
		"bkz. https://ornek.invalid": rapor.GizliIleti,
	} {
		y := yeniProva()
		y.sonuc.Durum, y.sonuc.Aciklama = "failure", aciklama
		if _, err := y.calistir(t); err == nil || err.Error() != "sunucudaki ajan durdu: "+beklenen {
			t.Fatalf("%q: %v", aciklama, err)
		}
	}
}

func TestOnaydanSonraDegisenKapsam(t *testing.T) {
	y := yeniProva()
	g := gercekIstek()
	c := hazir(t, g)
	okunan := 0
	oku := okuma(func(g Girdi) ([]Kanit, error) {
		okunan++
		if okunan > 1 { // PR beklenirken bir PR'a yayın engeli kondu.
			return nil, errors.New("gizli")
		}
		return ornek(g)
	})
	s, err := Yayinla(t.Context(), g, oku, c.Plan, c.Ozet, c.KanitOzeti, y)
	if !errors.Is(err, ErrKanit) || s.Evre != EvreYok || !slices.Equal(y.yazilan, []string{"kayıt", "PR"}) || okunan != 1+denemeSayisi {
		t.Fatalf("%d okuma, %v: %v", okunan, y.yazilan, err)
	}
}

func TestEksikKosuBirKezTetiklenir(t *testing.T) {
	y := yeniProva()
	y.kosuYok = 1
	bas := y.an
	s, err := y.calistir(t)
	if err != nil || s.PR != 42 || s.Production != y.production || !slices.Equal(y.yazilan, []string{"kayıt", "PR", "squash", "PR", "squash", "bildir", "sürüm"}) {
		t.Fatalf("%v: %+v %v", y.yazilan, s, err)
	}
	if gecen := y.birlesmeAn.Sub(bas); gecen < kosuArama {
		t.Fatalf("koşu %v beklenmeden yeniden tetiklendi", gecen)
	}
	if i := y.istekler[1]; i.Ebeveyn != strings.Repeat("4", 39)+"1" || i.Agac != y.istekler[0].Agac || i.Dal != "release/toplu-312-2-2" {
		t.Fatalf("ikinci PR birincinin üstüne aynı ağacı koymuyor: %+v", i)
	}
}

func TestGeriAlmadaSurumYok(t *testing.T) {
	g := gercekIstek()
	g.GeriAl, g.Urunler[0].KaynakSHA = true, strings.Repeat("a", 40)
	c, y := hazir(t, g), yeniProva()
	s, err := Yayinla(t.Context(), g, okuma(ornek), c.Plan, c.Ozet, c.KanitOzeti, y)
	if err != nil || s.Evre != EvreYayinda || s.Surum != "" || y.yazilan[len(y.yazilan)-1] != "bildir" || !strings.HasPrefix(y.istekler[0].Baslik, "Geri alma: ") {
		t.Fatalf("%v: %+v %v", y.yazilan, s, err)
	}
}
