// Komut tofu-arac, OpenTofu yapılandırmasının CI denetimidir ve CI'da OpenTofu'yu ajanla aynı sabit sürümle kurar.
// Sunucuda bu işleri ajan kendisi yapar (aynı paketlerle); bu komut yalnız CI ve geliştirme içindir.
//
// Kullanım:
//
//	tofu-arac denetle <depo kökü>          güvenlik kuralları (agent/motor/tofu/denetim); bulgu varsa çıkış 1
//	tofu-arac kur <dizin>                  OpenTofu ve sağlayıcıları özet doğrulayarak kurar; TOFU= ve
//	                                       TF_CLI_CONFIG_FILE= satırlarını yazar (GITHUB_ENV için)
//	tofu-arac kilit <kaynak>…              sabit sürüm ve özetlerden .terraform.lock.hcl metnini yazar
//	tofu-arac ozetler tofu|<kaynak>        sabit özetleri SHA256SUMS biçiminde yazar (CI imzalı listeyle karşılaştırır)
//	tofu-arac imzalar                      GPG imzalı her sabit için: ad, özet listesi, imza, anahtar adresi, parmak izi
//	                                       (sekmeyle)
//	tofu-arac kanitlar                     kaynak kanıtıyla (GitHub artifact attestation) doğrulanan her sağlayıcı için:
//	                                       ad, özet listesi, depo, iş akışı, dal, commit (sekmeyle)
//	tofu-arac kokler                       her kök için: dizin ve sağlayıcıları (boşlukla)
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/arac"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/denetim"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/sabitler"
)

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "imzalar" || os.Args[1] == "kanitlar" || os.Args[1] == "kokler") {
		listele(os.Args[1])
		return
	}
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "kullanım: tofu-arac denetle <depo> | kur <dizin> | kilit <kaynak>…")
		os.Exit(64)
	}
	ctx := context.Background()
	switch os.Args[1] {
	case "denetle":
		b, err := denetim.Denetle(os.Args[2])
		if err != nil {
			fmt.Fprintln(os.Stderr, "tofu-arac:", err)
			os.Exit(2)
		}
		for _, x := range b {
			fmt.Println(x)
		}
		if len(b) > 0 {
			fmt.Fprintf(os.Stderr, "%d bulgu\n", len(b))
			os.Exit(1)
		}
		fmt.Println("OpenTofu yapılandırması güvenlik kurallarına uyuyor")
	case "kur":
		dz, err := filepath.Abs(os.Args[2])
		if err != nil {
			fmt.Fprintln(os.Stderr, "tofu-arac:", err)
			os.Exit(2)
		}
		a, err := (&arac.Kurucu{Dizin: dz}).Kur(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "tofu-arac:", err)
			os.Exit(1)
		}
		fmt.Printf("TOFU=%s\nTF_CLI_CONFIG_FILE=%s\n", a.Tofu, a.CLIAyari)
	case "kilit":
		m, err := (&arac.Kurucu{Dizin: os.TempDir()}).KilitDosyasi(ctx, os.Args[2:])
		if err != nil {
			fmt.Fprintln(os.Stderr, "tofu-arac:", err)
			os.Exit(1)
		}
		fmt.Print(m)
	case "ozetler":
		if os.Args[2] == "tofu" {
			for p, oz := range sabitler.TofuOzetleri {
				fmt.Printf("%s  tofu_%s_%s.zip\n", oz, sabitler.TofuSurumu, p)
			}
			return
		}
		s, ok := sabitler.SaglayiciBul(os.Args[2])
		if !ok {
			fmt.Fprintln(os.Stderr, "tofu-arac: bilinmeyen sağlayıcı")
			os.Exit(1)
		}
		for p, oz := range s.Ozetler {
			fmt.Printf("%s  %s\n", oz, s.ZipAdi(p))
		}
	default:
		fmt.Fprintln(os.Stderr, "bilinmeyen komut:", os.Args[1])
		os.Exit(64)
	}
}

func listele(ne string) {
	switch ne {
	case "imzalar":
		l, i := sabitler.TofuOzetListesi()
		fmt.Printf("tofu\t%s\t%s\t%s\t%s\n", l, i, sabitler.TofuAnahtarAdresi, sabitler.TofuImzaParmakIzi)
		for _, s := range sabitler.Saglayicilar {
			if s.Kanit != nil {
				continue
			}
			l, i := s.OzetListesi()
			fmt.Printf("%s\t%s\t%s\t%s\t%s\n", s.Kaynak, l, i, s.AnahtarAdresi, s.ImzaParmakIzi)
		}
	case "kanitlar":
		for _, s := range sabitler.Saglayicilar {
			if s.Kanit == nil {
				continue
			}
			l, _ := s.OzetListesi()
			fmt.Printf("%s\t%s\t%s\t%s\t%s\t%s\n", s.Kaynak, l, s.Kanit.Depo, s.Kanit.IsAkisi, s.Kanit.Ref, s.Kanit.Commit)
		}
	case "kokler":
		for _, k := range sabitler.Kokler {
			fmt.Print(k.Dizin)
			for _, s := range k.Saglayicilar {
				fmt.Print(" " + s)
			}
			fmt.Println()
		}
	}
}
