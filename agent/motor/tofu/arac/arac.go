// Package arac, OpenTofu'yu ve sağlayıcıları ajanın sunucusunda (ve CI'da) kurar. Her dosya resmî sürüm adresinden
// indirilir ve ajan sürümüne gömülü sha256 özetiyle (sabitler) karşılaştırılır; tutmayan dosya diske yazılmaz.
// Sağlayıcılar OpenTofu'nun yerel aynasına (filesystem mirror) konur ve OpenTofu yalnız oradan kurar: kurulum
// sırasında ağa çıkmaz, kayıt defterine sormaz. Böylece sunucudaki OpenTofu ve sağlayıcı, incelenmiş ajan sürümünün
// sabitlediği baytlardır.
package arac

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/sabitler"
	"golang.org/x/mod/sumdb/dirhash"
)

// enBuyukDosya: indirilen bir sürüm dosyasının üst sınırı.
const enBuyukDosya = 256 << 20

// Araclar kurulmuş araçların yollarıdır.
type Araclar struct {
	// Tofu OpenTofu ikilisinin yolu.
	Tofu string
	// CLIAyari OpenTofu'nun CLI ayar dosyası (TF_CLI_CONFIG_FILE): yalnız yerel ayna, ağdan kurulum yok.
	CLIAyari string
	// Ayna yerel sağlayıcı aynasının dizini.
	Ayna string
}

// Platform bu derlemenin platformudur.
func Platform() sabitler.Platform {
	return sabitler.Platform(runtime.GOOS + "_" + runtime.GOARCH)
}

// Kurucu araçları indirir ve doğrular.
type Kurucu struct {
	// Dizin araçların kurulduğu dizin (sunucuda root'a ait, 0700).
	Dizin    string
	Platform sabitler.Platform
	HTTP     *http.Client
	// Adres testte indirme adresini değiştirmek içindir (nil: sabitlerdeki adres).
	Adres func(asil string) string
}

func (k *Kurucu) http() *http.Client {
	if k.HTTP != nil {
		return k.HTTP
	}
	return &http.Client{
		Timeout: 5 * time.Minute,
		// Yönlendirme yalnız https'e (GitHub sürüm dosyaları imzalı bir depolama adresine yönlendirir).
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if r.URL.Scheme != "https" || len(via) > 5 {
				return errors.New("yönlendirme https değil ya da çok uzun")
			}
			return nil
		},
	}
}

// Kur OpenTofu'yu ve bütün izinli sağlayıcıları kurar (zaten kurulu ve doğruysa yeniden indirmez) ve CLI ayarını
// yazar.
func (k *Kurucu) Kur(ctx context.Context) (Araclar, error) {
	p := k.Platform
	if p == "" {
		p = Platform()
	}
	// Araç dizini herkesin okuyabileceği kiplerle kurulur (içindekiler public sürüm dosyaları): OpenTofu yalıtımlı
	// birimde root olmayan bir kullanıcıyla koşar ve bu dizini yalnız okur. Sunucuda üst dizin yalnız root'a açıktır.
	if err := dizinAc(k.Dizin); err != nil {
		return Araclar{}, err
	}
	a := Araclar{Ayna: filepath.Join(k.Dizin, "ayna"), CLIAyari: filepath.Join(k.Dizin, "tofu.tfrc")}
	ozet, ok := sabitler.TofuOzetleri[p]
	if !ok {
		return Araclar{}, fmt.Errorf("OpenTofu için %s platformunun özeti yok", p)
	}
	tofu, err := k.tofuKur(ctx, p, ozet)
	if err != nil {
		return Araclar{}, err
	}
	a.Tofu = tofu
	var adresler []string
	for _, s := range sabitler.Saglayicilar {
		oz, ok := s.Ozetler[p]
		if !ok {
			return Araclar{}, fmt.Errorf("%s için %s platformunun özeti yok", s.Kaynak, p)
		}
		hedef := filepath.Join(a.Ayna, filepath.FromSlash(s.TamAdres), s.ZipAdi(p))
		if err := k.dosyaKur(ctx, s.Adres(p), oz, hedef); err != nil {
			return Araclar{}, fmt.Errorf("sağlayıcı %s: %w", s.Kaynak, err)
		}
		adresler = append(adresler, s.TamAdres)
	}
	if err := yazAtomik(a.CLIAyari, []byte(CLIAyari(a.Ayna, adresler)), 0o644); err != nil {
		return Araclar{}, err
	}
	return a, nil
}

// CLIAyari OpenTofu CLI ayar metnidir: sağlayıcılar yalnız yerel aynadan kurulur (direct yöntemi yok, yani ağdan
// hiçbir sağlayıcı kurulmaz), sürüm denetimi (checkpoint) kapalı.
func CLIAyari(ayna string, adresler []string) string {
	var b strings.Builder
	b.WriteString("disable_checkpoint = true\n\nprovider_installation {\n  filesystem_mirror {\n")
	fmt.Fprintf(&b, "    path    = %q\n    include = [", ayna)
	for i, a := range adresler {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%q", a)
	}
	b.WriteString("]\n  }\n}\n")
	return b.String()
}

// tofuKur OpenTofu zip dosyasını indirir, özetini doğrular ve ikiliyi çıkarır. İkilinin kendi özeti yanına yazılır ve
// her kullanımda karşılaştırılır (diskte bozulma ya da değişiklik).
func (k *Kurucu) tofuKur(ctx context.Context, p sabitler.Platform, ozet string) (string, error) {
	// Dizin adı sabit zip özetini taşır: aynı sürüm için özet değişirse eski ikili kullanılmaz.
	dz := filepath.Join(k.Dizin, "tofu-"+sabitler.TofuSurumu+"-"+string(p)+"-"+ozet[:12])
	ikili := filepath.Join(dz, "tofu")
	isaret := filepath.Join(dz, "tofu.sha256")
	if b, err := os.ReadFile(isaret); err == nil {
		if oz, err := dosyaOzeti(ikili); err == nil && oz == strings.TrimSpace(string(b)) {
			return ikili, nil
		}
	}
	arsiv, err := k.indir(ctx, sabitler.TofuAdresi(p), ozet)
	if err != nil {
		return "", fmt.Errorf("OpenTofu: %w", err)
	}
	icerik, err := zipDosyasi(arsiv, "tofu")
	if err != nil {
		return "", fmt.Errorf("OpenTofu: %w", err)
	}
	if err := dizinAc(dz); err != nil {
		return "", err
	}
	if err := yazAtomik(ikili, icerik, 0o755); err != nil {
		return "", err
	}
	s := sha256.Sum256(icerik)
	if err := yazAtomik(isaret, []byte(hex.EncodeToString(s[:])+"\n"), 0o644); err != nil {
		return "", err
	}
	return ikili, nil
}

// dosyaKur bir dosyayı indirir, özetini doğrular ve hedefe yazar; hedef zaten aynı özetteyse indirmez.
func (k *Kurucu) dosyaKur(ctx context.Context, adres, ozet, hedef string) error {
	if oz, err := dosyaOzeti(hedef); err == nil && oz == ozet {
		return nil
	}
	b, err := k.indir(ctx, adres, ozet)
	if err != nil {
		return err
	}
	for d := filepath.Dir(hedef); d != k.Dizin && strings.HasPrefix(d, k.Dizin); d = filepath.Dir(d) {
		if err := dizinAc(d); err != nil {
			return err
		}
	}
	return yazAtomik(hedef, b, 0o644)
}

// dizinAc dizini açar ve kipini açıkça 0755 yapar (ajanın birimi UMask=0077 ile koşar; OpenTofu'nun yalıtımlı
// kullanıcısı araçları okur).
func dizinAc(d string) error {
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	return os.Chmod(d, 0o755)
}

// ErrOzet indirilen dosyanın özeti sabit özetle tutmadığında döner.
var ErrOzet = errors.New("indirilen dosyanın sha256 özeti sabit özetle tutmuyor")

func (k *Kurucu) indir(ctx context.Context, adres, ozet string) ([]byte, error) {
	if k.Adres != nil {
		adres = k.Adres(adres)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, adres, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "skylab-deployer")
	res, err := k.http().Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("indirilemedi: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("indirilemedi: HTTP %d", res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, enBuyukDosya+1))
	if err != nil {
		return nil, fmt.Errorf("indirilemedi: %v", err)
	}
	if len(b) > enBuyukDosya {
		return nil, errors.New("dosya sınırı aşıyor")
	}
	s := sha256.Sum256(b)
	if hex.EncodeToString(s[:]) != ozet {
		return nil, ErrOzet
	}
	return b, nil
}

func zipDosyasi(arsiv []byte, ad string) ([]byte, error) {
	z, err := zip.NewReader(bytes.NewReader(arsiv), int64(len(arsiv)))
	if err != nil {
		return nil, errors.New("zip değil")
	}
	for _, f := range z.File {
		if f.Name != ad {
			continue
		}
		if !f.Mode().IsRegular() || f.UncompressedSize64 > enBuyukDosya {
			return nil, errors.New(ad + " düz dosya değil ya da sınırı aşıyor")
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer r.Close()
		b, err := io.ReadAll(io.LimitReader(r, enBuyukDosya+1))
		if err != nil || len(b) > enBuyukDosya {
			return nil, errors.New(ad + " okunamadı")
		}
		return b, nil
	}
	return nil, errors.New("zip içinde " + ad + " yok")
}

func dosyaOzeti(yol string) (string, error) {
	f, err := os.Open(yol)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// yazAtomik dosyayı aynı dizinde geçici bir dosyaya yazar, diske işler ve yerine taşır.
func yazAtomik(yol string, b []byte, kip os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(yol), ".gecici-*")
	if err != nil {
		return err
	}
	gecici := f.Name()
	defer os.Remove(gecici)
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(kip); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(gecici, yol)
}

// KilitSatirlari bir sağlayıcının kilit dosyası bloğudur: her sabit platform için zip özeti (zh:) ve içerik özeti
// (h1:). Özetler sabit özetlerle doğrulanmış dosyalardan hesaplanır; CI depodaki kilit dosyasını bununla karşılaştırır.
func (k *Kurucu) KilitSatirlari(ctx context.Context, s sabitler.Saglayici) (string, error) {
	var ozetler []string
	for _, p := range []sabitler.Platform{sabitler.DarwinARM64, sabitler.LinuxAMD64, sabitler.LinuxARM64} {
		oz, ok := s.Ozetler[p]
		if !ok {
			continue
		}
		b, err := k.indir(ctx, s.Adres(p), oz)
		if err != nil {
			return "", fmt.Errorf("%s %s: %w", s.Kaynak, p, err)
		}
		h1, err := H1(b)
		if err != nil {
			return "", err
		}
		ozetler = append(ozetler, h1, "zh:"+oz)
	}
	slices.Sort(ozetler)
	var b strings.Builder
	fmt.Fprintf(&b, "provider %q {\n  version     = %q\n  constraints = %q\n  hashes = [\n", s.TamAdres, s.Surum, s.Surum)
	for _, o := range ozetler {
		fmt.Fprintf(&b, "    %q,\n", o)
	}
	b.WriteString("  ]\n}\n")
	return b.String(), nil
}

// H1 bir sağlayıcı zip dosyasının OpenTofu "h1:" içerik özetidir (Go modüllerinin dizin özetiyle aynı yöntem).
func H1(arsiv []byte) (string, error) {
	f, err := os.CreateTemp("", "saglayici-*.zip")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(arsiv); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return dirhash.HashZip(f.Name(), dirhash.Hash1)
}

// KilitDosyasi bütün izinli sağlayıcıların kilit dosyasıdır (yalnız verilen kaynaklar, sıralı).
func (k *Kurucu) KilitDosyasi(ctx context.Context, kaynaklar []string) (string, error) {
	var b strings.Builder
	b.WriteString("# This file is maintained automatically by \"tofu init\".\n# Manual edits may be lost in future updates.\n")
	for _, s := range sabitler.Saglayicilar {
		var var_ bool
		for _, k := range kaynaklar {
			if k == s.Kaynak || k == s.TamAdres {
				var_ = true
			}
		}
		if !var_ {
			continue
		}
		blok, err := k.KilitSatirlari(ctx, s)
		if err != nil {
			return "", err
		}
		b.WriteString("\n" + blok)
	}
	return b.String(), nil
}
