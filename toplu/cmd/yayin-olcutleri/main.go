// Yayın ölçütleri, onaylı yayın hattının dağıtım kayıtlarından haftalık dört ölçütü hesaplar ve koşunun özetine yazar.
// Issue'yu yalnız zamanlanmış koşu yazar, o da depo değişkeni OLCUT_ACIK "true" ise.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/skylab-kulubu/skylab-infra/toplu/olcut"
)

func main() {
	ctx, iptal := context.WithTimeout(context.Background(), 10*time.Minute)
	defer iptal()
	if err := calistir(ctx, olcut.Yeni(os.Getenv("GH_TOKEN")), time.Now()); err != nil {
		fmt.Fprintln(os.Stderr, "DUR —", err)
		os.Exit(1)
	}
}

func calistir(ctx context.Context, i *olcut.Istemci, simdi time.Time) error {
	if i.Jeton == "" {
		return errors.New("GH_TOKEN yok")
	}
	kayitlar, err := i.Oku(ctx, simdi)
	if err != nil {
		return err
	}
	metin := olcut.Hesapla(kayitlar, simdi, olcut.TamHafta).Metin()
	if err := ozetYaz(metin); err != nil {
		return errors.New("koşu özeti yazılamadı")
	}
	if os.Getenv("GITHUB_EVENT_NAME") != "schedule" || os.Getenv("OLCUT_ACIK") != "true" {
		fmt.Println("Yalnız özet yazıldı, issue'ya dokunulmadı.")
		return nil
	}
	return i.Yaz(ctx, metin)
}

func ozetYaz(metin string) error {
	yol := os.Getenv("GITHUB_STEP_SUMMARY")
	if yol == "" {
		_, err := fmt.Println(metin)
		return err
	}
	f, err := os.OpenFile(yol, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(metin)
	return errors.Join(err, f.Close())
}
