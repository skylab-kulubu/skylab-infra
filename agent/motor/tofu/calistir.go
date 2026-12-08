package tofu

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// Is bir OpenTofu çağrısıdır. Yollar ana makinedeki gerçek yollardır; çalıştırıcı onları kendi gördüğü yollara
// çevirebilir (ör. systemd yalıtımında bağlanmış yollar).
type Is struct {
	// Icerik onaylı commit'in salt okur açılmış içeriği; Kok onun içindeki kök modül dizini.
	Icerik string
	Kok    string
	// Calisma bu çağrının yazabildiği tek dizin: OpenTofu'nun veri dizini (TF_DATA_DIR), plan dosyası, CLI ayarı.
	Calisma string
	// State kökün state dizini (yalnız root'un okuyabildiği; state dosyası burada).
	State  string
	Arglar []string
	// Ortam OpenTofu'nun ortam değişkenleridir (ajanın kendi ortamı geçmez).
	Ortam []string
	// Yazar: çağrı canlıya yazar (apply). Yalıtımlı çalıştırıcı birim adını buna göre seçer.
	Yazar bool
}

// Sonuc bir çağrının sonucudur. Cikti standart çıktıdır (ör. show -json); Hata standart hatadır (yalnız tam günlüğe).
type Sonuc struct {
	Kod   int
	Cikti []byte
	Hata  []byte
}

// Calistirici OpenTofu'yu koşar.
type Calistirici interface {
	Calistir(ctx context.Context, tofu string, is Is) (Sonuc, error)
}

// Dogrudan OpenTofu'yu ajanın kendi kullanıcısıyla, temiz bir ortamla alt süreç olarak koşar (CI ve testler). Ağ ve
// dosya sistemi yalıtımı yoktur; sunucuda Systemd çalıştırıcısı kullanılır.
type Dogrudan struct{}

// Calistir OpenTofu'yu koşar. Çıkış kodu sıfır olmayan çağrı hata değildir (plan -detailed-exitcode 2 döner); hata
// yalnız süreç başlatılamadığında döner.
func (Dogrudan) Calistir(ctx context.Context, tofu string, is Is) (Sonuc, error) {
	c := exec.CommandContext(ctx, tofu, append([]string{"-chdir=" + is.Kok}, is.Arglar...)...)
	c.Env = is.Ortam
	c.Dir = is.Calisma
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGTERM) }
	var out, serr bytes.Buffer
	c.Stdout, c.Stderr = &out, &serr
	err := c.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return Sonuc{Kod: ee.ExitCode(), Cikti: out.Bytes(), Hata: serr.Bytes()}, nil
	}
	if err != nil {
		return Sonuc{}, err
	}
	return Sonuc{Cikti: out.Bytes(), Hata: serr.Bytes()}, nil
}

// temelOrtam OpenTofu'nun her çağrıda aldığı ortamdır: ajanın ortamı geçmez; ev dizini ve geçici dizin çalışma
// dizininde, kullanıcı girişi ve sürüm denetimi kapalı.
// TMPDIR'in yolu kısa tutulur: sağlayıcı OpenTofu'yla Unix soketinden konuşur ve soket yolu 108 baytı aşamaz.
func temelOrtam(calisma string) []string {
	return []string{
		"PATH=/usr/bin:/bin",
		"HOME=" + filepath.Join(calisma, "ev"),
		"TMPDIR=" + filepath.Join(calisma, "gecici"),
		"TF_DATA_DIR=" + filepath.Join(calisma, "veri"),
		"TF_IN_AUTOMATION=1",
		"TF_INPUT=0",
		"CHECKPOINT_DISABLE=1",
		"LANG=C.UTF-8",
	}
}

// calismaDizini bir çağrının çalışma dizinini kurar (0700).
func calismaDizini(kok string) (string, error) {
	if err := os.MkdirAll(kok, 0o700); err != nil {
		return "", err
	}
	d, err := os.MkdirTemp(kok, "is-*")
	if err != nil {
		return "", err
	}
	for _, alt := range []string{"ev", "gecici", "veri"} {
		if err := os.Mkdir(filepath.Join(d, alt), 0o700); err != nil {
			return "", err
		}
	}
	return d, nil
}

// kisalt hata metnini tam günlük için kısaltır.
func kisalt(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 4000 {
		s = s[:4000] + " …"
	}
	return s
}
