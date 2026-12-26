// Toplu yayın gölge kipte plan üretir ve web onayından sonra yeniden doğrular.
// Ürünler ve GitHub kayıtları için yalnız okuma işlemleri vardır.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
	"github.com/skylab-kulubu/skylab-infra/toplu/etiket"
	"github.com/skylab-kulubu/skylab-infra/toplu/kaynak"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "Kullanım: toplu-yayin plan | dogrula")
		os.Exit(2)
	}
	jeton := os.Getenv("GH_TOKEN")
	gh := &github.Istemci{Sahip: politika.Sahip, Depo: politika.Depo, Jeton: github.SabitJeton(jeton)}
	ctx, iptal := context.WithTimeout(context.Background(), 15*time.Minute)
	err := calistir(ctx, os.Args[1], kaynak.Yeni(jeton), gh)
	iptal()
	if err != nil {
		fmt.Fprintln(os.Stderr, "DUR —", err)
		fmt.Fprintln(os.Stderr, "Gölge doğrulama yayın yapmadı. Geri alma gerekmiyor.")
		os.Exit(1)
	}
}

var (
	sha  = regexp.MustCompile("^[0-9a-f]{40}$")
	ozet = regexp.MustCompile("^[0-9a-f]{64}$")
)

const isAkisi = ".github/workflows/toplu-yayin.yml"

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
	if os.Getenv("URUNLER") != "skymail-frontend" || os.Getenv("YASAK_GOC") != "" {
		return g, errors.New("gölge kip yalnız skymail-frontend ürününü destekler, yasak_goc boş olmalı")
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
	g.Urunler = []akis.Istek{{Ad: "skymail-frontend", KaynakSHA: hedef, Duzeltme: duzeltme}}
	g.AjanSurumu = akis.AjanSurumu
	g.Simdi = time.Now().UTC()
	return g, nil
}

func calistir(ctx context.Context, kip string, o akis.Okuyucu, gh *github.Istemci) error {
	g, err := girdi(kip)
	if err != nil {
		return err
	}
	if kip == "plan" {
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
	return (onayDenetimi{gh: gh, yetkili: politika.OnaylayiciMi}).dogrula(ctx, g, o)
}

func (d onayDenetimi) dogrula(ctx context.Context, g akis.Girdi, o akis.Okuyucu) error {
	beklenen, kanitOzeti := os.Getenv("PLAN_SHA256"), os.Getenv("KANIT_SHA256")
	if !ozet.MatchString(beklenen) || !ozet.MatchString(kanitOzeti) {
		return errors.New("plan veya kanıt özeti eksik ya da geçersiz")
	}
	y, err := d.onayliPlan(ctx, g)
	if err != nil {
		return err
	}
	g.Simdi = time.Now().UTC()
	// Aynı gövdeyi yalnız bellek içi prova kullanır. Komut gövdeyi
	// yayımlamaz ve bir göndericiye aktarmaz.
	c, _, err := akis.TeslimAdayi(ctx, g, o, y.ham, beklenen, kanitOzeti, time.Now)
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

func yaz(yol string, kip int, b []byte) error {
	f, err := os.OpenFile(yol, os.O_WRONLY|kip, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Close())
}
