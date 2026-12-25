// Komut panel-modul, panel modüllerinin barındırma ve kayıt dosyalarını denetler ve değiştirir. Sunucuya bağlanmaz,
// yalnız depodaki dosyaları okur ve yazar.
//
//	panel-modul denetle                                          kurallar ve compose.yml güncel mi
//	panel-modul uret                                             compose.yml'yi yeniden üret
//	panel-modul terfi -satir modul.json -ozet sha256:…           yeni sürümü barındır ve kaydet
//	panel-modul geri  -modul notify                              kaydı önceki sürüme çevir
//	panel-modul kapat -modul notify                              modülü kayıttan çıkar
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/skylab-kulubu/skylab-infra/panelmodul"
)

func main() {
	if err := kos(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "panel-modul:", err)
		os.Exit(1)
	}
}

func kos(args []string) error {
	if len(args) == 0 {
		return errors.New("komut gerekli: denetle, uret, terfi, geri ya da kapat")
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	ortamAdi := f.String("ortam", "sandbox", "ortam")
	kok := f.String("kok", "panelmodul", "ortam dizinlerinin kökü")
	modul := f.String("modul", "", "modülün adı")
	satir := f.String("satir", "", "imajdan alınan modul.json dosyası")
	ozet := f.String("ozet", "", "imajın sha256 özeti")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() > 0 {
		return fmt.Errorf("fazla argüman: %q", f.Args())
	}
	ortam, err := panelmodul.OrtamBul(*ortamAdi)
	if err != nil {
		return err
	}
	d, err := panelmodul.Oku(*kok, ortam)
	if err != nil {
		return err
	}
	switch args[0] {
	case "denetle":
		return d.ComposeGuncel(*kok)
	case "uret":
	case "terfi":
		ham, err := os.ReadFile(*satir)
		if err != nil {
			return err
		}
		s, err := panelmodul.AyristirSatir(ham)
		if err != nil {
			return err
		}
		if err := d.Terfi(panelmodul.Surum{Satir: s, Ozet: *ozet}); err != nil {
			return err
		}
	case "geri":
		err = d.Geri(*modul)
	case "kapat":
		err = d.Kapat(*modul)
	default:
		return fmt.Errorf("bilinmeyen komut: %q", args[0])
	}
	if err != nil {
		return err
	}
	return d.Yaz(*kok)
}
