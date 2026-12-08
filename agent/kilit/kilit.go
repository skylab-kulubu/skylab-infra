// Package kilit, yayın ajanının sunucuda yazmaya başlamadan önceki kapılarıdır: sihirbazlarla ortak tek yayın kilidi
// ve "şu an başka bir iş koşuyor, bekle" denetimleri (gece rotasyonu, gece yedeği, yazan bir sihirbaz birimi, aylık
// bakım). Aynı anda sunucuya tek bir yazıcı dokunur. Saat penceresi yoktur: ajan yalnız o iş gerçekten koşarken bekler
// ([ADR 0105](https://github.com/skylab-kulubu/e-skylab/blob/main/docs/adr/0105-production-changes-go-through-an-approved-github-pipeline-and-a-pull-agent-applies-them-on-the-server.md)).
package kilit

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// OrtakKilit, ajanın ve sihirbazların (tek-komut.sh ve kanonik sihirbaz kütüphanesi, bilet 27) aynı anda sunucuya
// yazmasın diye aldığı tek kilit dosyasıdır. Adı burada sabitlenir; değiştirilmez. Sözleşme (bilet 27, "Ortak kilit
// sözleşmesi v1"): flock(2) LOCK_EX; dosya yoksa ilk alan oluşturur, sahibi root, kip 0644 (root olmayan sihirbaz da
// salt okur açıp kilitleyebilsin); içine yazılmaz, kesilmez. Kilidi dosya değil, açık tutulan tanıtıcı taşır.
const OrtakKilit = "/run/skylab-yayin.lock"

// SahipDosyasi, kilidi alanın kendini yazdığı bilgi satırıdır (doğruluk flock'tadır; satır eski kalabilir).
const SahipDosyasi = "/run/skylab-yayin.sahip"

// RotatorKilidi, OpenBao rotasyonunun (openbao-rotate) koşarken tuttuğu kilittir.
const RotatorKilidi = "/run/lock/openbao-rotate.lock"

// ErrTutuluyor: kilidi şu an başka bir süreç tutuyor.
var ErrTutuluyor = errors.New("kilit başka bir süreçte")

// Kilit tutulan bir flock'tur. Birak'a dek açık kalır; süreç ölürse çekirdek bırakır.
type Kilit struct {
	f *os.File
}

// Dene kilidi beklemeden almaya çalışır. Tutuluyorsa ErrTutuluyor döner. Dosya yoksa 0644 oluşturulur (umask'tan
// bağımsız); var olan dosyanın kipine ve içeriğine dokunulmaz.
func Dene(yol string) (*Kilit, error) {
	f, err := os.OpenFile(yol, os.O_RDWR|os.O_CREATE|os.O_EXCL|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0o644)
	switch {
	case err == nil:
		if err := f.Chmod(0o644); err != nil {
			f.Close()
			return nil, fmt.Errorf("kilit dosyasının kipi: %w", err)
		}
	case errors.Is(err, os.ErrExist):
		f, err = os.OpenFile(yol, os.O_RDWR|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return nil, fmt.Errorf("kilit dosyası açılamadı: %w", err)
		}
	default:
		return nil, fmt.Errorf("kilit dosyası açılamadı: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrTutuluyor
		}
		return nil, fmt.Errorf("flock: %w", err)
	}
	return &Kilit{f: f}, nil
}

// Birak kilidi bırakır.
func (k *Kilit) Birak() error {
	if k == nil || k.f == nil {
		return nil
	}
	err := k.f.Close()
	k.f = nil
	return err
}

// Durum bir kilidin, kilidi almadan okunan durumudur.
type Durum int

const (
	// Bilinmiyor: /proc/locks okunamadı (Linux değil) ya da dosya yok.
	Bilinmiyor Durum = iota
	// Bos: kimse tutmuyor.
	Bos
	// Tutuluyor: bir süreç tutuyor.
	Tutuluyor
)

func (d Durum) String() string {
	switch d {
	case Bos:
		return "boş"
	case Tutuluyor:
		return "tutuluyor"
	}
	return "bilinmiyor"
}

// ProcLocks çekirdeğin kilit tablosudur.
const ProcLocks = "/proc/locks"

// TutuluMu kilidin tutulup tutulmadığını kilidi ALMADAN okur (/proc/locks). Gölge kip ve rotator kilidi için:
// kilidi bir anlığına almak bile o anda başlayan bir sihirbazı ya da rotasyonu "başka bir koşu var" diye
// durdurabilirdi.
func TutuluMu(yol, procLocks string) Durum {
	fi, err := os.Stat(yol)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Bos
		}
		return Bilinmiyor
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return Bilinmiyor
	}
	f, err := os.Open(procLocks)
	if err != nil {
		return Bilinmiyor
	}
	defer f.Close()
	dev := uint64(st.Dev) // Linux'ta uint64, macOS'ta int32
	maj := ((dev >> 8) & 0xfff) | ((dev >> 32) &^ 0xfff)
	min := (dev & 0xff) | ((dev >> 12) & 0xffffff00)
	return kilitTablosunda(f, maj, min, uint64(st.Ino))
}

// kilitTablosunda /proc/locks metninde bu aygıt ve düğümde tutulan (bekleyen "->" satırı değil) bir FLOCK olup
// olmadığına bakar. Satır biçimi: "1: FLOCK  ADVISORY  WRITE 1234 00:19:567 0 EOF" (aygıt onaltılık, düğüm onlu).
func kilitTablosunda(r io.Reader, maj, min, ino uint64) Durum {
	s := bufio.NewScanner(r)
	for s.Scan() {
		alan := strings.Fields(s.Text())
		if len(alan) < 6 || alan[1] == "->" || alan[1] != "FLOCK" {
			continue
		}
		p := strings.Split(alan[5], ":")
		if len(p) != 3 {
			continue
		}
		a, err1 := strconv.ParseUint(p[0], 16, 64)
		b, err2 := strconv.ParseUint(p[1], 16, 64)
		c, err3 := strconv.ParseUint(p[2], 10, 64)
		if err1 == nil && err2 == nil && err3 == nil && a == maj && b == min && c == ino {
			return Tutuluyor
		}
	}
	if s.Err() != nil {
		return Bilinmiyor
	}
	return Bos
}
