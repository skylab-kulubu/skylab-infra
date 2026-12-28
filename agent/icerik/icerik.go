// Package icerik, onaylı bir platform deposu commit'inin içeriğini sunucuya alır ve ayar motorlarına salt okur bir
// dizin olarak verir. Ajan depodan hiçbir şey koşmaz; motorlar (ör. OpenTofu) yalnız bu dizindeki ayar dosyalarını
// yorumlar.
//
// İçerik GitHub'ın commit arşivinden (tar.gz) gelir ve şu kurallarla açılır: arşivin GitHub'ın koyduğu commit
// kimliği istenen commit olmalı; yalnız izinli ayar dizinleri (ör. tofu/) açılır; yalnız düz dosya ve dizin (sembolik
// bağlantı, sabit bağlantı, aygıt yok); yol mutlak olamaz, ".." taşıyamaz; dosya sayısı ve boyutu sınırlı. Dizin
// önce geçici bir yere kurulur, bitince adına taşınır: yarım açılmış bir içerik hiçbir zaman motora verilmez.
package icerik

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Sınırlar.
const (
	EnBuyukArsiv  = 64 << 20
	enBuyukToplam = 32 << 20
	enBuyukDosya  = 4 << 20
	enCokDosya    = 2000
	// saklanan: en çok bu kadar commit'in içeriği diskte tutulur (en eskiler silinir).
	saklanan = 10
)

// Arsivci bir commit'in arşivini indirir (github.Istemci.Arsiv).
type Arsivci interface {
	Arsiv(ctx context.Context, sha string, sinir int64) ([]byte, error)
}

// Kaynak commit içeriklerini hazırlar.
type Kaynak struct {
	GitHub Arsivci
	// Kok içeriklerin dizini (sunucuda ajanın durum dizini altında, 0700).
	Kok string
	// Dizinler açılacak ayar dizinleri (deponun köküne göre, ör. "tofu").
	Dizinler []string

	mu sync.Mutex
}

var reSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// tamamIsareti içeriğin tam açıldığını gösteren dosyadır (içinde commit).
const tamamIsareti = ".skylab-icerik"

// Hazirla commit'in içeriğini hazırlar ve dizinini döner. Daha önce hazırlanmışsa yeniden indirmez.
func (k *Kaynak) Hazirla(ctx context.Context, sha string) (string, error) {
	if !reSHA.MatchString(sha) {
		return "", errors.New("commit tam SHA olmalı")
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := os.MkdirAll(k.Kok, 0o700); err != nil {
		return "", err
	}
	hedef := filepath.Join(k.Kok, sha)
	// İşaret açılan dizinleri de yazar: yeni sürümde eklenen dizin, eskiden açılmış içerikte eksik kalmasın.
	isaret := sha + " " + strings.Join(k.Dizinler, " ")
	if b, err := os.ReadFile(filepath.Join(hedef, tamamIsareti)); err == nil && strings.TrimSpace(string(b)) == isaret {
		return hedef, nil
	}
	_ = os.RemoveAll(hedef)
	arsiv, err := k.GitHub.Arsiv(ctx, sha, EnBuyukArsiv)
	if err != nil {
		return "", err
	}
	gecici, err := os.MkdirTemp(k.Kok, ".acilan-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(gecici)
	if err := Ac(arsiv, sha, gecici, k.Dizinler); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(gecici, tamamIsareti), []byte(isaret+"\n"), 0o644); err != nil {
		return "", err
	}
	if err := os.Chmod(gecici, 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(gecici, hedef); err != nil {
		return "", err
	}
	k.temizle(sha)
	return hedef, nil
}

// temizle en eski içerikleri siler (tutulan dışında).
func (k *Kaynak) temizle(tut string) {
	es, err := os.ReadDir(k.Kok)
	if err != nil {
		return
	}
	type d struct {
		ad string
		t  time.Time
	}
	var l []d
	for _, e := range es {
		if !e.IsDir() || !reSHA.MatchString(e.Name()) || e.Name() == tut {
			continue
		}
		if fi, err := e.Info(); err == nil {
			l = append(l, d{e.Name(), fi.ModTime()})
		}
	}
	if len(l) < saklanan {
		return
	}
	slices.SortFunc(l, func(a, b d) int { return a.t.Compare(b.t) })
	for _, x := range l[:len(l)-saklanan+1] {
		_ = os.RemoveAll(filepath.Join(k.Kok, x.ad))
	}
}

// dizinAc hedefin altındaki dizini (ve eksik ara dizinleri) 0755 açar; kip umask'tan bağımsız açıkça verilir.
func dizinAc(hedef, yol string) error {
	if err := os.MkdirAll(yol, 0o755); err != nil {
		return err
	}
	for d := yol; d != hedef && strings.HasPrefix(d, hedef+string(filepath.Separator)); d = filepath.Dir(d) {
		if err := os.Chmod(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}

// ErrArsiv arşiv kurallara uymadığında döner.
var ErrArsiv = errors.New("depo arşivi kurallara uymuyor")

func arsivHatasi(neden string) error { return fmt.Errorf("%w: %s", ErrArsiv, neden) }

// Ac GitHub commit arşivini (tar.gz) hedef dizine açar: yalnız izinli dizinler, yalnız düz dosya ve dizin.
func Ac(arsiv []byte, sha, hedef string, dizinler []string) error {
	gz, err := gzip.NewReader(bytes.NewReader(arsiv))
	if err != nil {
		return arsivHatasi("gzip değil")
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, enBuyukToplam*2))
	onek := ""
	commitGoruldu := false
	var toplam int64
	dosya := 0
	gorulen := map[string]bool{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return arsivHatasi("tar okunamadı")
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			// git archive commit kimliğini genel başlığa yazar.
			if c, ok := h.PAXRecords["comment"]; ok {
				if c != sha {
					return arsivHatasi("arşivin commit'i istenen commit değil")
				}
				commitGoruldu = true
			}
			continue
		}
		ad := h.Name
		if ad == "" || strings.ContainsAny(ad, "\\\x00") || strings.HasPrefix(ad, "/") {
			return arsivHatasi("geçersiz yol")
		}
		ilk, kalan, _ := strings.Cut(ad, "/")
		if onek == "" {
			onek = ilk
		}
		if ilk != onek {
			return arsivHatasi("arşivde birden çok kök dizin")
		}
		kalan = strings.TrimSuffix(kalan, "/")
		if kalan == "" {
			continue
		}
		if slices.Contains(strings.Split(kalan, "/"), "..") || path.Clean(kalan) != kalan {
			return arsivHatasi("yol .. ya da düzensiz")
		}
		izinli := false
		for _, d := range dizinler {
			if kalan == d || strings.HasPrefix(kalan, d+"/") {
				izinli = true
			}
		}
		if !izinli {
			continue
		}
		if gorulen[kalan] {
			return arsivHatasi("aynı yol iki kez")
		}
		gorulen[kalan] = true
		yol := filepath.Join(hedef, filepath.FromSlash(kalan))
		switch h.Typeflag {
		case tar.TypeDir:
			if err := dizinAc(hedef, yol); err != nil {
				return err
			}
		case tar.TypeReg:
			dosya++
			if dosya > enCokDosya || h.Size > enBuyukDosya {
				return arsivHatasi("dosya sayısı ya da boyutu sınırı aşıyor")
			}
			toplam += h.Size
			if toplam > enBuyukToplam {
				return arsivHatasi("toplam boyut sınırı aşıyor")
			}
			if err := dizinAc(hedef, filepath.Dir(yol)); err != nil {
				return err
			}
			f, err := os.OpenFile(yol, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
			if err != nil {
				return err
			}
			// Kip açıkça verilir: ajanın birimi UMask=0077 ile koşar, OpenTofu'nun yalıtımlı kullanıcısı içeriği okur.
			if err := f.Chmod(0o644); err != nil {
				f.Close()
				return err
			}
			n, err := io.Copy(f, io.LimitReader(tr, enBuyukDosya+1))
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
			if n != h.Size {
				return arsivHatasi("dosya boyutu başlıkla tutmuyor")
			}
		default:
			// Sembolik ve sabit bağlantı, aygıt, FIFO: ayar dizinlerinde hiçbiri olamaz.
			return arsivHatasi("ayar dizininde düz dosya ya da dizin olmayan girdi")
		}
	}
	if !commitGoruldu {
		return arsivHatasi("arşivde commit kimliği yok")
	}
	return nil
}
