package tofu

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strings"
)

// Yedekleyici şifreli state dosyasının bir kopyasını sunucu dışına koyar.
type Yedekleyici interface {
	// Yukle yerel dosyayı ad (göreli nesne adı, ör. "dokploy/2026-12-08/101500Z-abc.tfstate") ile yükler.
	Yukle(ctx context.Context, yerel, ad string) error
}

// Rclone state kopyasını sunucunun gece yedeğinin kullandığı nesne deposuna (R2) rclone ile yükler. Ayrı bir
// kimlik açılmaz: gece yedeğinin rclone ayarı (yalnız root okur) ve kovası kullanılır, nesneler ayrı bir önek
// altına gider. Kova kilidi nesneleri bir süre silinemez ve üzerine yazılamaz tutar; bu yüzden her yükleme yeni bir
// ad taşır. State OpenTofu'nun şifrelemesiyle zaten şifrelidir; kovaya açık metin gitmez.
type Rclone struct {
	// Ikili rclone'un yolu (boşsa /usr/bin/rclone).
	Ikili string
	// Ayar rclone ayar dosyası (gece yedeğinin).
	Ayar string
	// Hedef rclone hedefidir: "<uzak>:<kova>/<önek>" (ör. "r2:<kova>/tofu-state").
	Hedef string
}

var reHedef = regexp.MustCompile(`^[a-z0-9_-]+:[a-z0-9][a-z0-9.-]*(/[A-Za-z0-9._-]+)*$`)
var reNesne = regexp.MustCompile(`^[a-z0-9-]+/[0-9]{4}-[0-9]{2}-[0-9]{2}/[0-9]{6}Z-[0-9a-f]{12}\.tfstate$`)

// HedefGecerli yedek hedefinin rclone biçimine uyduğunu söyler.
func HedefGecerli(hedef string) bool { return reHedef.MatchString(hedef) }

// Yukle dosyayı yükler (rclone copyto; Content-MD5 ile).
func (r Rclone) Yukle(ctx context.Context, yerel, ad string) error {
	if !HedefGecerli(r.Hedef) || !reNesne.MatchString(ad) {
		return errors.New("yedek hedefi ya da nesne adı geçersiz")
	}
	if fi, err := os.Stat(r.Ayar); err != nil || fi.Mode().Perm()&0o077 != 0 {
		return errors.New("rclone ayarı yok ya da başkalarınca okunabilir")
	}
	ikili := r.Ikili
	if ikili == "" {
		ikili = "/usr/bin/rclone"
	}
	c := exec.CommandContext(ctx, ikili, "--config", r.Ayar, "copyto", "--retries", "3", yerel, strings.TrimSuffix(r.Hedef, "/")+"/"+path.Clean(ad))
	c.Env = []string{"PATH=/usr/bin:/bin", "HOME=/nonexistent", "RCLONE_CACHE_DIR=" + os.TempDir()}
	var serr bytes.Buffer
	c.Stderr = &serr
	if err := c.Run(); err != nil {
		// rclone hata metni nesne adresini taşıyabilir; yalnız sınıf.
		return fmt.Errorf("rclone çıkışı: %v", err)
	}
	return nil
}
