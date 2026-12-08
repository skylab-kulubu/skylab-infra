package kilit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// ErrBosalmadi: ajan ortak kilidi (ya da çakışan işlerin bitmesini) en uzun bekleme süresince bekledi, alamadı.
// Hiçbir şey yazılmadı; dağıtım bu nedenle başarısız kapanır.
var ErrBosalmadi = errors.New("ortak kilit boşalmadı")

// Bekleme, yazım evresinin kilit ve çakışma beklemesidir. Sözleşme: 30 saniye arayla dene, en çok 60 dakika.
type Bekleme struct {
	Aralik time.Duration
	EnCok  time.Duration
	// Bildir beklemenin nedeni değişince çağrılır ("ortak kilit bekleniyor" ya da çakışma nedeni); dağıtım durumuna yazılır.
	Bildir func(neden string)
	// Uyu ve Saat testte değişir.
	Uyu  func(ctx context.Context, d time.Duration) error
	Saat func() time.Time
}

// VarsayilanBekleme sözleşmedeki değerlerdir.
func VarsayilanBekleme() Bekleme { return Bekleme{Aralik: 30 * time.Second, EnCok: 60 * time.Minute} }

func (b Bekleme) uyu(ctx context.Context, d time.Duration) error {
	if b.Uyu != nil {
		return b.Uyu(ctx, d)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func (b Bekleme) simdi() time.Time {
	if b.Saat != nil {
		return b.Saat()
	}
	return time.Now()
}

// Evre bir yazım evresidir (hazırlık, uygulama ya da geri alma; her biri ayrı). Ortak kilidi beklemeden almayı dener;
// aldıktan sonra çakışma kapılarına bakar, biri etkinse kilidi bırakıp bekler (araya başka bir yazım girmiş olabilir,
// her alışta yeniden denetlenir). Kilit ve kapılar tamamsa sahip satırını yazar, işi koşar ve kilidi bırakır. Ajanın
// yazan systemd birimleri yalnız bu işin içinde, kilit tutulurken başlatılır. En uzun beklemede alamazsa hiçbir şey
// yazmadan ErrBosalmadi döner.
func Evre(ctx context.Context, kilitYolu, sahipYolu string, k Kapilar, b Bekleme, ad string, is func(ctx context.Context) error) error {
	bas := b.simdi()
	son := ""
	bildir := func(n string) {
		if n != son && b.Bildir != nil {
			b.Bildir(n)
		}
		son = n
	}
	for {
		kl, err := Dene(kilitYolu)
		switch {
		case errors.Is(err, ErrTutuluyor):
			bildir("ortak kilit bekleniyor")
		case err != nil:
			return err
		default:
			kr := k.Denetle(ctx)
			if !kr.Bekle {
				// Sahip satırı yalnız bilgidir (doğruluk flock'ta): yazılamazsa bildirilir, iş sürer.
				if err := SahipYaz(sahipYolu, ad, b.simdi()); err != nil && b.Bildir != nil {
					b.Bildir("sahip satırı yazılamadı")
				}
				return errors.Join(is(ctx), kl.Birak())
			}
			_ = kl.Birak()
			bildir("çakışan iş bekleniyor: " + strings.Join(kr.Nedenler, ", "))
		}
		if b.simdi().Sub(bas) >= b.EnCok {
			return ErrBosalmadi
		}
		if err := b.uyu(ctx, b.Aralik); err != nil {
			return err
		}
	}
}

// SahipYaz kilidi alanın satırını yazar: "ajan|<ad>|<pid>|<UTC>" (geçici dosya + yeniden adlandırma, 0644). Ad'da
// yalnız A-Za-z0-9._:@/+ - kalır, en çok 120 karakter (ör. "production/9001 skymail-frontend"); sır, IP, kişi yazılmaz.
func SahipYaz(yol, ad string, an time.Time) error {
	satir := fmt.Sprintf("ajan|%s|%d|%s\n", sahipAdi(ad), os.Getpid(), an.UTC().Format("2006-01-02T15:04:05Z"))
	gecici := filepath.Join(filepath.Dir(yol), "."+filepath.Base(yol)+".yeni")
	f, err := os.OpenFile(gecici, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return fmt.Errorf("sahip satırı: %w", err)
	}
	_, werr := f.WriteString(satir)
	if err := errors.Join(werr, f.Chmod(0o644), f.Close()); err != nil {
		_ = os.Remove(gecici)
		return fmt.Errorf("sahip satırı: %w", err)
	}
	return os.Rename(gecici, yol)
}

func sahipAdi(ad string) string {
	var b strings.Builder
	for _, r := range ad {
		if r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._:@/+ -", r)) {
			b.WriteRune(r)
		}
		if b.Len() >= 120 {
			break
		}
	}
	return b.String()
}

// AjanAdi ajanın sahip satırındaki adıdır (sözleşme madde 7): "<ortam>/<dağıtım kimliği> <ürün>".
func AjanAdi(ortam string, dagitim int64, urun string) string {
	return fmt.Sprintf("%s/%d %s", ortam, dagitim, urun)
}
