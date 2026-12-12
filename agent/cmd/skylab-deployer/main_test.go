package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// Komutun gerçek sinyal ve çıkış yolunu ayrı süreçte, herhangi bir hizmete bağlanmadan sınar.
func TestOlcumIptalCikisi(t *testing.T) {
	if komut := os.Getenv("OLCUM_TEST_KOMUTU"); komut != "" {
		os.Args = []string{"skylab-deployer", komut}
		komutSatiri(func(ctx context.Context, _ string, _ ayar, _ io.Writer) error {
			durum := os.Getenv("OLCUM_TEST_DURUMU")
			if durum == "tamam" {
				return nil
			}
			if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
				os.Exit(90)
			}
			select {
			case <-ctx.Done():
				switch durum {
				case "yazım hatası":
					return errors.Join(ctx.Err(), errors.New("örnek rapor hatası"))
				case "geç iptal":
					return nil
				}
				return ctx.Err()
			case <-time.After(5 * time.Second):
				os.Exit(91)
				return nil
			}
		})
		return
	}
	for _, ornek := range []struct {
		komut, durum string
		kod          int
	}{
		{"dokploy-olc", "iptal", 1},
		{"dokploy-olc", "yazım hatası", 1},
		{"dokploy-olc", "geç iptal", 1},
		{"dokploy-olc", "tamam", 0},
		{"calis", "iptal", 0},
		{"bir-kez", "iptal", 0},
	} {
		c := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestOlcumIptalCikisi$")
		c.Env = []string{"OLCUM_TEST_KOMUTU=" + ornek.komut, "OLCUM_TEST_DURUMU=" + ornek.durum}
		var hata bytes.Buffer
		c.Stderr = &hata
		if err := c.Run(); err != nil && c.ProcessState == nil {
			t.Fatal(err)
		}
		if kod := c.ProcessState.ExitCode(); kod != ornek.kod {
			t.Errorf("%s %s: çıkış %d, beklenen %d", ornek.komut, ornek.durum, kod, ornek.kod)
		}
		if ornek.kod == 1 && hata.String() != "skylab-deployer: ölçüm iptal edildi, raporu kullanmayın\n" {
			t.Errorf("%s: iptal mesajı eksik veya hata ayrıntısı sızdı", ornek.durum)
		}
	}
}
