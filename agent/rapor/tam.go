package rapor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// VarsayilanTamGunluk sunucudaki tam günlük dizinidir (systemd LogsDirectory=skylab-deployer; kurulum bilet 07).
const VarsayilanTamGunluk = "/var/log/skylab-deployer"

// TamGunluk, ayrıntılı teknik günlüktür: hata metinleri (iç adresler dahil) burada kalır, GitHub'a gitmez. Dizin 0700,
// dosyalar 0600, günde bir dosya. Sır yazılmaz: çağıran token, parola ya da anahtar geçirmez (istemciler hata
// iletilerine onları koymaz).
type TamGunluk struct {
	Dizin string
	Saat  func() time.Time
	mu    sync.Mutex
}

// Yaz bir satır ekler.
func (t *TamGunluk) Yaz(format string, a ...any) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	simdi := time.Now().UTC()
	if t.Saat != nil {
		simdi = t.Saat().UTC()
	}
	if err := os.MkdirAll(t.Dizin, 0o700); err != nil {
		return err
	}
	if fi, err := os.Lstat(t.Dizin); err != nil || !fi.IsDir() || fi.Mode().Perm()&0o077 != 0 {
		return errors.New("tam günlük dizini başkalarına açık ya da dizin değil")
	}
	yol := filepath.Join(t.Dizin, simdi.Format("2006-01-02")+".log")
	f, err := os.OpenFile(yol, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	satir := simdi.Format(time.RFC3339) + " " + strings.ReplaceAll(fmt.Sprintf(format, a...), "\n", " ⏎ ") + "\n"
	_, werr := f.WriteString(satir)
	return errors.Join(werr, f.Close())
}

// Uyari hata postasıdır.
type Uyari interface {
	Gonder(ctx context.Context, konu string, satirlar []Satir) error
}

// RotatorUyarisi postayı bugünkü uyarı yolundan gönderir: "openbao-rotate --send-alert KONU", gövde standart girdiden.
// Alıcı rotator.conf'taki uyarı alıcısıdır (yalnız platform sorumlusu). Konu ve gövde yalnız izinli satırlardır.
type RotatorUyarisi struct {
	Yol   string
	Komut func(ctx context.Context, yol string, arg []string, girdi []byte) error
}

// VarsayilanRotator openbao-rotate'in kurulu yeridir.
const VarsayilanRotator = "/usr/local/sbin/openbao-rotate"

// Gonder postayı gönderir. Konu Temiz'den geçmezse gönderilmez.
func (r RotatorUyarisi) Gonder(ctx context.Context, konu string, satirlar []Satir) error {
	if Temiz(konu) != nil || konu == "" || strings.HasPrefix(konu, "-") {
		return errors.New("uyarı konusu izinli biçimde değil")
	}
	var g bytes.Buffer
	for _, s := range satirlar {
		g.WriteString(s.Metin() + "\n")
	}
	g.WriteString("\nAyrıntı sunucuda: " + VarsayilanTamGunluk + "\n")
	yol := r.Yol
	if yol == "" {
		yol = VarsayilanRotator
	}
	if r.Komut != nil {
		return r.Komut(ctx, yol, []string{"--send-alert", konu}, g.Bytes())
	}
	c := exec.CommandContext(ctx, yol, "--send-alert", konu)
	c.Stdin = &g
	return c.Run()
}
