package ajan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/kayit"
	"github.com/skylab-kulubu/skylab-infra/agent/kilit"
	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/rabbitmq"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

const (
	planNo = 501
	ayarNo = 502
)

// ayarDunya ayar iş akışını ve GitHub'ı oynar: plan kaydını açar, ajanın yazdığı özeti okur, onaydan sonra ayar kaydını açar.
type ayarDunya struct {
	t        *testing.T
	a        *Ajan
	cikti    *bytes.Buffer
	simdi    time.Time
	motorlar []*sahteMotor
	olaylar  []string // sırayla: motorun uygulaması, GitHub'a yazım, posta

	kayitlar   []github.Dagitim
	durumlar   map[int64][]github.DagitimDurumu // en yeni önce
	kontroller map[string]string                // ad → başlık ve satırlar
	github     error                            // yazımların hatası
}

// sahteMotor ham metni canlı durumun kendisi olan motordur.
type sahteMotor struct {
	w                  *ayarDunya
	ad, ham            string
	bos, durdu, cokuk  bool
	kapali             bool
	planlaninca        func()
	uygulaninca        func() error
	planlama, uygulama int
	satir              int // 0: tek satır
}

func (m *sahteMotor) Ad() string { return m.ad }

func (m *sahteMotor) Planla(context.Context, motor.Girdi) (motor.Plan, error) {
	m.planlama++
	if m.planlaninca != nil {
		m.planlaninca()
	}
	if m.cokuk {
		return motor.Plan{}, errors.New("ulaşılamadı")
	}
	return motor.Plan{Ham: []byte(m.ham), Bos: m.bos, Durdu: m.durdu, Kapali: m.kapali,
		Satirlar: slices.Repeat([]rapor.Satir{rapor.Yeni("plan", m.ad, rapor.Bilgi, "kaynak değişir")}, max(m.satir, 1))}, nil
}

func (m *sahteMotor) Drift(ctx context.Context, g motor.Girdi) (motor.Plan, error) {
	return m.Planla(ctx, g)
}

func (m *sahteMotor) Uygula(_ context.Context, g motor.Girdi, p motor.Plan) error {
	m.uygulama++
	m.w.olaylar = append(m.w.olaylar, m.ad)
	if _, err := kilit.Dene(m.w.a.OrtakKilit); !errors.Is(err, kilit.ErrTutuluyor) {
		m.w.t.Errorf("%s ortak kilit alınmadan uygulandı: %v", m.ad, err)
	}
	if g.Commit != sha || p.Motor != m.ad || string(p.Ham) != m.ham {
		m.w.t.Errorf("%s: girdi %+v, plan %+v", m.ad, g, p)
	}
	if m.uygulaninca != nil {
		return m.uygulaninca()
	}
	return nil
}

// ayarKur üç motorlu, ayar anahtarı açık bir ajan kurar: sandbox, production, tofu.
func ayarKur(t *testing.T) *ayarDunya {
	t.Helper()
	a, _, _, cikti, _ := kur(t)
	w := &ayarDunya{t: t, a: a, cikti: cikti, simdi: saat0, durumlar: map[int64][]github.DagitimDurumu{}, kontroller: map[string]string{}}
	for _, ad := range []string{"rabbitmq-sandbox", "rabbitmq-production", "tofu-dokploy"} {
		m := &sahteMotor{w: w, ad: ad, ham: ad + " farkı"}
		w.motorlar = append(w.motorlar, m)
		a.Motorlar = append(a.Motorlar, m)
	}
	a.Canli = &Canli{Ayar: true, GitHub: w, SahipDosyasi: a.OrtakKilit + ".sahip", Uyari: rapor.RotatorUyarisi{Komut: func(_ context.Context, _ string, arg []string, _ []byte) error {
		w.olaylar = append(w.olaylar, "posta "+arg[1])
		return nil
	}}}
	w.yenidenBaslat()
	return w
}

// yenidenBaslat ajanı aynı günlük ve ayarlarla baştan kurar.
func (w *ayarDunya) yenidenBaslat() {
	e := w.a
	saat := func() time.Time { return w.simdi }
	e.Gunluk.Saat = saat
	e.Canli.Bekleme = kilit.Bekleme{Aralik: time.Minute, EnCok: time.Hour, Saat: saat,
		Uyu: func(_ context.Context, d time.Duration) error { w.simdi = w.simdi.Add(d); return nil }}
	w.a = &Ajan{GitHub: w, Dogrulayici: &kayit.Dogrulayici{GitHub: w, Gunluk: e.Gunluk, AjanSurumu: ajanSurumu, Saat: saat}, Gunluk: e.Gunluk,
		Kapilar: e.Kapilar, OrtakKilit: e.OrtakKilit, ProcLocks: e.ProcLocks, Dokploy: e.Dokploy, Canli: e.Canli, Motorlar: e.Motorlar,
		Tam: e.Tam, Cikti: w.cikti, Saat: saat, urunler: func() []politika.Urun { return nil }}
}

func (w *ayarDunya) tur() {
	defer func() {
		if r := recover(); r != nil {
			if _, oldu := r.(surecOldu); !oldu {
				panic(r)
			}
			_ = os.Remove(w.a.OrtakKilit) // ölen sürecin kilidini çekirdek bırakır
		}
	}()
	w.simdi = w.simdi.Add(time.Minute)
	w.a.SurenleriSur(w.t.Context(), w.a.Yokla(w.t.Context()))
}

func (w *ayarDunya) kayitAc(id int64, ortam, gorev, ozet string) {
	yuk := map[string]any{"surum": 1, "kosu": kosuNo, "deneme": 1}
	if ozet != "" {
		yuk["plan_sha256"] = ozet
	}
	ham, _ := json.Marshal(yuk)
	w.simdi = w.simdi.Add(time.Minute)
	w.kayitlar = append(w.kayitlar, github.Dagitim{ID: id, SHA: sha, Ref: sha, Gorev: gorev, Ortam: ortam, Yuk: ham,
		Olusturan: github.Kisi{Login: "github-actions[bot]", Tur: "Bot"}, Olusturma: w.simdi})
}

var rePlanDurumu = regexp.MustCompile(`^plan ([0-9a-f]{64})$`)

// planla plan kaydını açar, ajanı koşturur ve iş akışının okuduğu özeti verir (yoksa boş).
func (w *ayarDunya) planla() string {
	w.kayitAc(planNo, politika.OrtamPlan, "plan", "")
	w.tur()
	for _, d := range w.durumlar[planNo] {
		if m := rePlanDurumu.FindStringSubmatch(d.Aciklama); m != nil && d.Durum == "success" {
			return m[1]
		}
	}
	return ""
}

// onayla planı onaylatır ve ayar kaydını açar.
func (w *ayarDunya) onayla() {
	w.t.Helper()
	ozet := w.planla()
	if ozet == "" {
		w.t.Fatalf("plan özeti gelmedi\n%s", w.cikti)
	}
	w.olaylar = nil
	w.simdi = w.simdi.Add(10 * time.Minute)
	w.kayitAc(ayarNo, politika.OrtamProductionConfig, "deploy:ayar", ozet)
}

// bek ayar kaydının sonucunu, uygulanan motorları ve check run'daki motor satırlarını karşılaştırır.
func (w *ayarDunya) bek(durum string, uygulanan string, satirlar ...string) {
	w.t.Helper()
	k, err := w.a.Gunluk.Kayit(ayarNo)
	if err != nil {
		w.t.Fatal(err)
	}
	var uyg []string
	for _, o := range w.olaylar {
		if !strings.Contains(o, " ") {
			uyg = append(uyg, o)
		}
	}
	gh := ""
	if l := w.durumlar[ayarNo]; len(l) > 0 {
		gh = l[0].Durum
	}
	b, _ := k.Bilgi()
	istenen := map[string]string{gunluk.DurumBitti: "success", gunluk.DurumKaldi: "failure"}[durum]
	if b.Durum != durum || gh != istenen || strings.Join(uyg, " ") != uygulanan {
		w.t.Errorf("durum %s, GitHub %q, uygulanan %q\n%s", b.Durum, gh, uyg, w.cikti)
	}
	posta := slices.Contains(w.olaylar, fmt.Sprintf("posta Ayar uygulaması durdu, kayıt %d", ayarNo))
	if posta != (durum == gunluk.DurumKaldi) {
		w.t.Errorf("posta: %v", w.olaylar)
	}
	for _, s := range satirlar {
		if !strings.Contains(w.kontroller["skylab-deployer-ayar"], s) {
			w.t.Errorf("check run'da %q yok:\n%s", s, w.kontroller["skylab-deployer-ayar"])
		}
	}
}

func (w *ayarDunya) Dagitimlar(_ context.Context, ortam string) (l []github.Dagitim, _ error) {
	for _, d := range w.kayitlar {
		if d.Ortam == ortam {
			l = append(l, d)
		}
	}
	return l, nil
}

func (w *ayarDunya) Kosu(context.Context, int64) (github.Kosu, error) {
	depo := &github.Depo{TamAd: politika.TamDepo}
	return github.Kosu{ID: kosuNo, Yol: ".github/workflows/ayar-uygula.yml", Olay: "push", Dal: "main", SHA: sha, Deneme: 1, Baslama: saat0, Depo: depo, BasDepo: depo}, nil
}
func (w *ayarDunya) KosuDenemesi(ctx context.Context, id int64, _ int) (github.Kosu, error) {
	return w.Kosu(ctx, id)
}
func (w *ayarDunya) EnSonKosu(ctx context.Context, _, _, _ string) (github.Kosu, error) {
	return w.Kosu(ctx, 0)
}
func (w *ayarDunya) IlkEbeveynde(context.Context, string, string, int) (bool, error) {
	return true, nil
}
func (w *ayarDunya) Yapitlar(context.Context, int64, string) ([]github.Yapit, error) { return nil, nil }
func (w *ayarDunya) YapitDosyasi(context.Context, int64, string, int64) ([]byte, error) {
	return nil, nil
}

func (w *ayarDunya) DenemeIsleri(context.Context, int64, int) (l []github.Is, _ error) {
	for _, d := range w.kayitlar {
		is := github.Is{Ad: "plan", KosuID: kosuNo, Deneme: 1, Durum: "in_progress", Olusturma: d.Olusturma, Baslama: &d.Olusturma, RunnerID: &d.ID}
		is.Adimlar = append(is.Adimlar, struct {
			Ad string `json:"name"`
		}{"Kayıt"})
		if d.ID == ayarNo {
			is.Ad = "uygula"
		}
		l = append(l, is)
	}
	return l, nil
}

func (w *ayarDunya) Onaylar(context.Context, int64) ([]github.Onay, error) {
	var l []github.Onay
	return l, json.Unmarshal([]byte(`[{"state": "approved", "user": {"login": "yustyy", "id": 72147465}, "environments": [{"name": "production-config"}]}]`), &l)
}

func (w *ayarDunya) DagitimDurumlari(_ context.Context, id int64) ([]github.DagitimDurumu, error) {
	return w.durumlar[id], nil
}

func (w *ayarDunya) durumEkle(id int64, durum, aciklama string) error {
	if w.github != nil {
		return w.github
	}
	w.olaylar = append(w.olaylar, "durum "+durum)
	w.durumlar[id] = append([]github.DagitimDurumu{{Durum: durum, Aciklama: aciklama, Olusturan: github.Kisi{Login: politika.AjanBot, Tur: "Bot"}}}, w.durumlar[id]...)
	return nil
}

func (w *ayarDunya) HazirlikTamamYaz(context.Context, int64) error {
	return errors.New("ayar kaydında hazırlık yok")
}
func (w *ayarDunya) DurumYaz(_ context.Context, id int64, durum string, s rapor.Satir) error {
	return w.durumEkle(id, durum, rapor.DurumAciklamasi(s))
}
func (w *ayarDunya) PlanOzetiYaz(_ context.Context, id int64, ozet string) error {
	return w.durumEkle(id, "success", "plan "+ozet)
}
func (w *ayarDunya) KontrolYaz(_ context.Context, commit, ad string, basarili bool, baslik rapor.Satir, satirlar []rapor.Satir) error {
	if w.github != nil {
		return w.github
	}
	if commit != sha {
		w.t.Errorf("check run başka commit'e: %s", commit)
	}
	w.olaylar = append(w.olaylar, "kontrol "+ad)
	w.kontroller[ad] = fmt.Sprintf("%v %s\n%s", basarili, baslik.Metin(), rapor.Ozet(satirlar))
	return nil
}

// Plan satırları özetten önce yazılır; onaydan sonra motorlar verilen sırayla, planı boş olan da uygulanır.
func TestAyarUctanUca(t *testing.T) {
	w := ayarKur(t)
	w.motorlar[0].bos = true
	w.onayla()
	if k := w.kontroller["skylab-deployer-plan"]; !strings.HasPrefix(k, "true ") || strings.Count(k, "kaynak değişir") != 3 || !strings.Contains(k, "3 motor, 2 motorda değişiklik") {
		t.Errorf("plan check run'ı:\n%s", k)
	}
	w.tur()
	w.bek(gunluk.DurumBitti, "rabbitmq-sandbox rabbitmq-production tofu-dokploy",
		"true ayar: GEÇTİ — 3 motor uygulandı", "rabbitmq-sandbox: GEÇTİ — değişiklik yoktu", "tofu-dokploy: GEÇTİ — uygulandı")
	n := len(w.olaylar)
	for range 3 {
		w.yenidenBaslat()
		w.tur()
	}
	if len(w.olaylar) != n {
		t.Errorf("biten kayıt yeniden işlendi: %v", w.olaylar[n:])
	}
}

// Onay ekranı özet gelince açılır: satırlar o anda yazılmış olmalı.
func TestAyarPlanSirasi(t *testing.T) {
	w := ayarKur(t)
	if w.planla() == "" || strings.Join(w.olaylar, ", ") != "kontrol skylab-deployer-plan, durum success" {
		t.Errorf("yazım sırası: %v", w.olaylar)
	}
}

// Planı hesaplanamayan ya da GitHub'a yazılamayan değişiklik onaya gitmez.
func TestAyarPlanDuser(t *testing.T) {
	w := ayarKur(t)
	w.motorlar[1].cokuk = true
	if ozet := w.planla(); ozet != "" {
		t.Fatalf("eksik plan onaya gitti: %s", ozet)
	}
	if d := w.durumlar[planNo]; len(d) != 1 || d[0].Durum != "failure" || !strings.HasPrefix(w.kontroller["skylab-deployer-plan"], "false plan: KALDI — bir motor planlayamadı") {
		t.Errorf("durum %v\n%s", d, w.kontroller["skylab-deployer-plan"])
	}
	if !slices.Contains(w.olaylar, fmt.Sprintf("posta Ayar planı hesaplanamadı, kayıt %d", planNo)) {
		t.Errorf("posta yok: %v", w.olaylar)
	}

	w = ayarKur(t)
	w.motorlar[0].planlaninca = func() { w.github = errors.New("503") }
	if w.planla() != "" {
		t.Fatal("yazılamayan özet okundu")
	}
	w.github = nil
	w.tur()
	if len(w.durumlar[planNo]) != 1 || w.motorlar[0].planlama != 1 {
		t.Errorf("geçici hatadan sonra yazılmalı, plan yeniden hesaplanmamalı: %v, %d", w.durumlar[planNo], w.motorlar[0].planlama)
	}

	w = ayarKur(t)
	w.motorlar[0].planlaninca = func() { w.github = errors.New("503") }
	w.planla()
	w.simdi = w.simdi.Add(2 * time.Hour)
	w.tur()
	w.github = nil
	w.tur()
	if d := w.durumlar[planNo]; len(d) != 1 || d[0].Durum != "failure" {
		t.Errorf("satırları yazılamayan plan onaya gitti: %v", d)
	}

	w = ayarKur(t)
	w.motorlar[2].satir = 1500
	if w.planla() != "" || !strings.Contains(w.kontroller["skylab-deployer-plan"], "gösterilemeyecek kadar uzun") {
		t.Errorf("kesilecek plan onaya gitti: %.200s", w.kontroller["skylab-deployer-plan"])
	}
}

// Bir motor düşerse sonrakiler hiç başlamaz; yeni bir koşu olmadan yeniden denenmez.
func TestAyarBiriDuser(t *testing.T) {
	w := ayarKur(t)
	w.onayla()
	w.motorlar[1].uygulaninca = func() error { return errors.New("yabanci.kuyruk silinemedi") }
	w.tur()
	w.yenidenBaslat()
	w.tur()
	if s := w.cikti.String() + w.kontroller["skylab-deployer-ayar"] + fmt.Sprint(w.durumlar); strings.Contains(s, "yabanci") {
		t.Errorf("motorun hata metni public satırda:\n%s", s)
	}
	w.bek(gunluk.DurumKaldi, "rabbitmq-sandbox rabbitmq-production", "rabbitmq-production: uygulama tamamlanmadı, bir kısmı yazılmış olabilir",
		"rabbitmq-sandbox: GEÇTİ — uygulandı", "rabbitmq-production: KALDI — yarıda kaldı", "tofu-dokploy: ATLANDI — hiç başlamadı")
}

// Yazmadan duran motor öbürlerini engellemez, iş yine de KALDI ile biter.
func TestAyarMotorDurur(t *testing.T) {
	for ad, dur := range map[string]func(w *ayarDunya){
		"plan":   func(w *ayarDunya) { w.motorlar[0].durdu = true; w.onayla() },
		"uygula": func(w *ayarDunya) { w.onayla(); w.motorlar[0].uygulaninca = durduran },
	} {
		w := ayarKur(t)
		dur(w)
		w.motorlar[1].uygulaninca = durduran // production, sandbox'ın kaydını bulamaz
		w.tur()
		uygulanan := "rabbitmq-production tofu-dokploy"
		if ad == "uygula" {
			uygulanan = "rabbitmq-sandbox " + uygulanan
		}
		w.bek(gunluk.DurumKaldi, uygulanan, "1 motor uygulandı; uygulanmayan: rabbitmq-sandbox, rabbitmq-production",
			"rabbitmq-sandbox: KALDI — motor durdu, hiçbir şey yazmadı", "tofu-dokploy: GEÇTİ — uygulandı")
		if ad == "plan" && !strings.Contains(w.kontroller["skylab-deployer-plan"], "rabbitmq-sandbox durdu, uygulanmaz") {
			t.Errorf("onaylayıcı durmayı görmeli:\n%s", w.kontroller["skylab-deployer-plan"])
		}
	}
}

// Yazma uçları kapalı OpenTofu motoru sunucuda ilk sıradadır; durması RabbitMQ'yu engellemez ve "yarım kaldı" denmez.
func TestAyarYazmaKapali(t *testing.T) {
	w := ayarKur(t)
	w.motorlar = slices.Concat(w.motorlar[2:], w.motorlar[:2])
	w.a.Motorlar = slices.Concat(w.a.Motorlar[2:], w.a.Motorlar[:2])
	w.onayla()
	w.motorlar[0].uygulaninca = func() error { return tofu.ErrYazmaKapali }
	w.tur()
	w.bek(gunluk.DurumKaldi, "tofu-dokploy rabbitmq-sandbox rabbitmq-production", "2 motor uygulandı; uygulanmayan: tofu-dokploy",
		"tofu-dokploy: KALDI — motor durdu, hiçbir şey yazmadı", "rabbitmq-sandbox: GEÇTİ — uygulandı", "rabbitmq-production: GEÇTİ — uygulandı")
	if strings.Contains(w.kontroller["skylab-deployer-ayar"]+fmt.Sprint(w.durumlar), "yazılmış olabilir") {
		t.Error("hiçbir şey yazılmadığı hâlde yarım kaldı denmiş")
	}
}

// Duran motorun nedeni onaydan sonra değişirse ya da motor sonradan durursa yalnız o motor uygulanmaz. Nedeni sonradan
// kalkan motor da uygulanmaz: onaylayıcı onun değişikliklerini görmedi.
func TestAyarDurmaNedeniDegisir(t *testing.T) {
	for ad, x := range map[string]struct {
		once, sonra bool
		satir       string
	}{
		"başka neden":    {true, true, "motor durdu, hiçbir şey yazmadı"},
		"sonradan durdu": {false, true, "motor durdu, hiçbir şey yazmadı"},
		"neden kalktı":   {true, false, "onaylanan planda durmuştu; yeni koşu ve yeni onay gerekir"},
	} {
		w := ayarKur(t)
		w.motorlar[0].durdu = x.once
		w.onayla()
		w.motorlar[0].durdu, w.motorlar[0].ham = x.sonra, ad
		w.tur()
		w.bek(gunluk.DurumKaldi, "rabbitmq-production tofu-dokploy", "2 motor uygulandı; uygulanmayan: rabbitmq-sandbox", "rabbitmq-sandbox: KALDI — "+x.satir)
		if !strings.Contains(w.cikti.String(), "durduğu için uygulanmaz: rabbitmq-sandbox") {
			t.Errorf("%s:\n%s", ad, w.cikti)
		}
	}
}

func durduran() error { return fmt.Errorf("%w: fark var", motor.ErrDurdu) }

// Onaydan sonra canlı değiştiyse: baştaki karşılaştırmada hiçbir şey yazılmaz; araya giren değişiklikte o motor ve sonrakiler
// uygulanmaz.
func TestAyarPlanDegisti(t *testing.T) {
	w := ayarKur(t)
	w.onayla()
	w.motorlar[2].ham = "elle değişti"
	w.tur()
	w.bek(gunluk.DurumKaldi, "", "plan onaylanandan farklı", "rabbitmq-sandbox: ATLANDI")

	w = ayarKur(t)
	w.onayla()
	w.motorlar[0].uygulaninca = func() error { w.motorlar[1].ham = "arada değişti"; return nil }
	w.tur()
	w.bek(gunluk.DurumKaldi, "rabbitmq-sandbox", "rabbitmq-production: plan onaylanandan farklı", "rabbitmq-production: ATLANDI", "tofu-dokploy: ATLANDI")

	w = ayarKur(t)
	w.onayla()
	w.a.Motorlar = w.a.Motorlar[:2] // ajan başka bir motor listesiyle yeniden başladı
	w.tur()
	w.bek(gunluk.DurumKaldi, "", "ajanın motor ayarı onaydan sonra değişti")
}

// Ajan uygulama sürerken ölürse kalan iş sürdürülmez; plan sonradan boş görünse de bitmiş sayılmaz.
func TestAyarYaridaOlur(t *testing.T) {
	w := ayarKur(t)
	w.onayla()
	w.motorlar[1].uygulaninca = func() error { panic(surecOldu{}) }
	w.tur()
	for _, m := range w.motorlar {
		m.bos, m.uygulaninca = true, nil
	}
	w.yenidenBaslat()
	w.tur()
	w.bek(gunluk.DurumKaldi, "rabbitmq-sandbox rabbitmq-production", "uygulama yarıda kaldı; yeni koşu ve yeni onay gerekir",
		"rabbitmq-sandbox: GEÇTİ", "rabbitmq-production: KALDI — yarıda kaldı", "tofu-dokploy: ATLANDI")
}

// İki motorun arasında ya da kilit beklenirken ölen ajan kaldığı yerden sürer; biten motor yeniden uygulanmaz.
func TestAyarAradaOlur(t *testing.T) {
	w := ayarKur(t)
	w.onayla()
	w.motorlar[1].planlaninca = func() {
		if w.motorlar[0].uygulama == 1 {
			panic(surecOldu{})
		}
	}
	w.tur()
	w.motorlar[1].planlaninca = nil
	w.motorlar[0].ham = "uygulandı, artık farklı"
	// Ajan ilk motorun sonucunu yazıp adımını kapatmadan ölmüş gibi.
	if k, err := w.a.Gunluk.Kayit(ayarNo); err != nil || k.AdimYaz(adimUygula+"rabbitmq-sandbox", gunluk.SonucBasladi, "") != nil {
		t.Fatal(err)
	}
	w.yenidenBaslat()
	w.tur()
	w.bek(gunluk.DurumBitti, "rabbitmq-sandbox rabbitmq-production tofu-dokploy", "3 motor uygulandı")
}

// Eskimiş plan ve yarım kalmış ürün yayını uygulamayı başlatmaz.
func TestAyarBaslamaz(t *testing.T) {
	w := ayarKur(t)
	w.onayla()
	w.motorlar[0].uygulaninca = func() error { w.simdi = w.simdi.Add(politika.EnUzunPlanOmru); return nil }
	w.tur()
	w.bek(gunluk.DurumKaldi, "rabbitmq-sandbox", "rabbitmq-production: onaylanan planın süresi doldu")

	w = ayarKur(t)
	w.onayla()
	w.yarimYayin()
	w.tur()
	if w.motorlar[0].uygulama != 0 || len(w.durumlar[ayarNo]) != 0 {
		t.Errorf("yarım yayın varken beklemeli: %v", w.olaylar)
	}
	w.simdi = w.simdi.Add(time.Hour)
	w.tur()
	w.bek(gunluk.DurumKaldi, "", "önceki bir yayın yarım kalmış")

	// Ajan iki motorun arasında öldü, yeniden başlayana dek bir ürün yayını yarım kaldı.
	w = ayarKur(t)
	w.onayla()
	w.motorlar[1].planlaninca = func() {
		if w.motorlar[0].uygulama == 1 {
			panic(surecOldu{})
		}
	}
	w.tur()
	w.motorlar[1].planlaninca = nil
	w.yarimYayin()
	w.yenidenBaslat()
	w.tur()
	if len(w.durumlar[ayarNo]) != 0 {
		t.Errorf("yarım yayın varken beklemeli: %v", w.olaylar)
	}
	w.simdi = w.simdi.Add(time.Hour)
	w.tur()
	w.bek(gunluk.DurumKaldi, "rabbitmq-sandbox", "önceki bir yayın yarım kalmış", "rabbitmq-production: ATLANDI — hiç başlamadı")
}

// yarimYayin günlüğe yarım kalmış bir ürün yayını koyar.
func (w *ayarDunya) yarimYayin() {
	w.t.Helper()
	urun, err := w.a.Gunluk.Sahiplen(gunluk.Bilgi{ID: 77, Tur: politika.Gorev, Kosu: 1, Deneme: 1, Kip: gunluk.KipGolge}, nil)
	if err == nil {
		err = errors.Join(urun.YarimYaz(gunluk.Yarim{Urun: "skymail-frontend", Yon: gunluk.YonIleri, Ozet: hedef}), urun.DurumYaz(gunluk.DurumKaldi, ""))
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

type yedekliMotor struct {
	*sahteMotor
	n     atomic.Int32
	dusus int
	asili bool
}

func (m *yedekliMotor) YedekTazele(ctx context.Context) int {
	m.n.Add(1)
	if m.asili {
		<-ctx.Done()
	}
	return m.dusus
}

// Yedek her turda sorulur; asılı kalan yükleme döngüyü tutmaz.
func TestAyarYedekDonguyuTutmaz(t *testing.T) {
	w := ayarKur(t)
	y := &yedekliMotor{sahteMotor: w.motorlar[2], asili: true}
	w.a.Motorlar[2] = y
	ctx, dur := context.WithTimeout(t.Context(), 10*time.Second)
	defer dur()
	bitti := make(chan struct{})
	go func() { _ = w.a.Calis(ctx, time.Millisecond); close(bitti) }()
	for y.n.Load() < 3 && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if ctx.Err() != nil {
		t.Errorf("döngü yüklemeyi bekledi: %d tur", y.n.Load())
	}
	dur()
	<-bitti
}

// Üst üste düşen yedek postayla bildirilir: üçüncü düşüşte, sonra günde bir.
func TestAyarYedekPostasi(t *testing.T) {
	w := ayarKur(t)
	var gonderilen []int
	for n := range 60 {
		once := len(w.olaylar)
		w.a.yedekTazele(t.Context(), "tofu-dokploy", &yedekliMotor{dusus: n})
		if len(w.olaylar) > once {
			gonderilen = append(gonderilen, n)
		}
	}
	if fmt.Sprint(gonderilen) != "[3 27 51]" || w.olaylar[0] != "posta Ayar state'inin yedeği alınamıyor" {
		t.Errorf("%v %v", gonderilen, w.olaylar)
	}
	w.a.Canli = nil
	w.a.yedekTazele(t.Context(), "tofu-dokploy", &yedekliMotor{dusus: 3})
}

// Kapalı RabbitMQ motoru GitHub'a yalnız plan kaydında sorar: onaydan sonraki bir GitHub hatası öbür motorları durdurmaz.
func TestAyarKapaliMotorBirKezSorar(t *testing.T) {
	for degisen, durum := range map[string]string{"": gunluk.DurumBitti, "rabbitmq/users.json": gunluk.DurumKaldi} {
		w := ayarKur(t)
		cokuk := false
		w.a.Motorlar[1] = &rabbitmq.Kapali{Ortam: rabbitmq.Production, SonDegisim: func(_ context.Context, commit, yol string) (string, error) {
			if cokuk {
				return "", errors.New("GitHub yanıt vermiyor")
			}
			if yol == degisen {
				return commit, nil
			}
			return "", nil
		}}
		w.onayla()
		cokuk = true
		w.yenidenBaslat()
		w.tur()
		w.bek(durum, "rabbitmq-sandbox tofu-dokploy", "motor kapalı, değişiklikleri uygulanmaz")
	}
}

// Kayıt sürerken motor açılır ya da kapanırsa neden bunu söyler; canlının değiştiği sanılmaz.
func TestAyarMotorAcilirKapanir(t *testing.T) {
	const degisti = "ajanın motor ayarı onaydan sonra değişti; yeni koşu ve yeni onay gerekir"
	kapat := func(m *sahteMotor, durdu bool) { m.kapali, m.durdu, m.bos, m.ham = true, durdu, !durdu, "kapalı" }
	ac := func(m *sahteMotor, _ bool) { m.kapali, m.durdu, m.bos, m.ham = false, false, false, "fark" }
	for ad, x := range map[string]struct {
		once, sonra func(*sahteMotor, bool)
		durdu       bool
		uygulanan   string
		satir       string
	}{
		"kapandı":               {ac, kapat, false, "", degisti},
		"açıldı":                {kapat, ac, false, "", degisti},
		"tanım değişti, açıldı": {kapat, ac, true, "rabbitmq-production tofu-dokploy", "rabbitmq-sandbox: KALDI — motor onaylanan planda kapalıydı, sonra açıldı"},
	} {
		w := ayarKur(t)
		x.once(w.motorlar[0], x.durdu)
		w.onayla()
		x.sonra(w.motorlar[0], x.durdu)
		w.tur()
		w.bek(gunluk.DurumKaldi, x.uygulanan, x.satir)
		if t.Failed() {
			t.Fatal(ad)
		}
	}
	w := ayarKur(t)
	w.onayla()
	w.motorlar[0].uygulaninca = func() error { kapat(w.motorlar[1], false); return nil }
	w.tur()
	w.bek(gunluk.DurumKaldi, "rabbitmq-sandbox", "rabbitmq-production: "+degisti)
}

// Ajanda kapalı motor planda ve sonuçta görünür, hiç uygulanmaz. Commit onun tanımlarını değiştiriyorsa iş başarılı bitmez.
func TestAyarMotorKapali(t *testing.T) {
	for _, degisti := range []bool{false, true} {
		w := ayarKur(t)
		w.motorlar[0].kapali, w.motorlar[0].durdu, w.motorlar[0].bos = true, degisti, !degisti
		w.onayla()
		if p := w.kontroller["skylab-deployer-plan"]; !strings.Contains(p, "2 motorda değişiklik; rabbitmq-sandbox kapalı, uygulanmaz") ||
			strings.Contains(strings.SplitN(p, "\n", 2)[0], "uygulanmayacak: rabbitmq-sandbox") != degisti {
			t.Errorf("plan check run'ı:\n%s", p)
		}
		w.tur()
		if degisti {
			w.bek(gunluk.DurumKaldi, "rabbitmq-production tofu-dokploy", "2 motor uygulandı; uygulanmayan: rabbitmq-sandbox", "rabbitmq-sandbox: KALDI — motor kapalı, değişiklikleri uygulanmaz")
		} else {
			w.bek(gunluk.DurumBitti, "rabbitmq-production tofu-dokploy", "2 motor uygulandı; kapalı: rabbitmq-sandbox", "rabbitmq-sandbox: ATLANDI — motor kapalı, değişiklikleri uygulanmaz")
		}
	}
}

// Ayar anahtarı kapalıyken plan sunucuda hesaplanır, GitHub'a hiçbir şey yazılmaz, onaylı ayar uygulanmaz.
func TestAyarAnahtarKapali(t *testing.T) {
	for ad, kapat := range map[string]func(a *Ajan){
		"gölge":       func(a *Ajan) { a.Canli = nil },
		"yalnız ürün": func(a *Ajan) { a.Canli.Ayar, a.Canli.Urunler = false, []string{"skymail-frontend"} },
	} {
		w := ayarKur(t)
		kapat(w.a)
		if w.planla() != "" || len(w.olaylar) > 0 {
			t.Errorf("%s: GitHub'a yazıldı: %v", ad, w.olaylar)
		}
		p, var_, err := w.a.Gunluk.AyarPlaniOku(kosuNo, 1)
		if !var_ || err != nil || len(p.Motorlar) != 3 || p.Motorlar[0].Motor != "rabbitmq-sandbox" || p.Motorlar[0].Ozet == p.Motorlar[1].Ozet {
			t.Fatalf("%s: günlükteki plan %+v, %v", ad, p, err)
		}
		w.kayitAc(ayarNo, politika.OrtamProductionConfig, "deploy:ayar", p.Ozet)
		w.tur()
		if len(w.olaylar) > 0 || !strings.Contains(w.cikti.String(), "canlı kipte uygulanırdı") {
			t.Errorf("%s: %v\n%s", ad, w.olaylar, w.cikti)
		}
	}
}

// Anahtar iş sürerken kapatılırsa ajan kayda dokunmaz; yeniden açılınca kaldığı yerden sürer.
func TestAyarAnahtarSurerkenKapanir(t *testing.T) {
	w := ayarKur(t)
	w.onayla()
	w.motorlar[0].planlaninca = func() {
		if w.motorlar[0].planlama == 3 {
			panic(surecOldu{})
		}
	}
	w.tur()
	w.a.Canli.Ayar = false
	w.yenidenBaslat()
	w.tur()
	w.tur()
	if len(w.olaylar) > 0 || strings.Count(w.cikti.String(), "canlı kip kapalı olduğu için dokunulmadı") != 1 {
		t.Errorf("%v\n%s", w.olaylar, w.cikti)
	}
	w.a.Canli.Ayar = true
	w.tur()
	w.bek(gunluk.DurumBitti, "rabbitmq-sandbox rabbitmq-production tofu-dokploy")
}

// Kilit doluysa beklenir ve bu bir kez GitHub'a yazılır; süresinde boşalmazsa hiçbir şey yazılmadan durur.
func TestAyarKilitDolu(t *testing.T) {
	w := ayarKur(t)
	w.onayla()
	k, err := kilit.Dene(w.a.OrtakKilit)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Birak()
	w.tur()
	w.bek(gunluk.DurumKaldi, "", "ortak kilit boşalmadı", "tofu-dokploy: ATLANDI — hiç başlamadı")
	if n := len(w.durumlar[ayarNo]); n != 2 {
		t.Errorf("bekleme bir kez yazılmalı: %v", w.durumlar[ayarNo])
	}
}
