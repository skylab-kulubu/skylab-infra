package icerik

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

type girdi struct {
	ad    string
	tur   byte
	icerk string
	hedef string
}

func arsiv(t *testing.T, commit string, girdiler []girdi) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	if commit != "" {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header",
			PAXRecords: map[string]string{"comment": commit}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, g := range girdiler {
		h := &tar.Header{Name: g.ad, Typeflag: g.tur, Mode: 0o644, Linkname: g.hedef}
		if g.tur == tar.TypeReg {
			h.Size = int64(len(g.icerk))
		}
		if g.tur == tar.TypeDir {
			h.Mode = 0o755
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if g.tur == tar.TypeReg {
			if _, err := tw.Write([]byte(g.icerk)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func iyiGirdiler() []girdi {
	return []girdi{
		{ad: "skylab-kulubu-skylab-infra-0123456/", tur: tar.TypeDir},
		{ad: "skylab-kulubu-skylab-infra-0123456/README.md", tur: tar.TypeReg, icerk: "x"},
		{ad: "skylab-kulubu-skylab-infra-0123456/agent/", tur: tar.TypeDir},
		{ad: "skylab-kulubu-skylab-infra-0123456/agent/baglanti", tur: tar.TypeSymlink, hedef: "/etc/passwd"},
		{ad: "skylab-kulubu-skylab-infra-0123456/tofu/", tur: tar.TypeDir},
		{ad: "skylab-kulubu-skylab-infra-0123456/tofu/dokploy/", tur: tar.TypeDir},
		{ad: "skylab-kulubu-skylab-infra-0123456/tofu/dokploy/ana.tf", tur: tar.TypeReg, icerk: "terraform {}\n"},
		{ad: "skylab-kulubu-skylab-infra-0123456/tofu-baska/x.tf", tur: tar.TypeReg, icerk: "x"},
	}
}

func TestAcYalnizIzinliDizin(t *testing.T) {
	d := t.TempDir()
	if err := Ac(arsiv(t, sha, iyiGirdiler()), sha, d, []string{"tofu"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(d, "tofu", "dokploy", "ana.tf"))
	if err != nil || string(b) != "terraform {}\n" {
		t.Fatalf("ana.tf: %q %v", b, err)
	}
	for _, yok := range []string{"README.md", "agent", "tofu-baska"} {
		if _, err := os.Lstat(filepath.Join(d, yok)); err == nil {
			t.Fatalf("izinsiz dizin açıldı: %s", yok)
		}
	}
	fi, _ := os.Stat(filepath.Join(d, "tofu", "dokploy", "ana.tf"))
	if fi.Mode().Perm() != 0o644 {
		t.Fatalf("dosya kipi %v", fi.Mode().Perm())
	}
}

func TestAcReddeder(t *testing.T) {
	o := "skylab-kulubu-skylab-infra-0123456/"
	durumlar := []struct {
		ad       string
		commit   string
		girdiler []girdi
	}{
		{"başka commit", strings.Repeat("f", 40), iyiGirdiler()},
		{"commit yok", "", iyiGirdiler()},
		{"ayar dizininde sembolik bağlantı", sha, []girdi{{ad: o + "tofu/x.tf", tur: tar.TypeSymlink, hedef: "/etc/passwd"}}},
		{"ayar dizininde sabit bağlantı", sha, []girdi{{ad: o + "tofu/a.tf", tur: tar.TypeReg, icerk: "x"}, {ad: o + "tofu/b.tf", tur: tar.TypeLink, hedef: o + "tofu/a.tf"}}},
		{"üst dizin", sha, []girdi{{ad: o + "tofu/../../x", tur: tar.TypeReg, icerk: "x"}}},
		{"mutlak", sha, []girdi{{ad: "/tofu/x", tur: tar.TypeReg, icerk: "x"}}},
		{"iki kök", sha, []girdi{{ad: o + "tofu/a.tf", tur: tar.TypeReg, icerk: "x"}, {ad: "baska/tofu/b.tf", tur: tar.TypeReg, icerk: "x"}}},
		{"aynı yol", sha, []girdi{{ad: o + "tofu/a.tf", tur: tar.TypeReg, icerk: "x"}, {ad: o + "tofu/a.tf", tur: tar.TypeReg, icerk: "y"}}},
		{"büyük dosya", sha, []girdi{{ad: o + "tofu/a.tf", tur: tar.TypeReg, icerk: strings.Repeat("x", enBuyukDosya+1)}}},
		{"ters bölü", sha, []girdi{{ad: o + "tofu\\x.tf", tur: tar.TypeReg, icerk: "x"}}},
	}
	for _, d := range durumlar {
		t.Run(d.ad, func(t *testing.T) {
			err := Ac(arsiv(t, d.commit, d.girdiler), sha, t.TempDir(), []string{"tofu"})
			if !errors.Is(err, ErrArsiv) {
				t.Fatalf("ret bekleniyordu: %v", err)
			}
		})
	}
	if err := Ac([]byte("gzip degil"), sha, t.TempDir(), []string{"tofu"}); !errors.Is(err, ErrArsiv) {
		t.Fatalf("gzip olmayan: %v", err)
	}
}

type sahteArsiv struct {
	n     int
	arsiv []byte
	hata  error
}

func (s *sahteArsiv) Arsiv(context.Context, string, int64) ([]byte, error) {
	s.n++
	return s.arsiv, s.hata
}

func TestHazirlaYenidenIndirmez(t *testing.T) {
	a := &sahteArsiv{arsiv: arsiv(t, sha, iyiGirdiler())}
	k := &Kaynak{GitHub: a, Kok: t.TempDir(), Dizinler: []string{"tofu"}}
	d1, err := k.Hazirla(context.Background(), sha)
	if err != nil {
		t.Fatal(err)
	}
	d2, err := k.Hazirla(context.Background(), sha)
	if err != nil || d1 != d2 || a.n != 1 {
		t.Fatalf("ikinci hazırlık indirdi: %d %v", a.n, err)
	}
	// Yeni sürüm bir dizin daha açıyorsa eski içerik yeterli sayılmaz.
	k.Dizinler = []string{"tofu", "github"}
	if _, err := k.Hazirla(context.Background(), sha); err != nil || a.n != 2 {
		t.Fatalf("yeni dizin için yeniden indirilmedi: %d %v", a.n, err)
	}
	if _, err := k.Hazirla(context.Background(), "kisa"); err == nil {
		t.Fatal("geçersiz SHA kabul edildi")
	}
}

func TestHazirlaYarimIcerikBirakmaz(t *testing.T) {
	a := &sahteArsiv{arsiv: arsiv(t, strings.Repeat("e", 40), iyiGirdiler())}
	k := &Kaynak{GitHub: a, Kok: t.TempDir(), Dizinler: []string{"tofu"}}
	if _, err := k.Hazirla(context.Background(), sha); err == nil {
		t.Fatal("yanlış commit'in arşivi kabul edildi")
	}
	es, _ := os.ReadDir(k.Kok)
	if len(es) != 0 {
		t.Fatalf("yarım içerik kaldı: %d", len(es))
	}
	a.hata = errors.New("ağ")
	if _, err := k.Hazirla(context.Background(), sha); err == nil {
		t.Fatal("indirme hatası yutuldu")
	}
}

func TestEskiIcerikTemizlenir(t *testing.T) {
	k := &Kaynak{Kok: t.TempDir(), Dizinler: []string{"tofu"}}
	for i := range saklanan + 3 {
		s := fmt.Sprintf("%040x", i+1)
		k.GitHub = &sahteArsiv{arsiv: arsiv(t, s, iyiGirdiler())}
		if _, err := k.Hazirla(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
	es, _ := os.ReadDir(k.Kok)
	if len(es) > saklanan {
		t.Fatalf("%d içerik kaldı, en çok %d", len(es), saklanan)
	}
}

// Ajanın birimi UMask=0077 ile koşar; açılan içerik yine de yalıtımlı kullanıcının okuyabileceği kipte olmalı.
func TestAcKipleriUmasktanBagimsiz(t *testing.T) {
	eski := syscall.Umask(0o077)
	defer syscall.Umask(eski)
	d := t.TempDir()
	if err := Ac(arsiv(t, sha, iyiGirdiler()), sha, d, []string{"tofu"}); err != nil {
		t.Fatal(err)
	}
	for _, y := range []struct {
		yol string
		kip os.FileMode
	}{{"tofu", 0o755}, {"tofu/dokploy", 0o755}, {"tofu/dokploy/ana.tf", 0o644}} {
		fi, err := os.Stat(filepath.Join(d, y.yol))
		if err != nil || fi.Mode().Perm() != y.kip {
			t.Fatalf("%s kipi %v, beklenen %v (%v)", y.yol, fi.Mode().Perm(), y.kip, err)
		}
	}
}
