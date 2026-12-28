// gorev-plan onaylı tek seferlik görevin planını ve onay metnini yazar (gorev.yml'in ilk işi). Görevi koşmaz, hiçbir
// yere bağlanmaz: tanımı commit'ten okur, plan.json'u ve iş özetini üretir. Tanımı ajan da aynı kodla okur (agent/gorev).
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/gorev"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
)

const isAkisi = ".github/workflows/gorev.yml"

// omur planın ömrüdür. Onay bu süre içinde verilmeli ve ajan görevi bu süre içinde başlatmalı.
const omur = 12 * time.Hour

func main() {
	if err := calistir(time.Now().UTC()); err != nil {
		fmt.Fprintln(os.Stderr, "DUR —", err)
		os.Exit(1)
	}
}

func calistir(simdi time.Time) error {
	if os.Getenv("GOREV_ACIK") != "true" {
		return errors.New("görev türü kapalı")
	}
	commit := os.Getenv("GITHUB_SHA")
	if os.Getenv("GITHUB_EVENT_NAME") != "workflow_dispatch" || os.Getenv("GITHUB_REF") != "refs/heads/main" ||
		os.Getenv("GITHUB_REPOSITORY") != politika.TamDepo || os.Getenv("GITHUB_JOB") != "plan" ||
		os.Getenv("GITHUB_WORKFLOW_REF") != politika.TamDepo+"/"+isAkisi+"@refs/heads/main" || os.Getenv("GITHUB_WORKFLOW_SHA") != commit {
		return errors.New("main dalındaki elle başlatılmış iş doğrulanamadı")
	}
	kosu, err := strconv.ParseInt(os.Getenv("GITHUB_RUN_ID"), 10, 64)
	deneme, err2 := strconv.Atoi(os.Getenv("GITHUB_RUN_ATTEMPT"))
	if err != nil || err2 != nil {
		return errors.New("koşu ya da deneme numarası geçersiz")
	}
	t, err := gorev.Oku(gorev.Dizin, os.Getenv("GOREV"))
	if err != nil {
		return err
	}
	p := plan.Plan{Surum: plan.Surum, Tur: string(politika.Gorev), Ortam: politika.OrtamProductionConfig, Kosu: kosu, Deneme: deneme,
		KaynakCommit: commit, AjanSurumu: akis.AjanSurumu, Olusturma: simdi, SonGecerlilik: simdi.Add(omur), Gorev: &plan.Gorev{Ad: t.Ad, Ozet: t.Ozet}}
	ham, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	if _, err := plan.Ayristir(ham); err != nil { // ajanın okuyacağı gibi
		return err
	}
	if err := yaz("plan.json", os.O_CREATE|os.O_EXCL, string(ham)); err != nil {
		return errors.New("yeni plan.json yazılamadı")
	}
	if err := yaz(os.Getenv("GITHUB_STEP_SUMMARY"), os.O_APPEND, onayMetni(p, t, plan.Ozet(ham))); err != nil {
		return errors.New("onay metni yazılamadı")
	}
	if err := yaz(os.Getenv("GITHUB_OUTPUT"), os.O_APPEND, fmt.Sprintf("plan_sha256=%s\ndeneme=%d\n", plan.Ozet(ham), deneme)); err != nil {
		return errors.New("plan özeti aktarılamadı")
	}
	return nil
}

var reCit = regexp.MustCompile("`+")

// onayMetni onaylayıcının gördüğü metindir. Koşacak dosya olduğu gibi yazılır.
func onayMetni(p plan.Plan, t gorev.Tanim, ozet string) string {
	var b strings.Builder
	yaz := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	kod := func(l []string) string { return "`" + strings.Join(l, "`, `") + "`" }

	yaz("## Tek seferlik görev: `%s`\n", t.Ad)
	yaz("%s\n", t.Aciklama)
	if t.Kip == gorev.Teshis {
		yaz("- **Ne koşar:** salt okur bir sorgu, production'daki `%s` veritabanında, yalnız ürünün şemasını okuyabilen bir rolle. Hiçbir şey yazamaz.", t.Veritabani)
	} else {
		yaz("- **Ne koşar:** bir betik, sunucuda yetkisiz ve yalıtılmış bir birimde, en çok %d dakika. İnternete çıkabilir; sunucunun kendi servislerine ve veritabanlarına ulaşamaz.", t.SureDk)
		if len(t.Sirlar) > 0 {
			yaz("- **Kullandığı sırlar:** %s", kod(t.Sirlar))
		}
		yaz("- **Yarıda kesilirse** kendiliğinden yeniden koşmaz.")
	}
	yaz("- **Yazabileceği değerler** (GitHub'da görünür):")
	for _, c := range t.Cikti {
		if len(c.Sinif) == 0 && t.Kip == gorev.Teshis {
			yaz("  - `%s`: sayı, yalnız sunucudaki günlükte", c.Ad)
		} else if len(c.Sinif) == 0 {
			yaz("  - `%s`: sayı", c.Ad)
		} else {
			yaz("  - `%s`: %s", c.Ad, kod(c.Sinif))
		}
	}
	yaz("- Görev koşarken ürün yayınları bekler.")
	yaz("- Onay %s UTC'ye kadar geçerli. Ajan %s, commit `%s`, plan özeti `%s`.\n", p.SonGecerlilik.Format("02.01.2006 15.04"), p.AjanSurumu, p.KaynakCommit[:12], ozet)

	dosya := path.Join(gorev.Dizin, t.Ad, t.Kip.Dosya())
	yaz("### Koşacak dosya: `%s`\n", dosya)
	cit := "```"
	for _, x := range reCit.FindAllString(t.Metin, -1) {
		if len(x) >= len(cit) {
			cit = x + "`"
		}
	}
	yaz("%s%s\n%s\n%s", cit, strings.TrimPrefix(path.Ext(dosya), "."), strings.TrimSuffix(t.Metin, "\n"), cit)
	return b.String()
}

func yaz(yol string, kip int, metin string) error {
	f, err := os.OpenFile(yol, os.O_WRONLY|kip, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(metin)
	return errors.Join(err, f.Close())
}
