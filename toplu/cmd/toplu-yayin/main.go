// Toplu yayın bir plan üretir, web onayından sonra kanıtları yeniden doğrular. CD_YAZ ürünü sayıyorsa ardından yayımlar.
// Saymıyorsa (varsayılan) doğrulamadan sonra durur ve hiçbir şey yazmaz.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
	"github.com/skylab-kulubu/skylab-infra/toplu/etiket"
	"github.com/skylab-kulubu/skylab-infra/toplu/kaynak"
	"github.com/skylab-kulubu/skylab-infra/toplu/urun"
	"github.com/skylab-kulubu/skylab-infra/toplu/yazar"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "Kullanım: toplu-yayin plan | dogrula")
		os.Exit(2)
	}
	jeton := os.Getenv("GH_TOKEN")
	gh := &github.Istemci{Sahip: politika.Sahip, Depo: politika.Depo, Jeton: github.SabitJeton(jeton)}
	// Koşu iptal edilirse GitHub önce bu sinyalleri gönderir. Yayın açık kaydını ve PR'ını kapatmaya çalışır.
	ctx, iptal := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer iptal()
	u, _ := urun.Bul(os.Getenv("URUNLER")) // Tanınmayan adı girdi reddeder.
	err := calistir(ctx, os.Args[1], kaynak.Yeni(jeton, u), gh, func() (akis.Yazar, error) { return yazarKur(u) })
	if err != nil {
		fmt.Fprintln(os.Stderr, "DUR —", err)
		var y yarimYayin
		if !errors.As(err, &y) {
			fmt.Fprintln(os.Stderr, "Yayın yapılmadı. Geri alma gerekmiyor.")
		}
		os.Exit(1)
	}
}

var (
	sha  = regexp.MustCompile("^[0-9a-f]{40}$")
	ozet = regexp.MustCompile("^[0-9a-f]{64}$")
)

const (
	isAkisi = ".github/workflows/toplu-yayin.yml"
	// okumaSuresi plan işinin ve onaydan sonraki doğrulamanın sınırıdır. Yayının beklemelerini akış sınırlar.
	okumaSuresi = 15 * time.Minute
	// kurulum yayın uygulamasının (skylab-release) bu kuruluştaki kurulum numarasıdır, gizli değildir.
	kurulum = "190442864"
)

func girdi(kip string) (akis.Girdi, error) {
	var g akis.Girdi
	if os.Getenv("CD_ACIK") != "true" {
		return g, errors.New("toplu yayın kapalı")
	}
	if !(kip == "plan" && os.Getenv("GITHUB_JOB") == "plan" || kip == "dogrula" && os.Getenv("GITHUB_JOB") == "yayin") {
		return g, errors.New("iş ile komut uyuşmuyor")
	}
	g.KaynakCommit = os.Getenv("GITHUB_SHA")
	if os.Getenv("GITHUB_EVENT_NAME") != "workflow_dispatch" || os.Getenv("GITHUB_REF") != "refs/heads/main" ||
		os.Getenv("GITHUB_REPOSITORY") != politika.TamDepo || os.Getenv("GITHUB_WORKFLOW_REF") != politika.TamDepo+"/"+isAkisi+"@refs/heads/main" ||
		os.Getenv("GITHUB_WORKFLOW_SHA") != g.KaynakCommit || !sha.MatchString(g.KaynakCommit) || os.Getenv("GH_TOKEN") == "" {
		return g, errors.New("main dalındaki elle başlatılmış iş doğrulanamadı")
	}
	var err error
	g.Kosu, err = strconv.ParseInt(os.Getenv("GITHUB_RUN_ID"), 10, 64)
	if err != nil || g.Kosu < 1 {
		return g, errors.New("koşu numarası geçersiz")
	}
	g.Deneme, err = strconv.Atoi(os.Getenv("GITHUB_RUN_ATTEMPT"))
	if err != nil || g.Deneme < 1 {
		return g, errors.New("deneme numarası geçersiz")
	}
	u, ok := urun.Bul(os.Getenv("URUNLER"))
	if !ok {
		return g, errors.New("ürün toplu yayının tablosunda olmalı")
	}
	g.YasakGoc = strings.Fields(os.Getenv("YASAK_GOC"))
	if len(g.YasakGoc) > 0 && u.Goc == nil {
		return g, errors.New("yasak_goc göçsüz üründe boş olmalı")
	}
	if slices.ContainsFunc(g.YasakGoc, func(s string) bool { return !u.Goc.Duzen.SurumMu(s) }) {
		return g, fmt.Errorf("yasak_goc bu üründe boşlukla ayrılmış %d haneli göç sürümleri taşır", u.SurumHanesi())
	}
	// CD_YAZ yazması açık ürünlerin boşlukla ayrılmış adlarıdır.
	for _, ad := range strings.Fields(os.Getenv("CD_YAZ")) {
		if _, ok := urun.Bul(ad); !ok {
			return g, errors.New("CD_YAZ yalnız toplu yayının tablosundaki ürünleri sayabilir")
		}
		g.Gercek = g.Gercek || ad == u.Ad
	}
	hedef := os.Getenv("KAYNAK_SHA")
	if hedef != "" && !sha.MatchString(hedef) {
		return g, errors.New("kaynak_sha tam commit özeti olmalı")
	}
	duzeltme := false
	for ad, x := range map[string]*bool{"GERI_AL": &g.GeriAl, "DUZELTME": &duzeltme} {
		switch os.Getenv(ad) {
		case "true":
			*x = true
		case "false":
		default:
			return g, errors.New(strings.ToLower(ad) + " yalnız true ya da false olabilir")
		}
	}
	if g.GeriAl && hedef == "" {
		return g, errors.New("geri alma için kaynak_sha zorunlu")
	}
	f, err := os.Open("ekip.liste")
	if err != nil {
		return g, errors.New("ekip.liste açılamadı")
	}
	defer f.Close()
	g.Ekip, err = etiket.EkipListesi(f)
	if err != nil {
		return g, errors.New("ekip.liste okunamadı veya geçersiz")
	}
	g.Urunler = []akis.Istek{{Ad: u.Ad, KaynakSHA: hedef, Duzeltme: duzeltme}}
	g.AjanSurumu = akis.AjanSurumu
	g.Simdi = time.Now().UTC()
	return g, nil
}

// yazarKur yayın uygulamasının kimliğini ortamdan okur. Anahtar yalnız onaylanan işe verilir.
func yazarKur(u urun.Urun) (akis.Yazar, error) {
	b, err := json.Marshal(map[string]string{"client_id": os.Getenv("YAYIN_CLIENT_ID"), "installation_id": kurulum,
		"private_key": os.Getenv("YAYIN_ANAHTARI")})
	if err != nil {
		return nil, err
	}
	k, err := github.KimlikAyristir(b)
	if err != nil {
		return nil, err
	}
	return yazar.Yeni(k, os.Getenv("GH_TOKEN"), u), nil
}

func calistir(ctx context.Context, kip string, o akis.Okuyucu, gh *github.Istemci, yazarKur func() (akis.Yazar, error)) error {
	g, err := girdi(kip)
	if err != nil {
		return err
	}
	if kip == "plan" {
		ctx, iptal := context.WithTimeout(ctx, okumaSuresi)
		defer iptal()
		c, err := akis.Hazirla(ctx, g, o)
		if errors.Is(err, akis.ErrDegisiklikYok) {
			// Plan ve çıktı yazılmaz. İş yeşil biter, onay işi atlanır.
			fmt.Println(err)
			return nil
		}
		if err != nil {
			return err
		}
		if c.Ortam != politika.OrtamProduction || c.Ozet != plan.Ozet(c.Plan) ||
			!ozet.MatchString(c.KanitOzeti) || len(c.OnayMetni) == 0 || len(c.OnayMetni) > 1<<20 {
			return errors.New("plan ve onay özeti eksik veya tutarsız")
		}
		if err := yaz("plan.json", os.O_CREATE|os.O_EXCL, c.Plan); err != nil {
			return errors.New("yeni plan.json yazılamadı")
		}
		if err := yaz(os.Getenv("GITHUB_STEP_SUMMARY"), os.O_APPEND, []byte(c.OnayMetni)); err != nil {
			return errors.New("onay özeti yazılamadı")
		}
		cikti := fmt.Sprintf("plan_sha256=%s\nkanit_sha256=%s\ndeneme=%d\n", c.Ozet, c.KanitOzeti, g.Deneme)
		if err := yaz(os.Getenv("GITHUB_OUTPUT"), os.O_APPEND, []byte(cikti)); err != nil {
			return errors.New("plan özetleri aktarılamadı")
		}
		return nil
	}
	return (onayDenetimi{gh: gh, yetkili: politika.OnaylayiciMi, yazarKur: yazarKur}).dogrula(ctx, g, o)
}

func (d onayDenetimi) dogrula(ctx context.Context, g akis.Girdi, o akis.Okuyucu) error {
	okuma, iptal := context.WithTimeout(ctx, okumaSuresi)
	defer iptal()
	beklenen, kanitOzeti := os.Getenv("PLAN_SHA256"), os.Getenv("KANIT_SHA256")
	if !ozet.MatchString(beklenen) || !ozet.MatchString(kanitOzeti) {
		return errors.New("plan veya kanıt özeti eksik ya da geçersiz")
	}
	y, err := d.onayliPlan(okuma, g)
	if err != nil {
		return err
	}
	g.Simdi = time.Now().UTC()
	if g.Gercek {
		w, err := d.yazarKur()
		if err != nil {
			return err
		}
		s, err := akis.Yayinla(ctx, g, o, y.ham, beklenen, kanitOzeti, w)
		return raporla(g.Urunler[0].Ad, s, err)
	}
	// Gölge koşu dağıtım kaydının gövdesini kurar ama göndermez.
	c, _, err := akis.TeslimAdayi(okuma, g, o, y.ham, beklenen, kanitOzeti, time.Now)
	if err != nil {
		return err
	}
	return y.sonucuYaz(c.OnayMetni)
}

func (y *yapit) sonucuYaz(onayMetni string) error {
	// Beklerken main'e giren yeni PR'lar kapsamı genişletmez. Bu son okumanın
	// “Girmeyen PR'lar” listesi ilk özettekinden daha uzun olabilir.
	metin := "### Gölge denetimi\n\nPlan ve kanıtlar yeniden doğrulandı. Kayıt taslağı yalnız bellekte oluşturuldu. Ajana teslim edilmedi. Yayın yapılmadı.\n\n" + onayMetni
	if len(metin) > 1<<20 {
		return errors.New("doğrulama özeti sınırı aştı")
	}
	if !time.Now().Before(y.son) {
		return errors.New("yeniden okuma sırasında planın süresi doldu")
	}
	if err := yaz(os.Getenv("GITHUB_STEP_SUMMARY"), os.O_APPEND, []byte(metin)); err != nil {
		return errors.New("doğrulama özeti yazılamadı")
	}
	return nil
}

// yarimYayin en az bir yazım yapıldıktan sonra duran yayındır. Ne yapılacağını iş özeti söyler.
type yarimYayin struct{ error }

func (y yarimYayin) Unwrap() error { return y.error }

func raporla(ad string, s akis.Sonuc, err error) error {
	var b strings.Builder
	if s.Kayit > 0 {
		fmt.Fprintf(&b, "- Dağıtım kaydı %d, [durumları](https://github.com/%s/deployments)\n", s.Kayit, politika.TamDepo)
	}
	if s.PR > 0 {
		fmt.Fprintf(&b, "- Yayın PR'ı [#%d](https://github.com/%s/%s/pull/%[1]d)\n", s.PR, politika.Sahip, ad)
	}
	if s.Production != "" {
		fmt.Fprintf(&b, "- Production dalı `%s`\n", s.Production)
	}
	if s.Surum != "" {
		fmt.Fprintf(&b, "- Sürüm [%s](https://github.com/%s/%s/releases/tag/%[1]s)\n", s.Surum, politika.Sahip, ad)
	}
	baslik := "Yayın tamamlandı"
	if err != nil {
		baslik = "Yayın durdu"
		fmt.Fprintf(&b, "\n%s.\n\n%s\n", err, kalan(s))
		if s.Kayit > 0 {
			err = yarimYayin{err}
		}
	}
	metin := "### " + baslik + "\n\n" + b.String()
	// Özet yazılamasa da sonuç değişmez, aynı metin günlüktedir.
	fmt.Print(metin)
	_ = yaz(os.Getenv("GITHUB_STEP_SUMMARY"), os.O_APPEND, []byte(metin))
	return err
}

// kalan yarıda duran yayında canlının halini ve sıradaki adımı söyler.
func kalan(s akis.Sonuc) string {
	switch s.Evre {
	case akis.EvreBirlesti:
		return "Production dalı ilerledi ya da ilerlemiş olabilir, sunucu değişmedi ve ajana bildirilmedi. " +
			"Hat aynı kaynağı ikinci kez yayımlamaz: kurtarma sihirbazını çalıştırın, main'e yeni bir commit birleştirin ya da `geri_al` ile eski bir kaynağa dönün."
	case akis.EvreTeslim:
		return "Terfi ajana bildirildi. Sunucudaki sonucu ajan belirler ve dağıtım kaydına yazar: önce oraya bakın."
	case akis.EvreYayinda:
		return "Yayın sunucuda doğrulandı, yalnız sürüm adımı eksik. Sürüm etiketini elle tamamlayın."
	}
	return "Production dalı ve sunucu değişmedi. Yeni deneme için iş akışını baştan başlatın."
}

func yaz(yol string, kip int, b []byte) error {
	f, err := os.OpenFile(yol, os.O_WRONLY|kip, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Close())
}
