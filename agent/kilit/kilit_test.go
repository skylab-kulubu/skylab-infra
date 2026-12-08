package kilit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func TestOrtakKilitAdi(t *testing.T) {
	// Sihirbaz tarafı (bilet 27) aynı adı kullanır; değişirse iki taraf aynı anda yazabilir.
	if OrtakKilit != "/run/skylab-yayin.lock" {
		t.Fatal(OrtakKilit)
	}
}

// Kabul: kilit tutuluyken ikinci iş bekler.
func TestKilitTutuluykenIkinciIsBekler(t *testing.T) {
	yol := filepath.Join(t.TempDir(), "skylab-yayin.lock")
	k1, err := Dene(yol)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Dene(yol); !errors.Is(err, ErrTutuluyor) {
		t.Fatalf("ikinci iş kilidi aldı ya da başka hata: %v", err)
	}
	// Sözleşme: 0644 (root olmayan sihirbaz salt okur açıp kilitleyebilsin), umask ne olursa olsun.
	fi, _ := os.Stat(yol)
	if fi.Mode().Perm() != 0o644 {
		t.Fatalf("kilit dosyası %v", fi.Mode().Perm())
	}
	if err := k1.Birak(); err != nil {
		t.Fatal(err)
	}
	k2, err := Dene(yol)
	if err != nil {
		t.Fatalf("bırakılan kilit alınamadı: %v", err)
	}
	_ = k2.Birak()
	_ = k2.Birak()
}

// procSatiri, yol için /proc/locks satırı üretir (TutuluMu ile aynı aygıt çözümü).
func procSatiri(t *testing.T, yol string, bekleyen bool) string {
	t.Helper()
	fi, err := os.Stat(yol)
	if err != nil {
		t.Fatal(err)
	}
	st := fi.Sys().(*syscall.Stat_t)
	dev := uint64(st.Dev)
	maj := ((dev >> 8) & 0xfff) | ((dev >> 32) &^ 0xfff)
	min := (dev & 0xff) | ((dev >> 12) &^ 0xff)
	ok := ""
	if bekleyen {
		ok = "-> "
	}
	return fmt.Sprintf("2: %sFLOCK  ADVISORY  WRITE 4321 %02x:%02x:%d 0 EOF\n", ok, maj, min, st.Ino)
}

func TestTutuluMuKilidiAlmaz(t *testing.T) {
	d := t.TempDir()
	yol := filepath.Join(d, "k.lock")
	if err := os.WriteFile(yol, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	pl := filepath.Join(d, "locks")
	yaz := func(s string) {
		if err := os.WriteFile(pl, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	yaz("1: POSIX  ADVISORY  WRITE 99 08:01:1 0 EOF\n")
	if TutuluMu(yol, pl) != Bos {
		t.Fatal("boş kilit tutuluyor sayıldı")
	}
	yaz("1: POSIX  ADVISORY  WRITE 99 08:01:1 0 EOF\n" + procSatiri(t, yol, true))
	if TutuluMu(yol, pl) != Bos {
		t.Fatal("yalnız bekleyen varken tutuluyor sayıldı")
	}
	yaz(procSatiri(t, yol, false))
	if TutuluMu(yol, pl) != Tutuluyor {
		t.Fatal("tutulan kilit görülmedi")
	}
	if TutuluMu(filepath.Join(d, "yok.lock"), pl) != Bos {
		t.Fatal("olmayan kilit dosyası")
	}
	if TutuluMu(yol, filepath.Join(d, "yok")) != Bilinmiyor {
		t.Fatal("okunamayan tablo")
	}
	// Okuma kilidi almadı: hemen alınabiliyor.
	k, err := Dene(yol)
	if err != nil {
		t.Fatal(err)
	}
	_ = k.Birak()
}

// Linux'ta gerçek çekirdek tablosuyla (CI).
func TestTutuluMuGercekTablo(t *testing.T) {
	if _, err := os.Stat(ProcLocks); err != nil {
		t.Skip("/proc/locks yok (Linux değil)")
	}
	yol := filepath.Join(t.TempDir(), "k.lock")
	k, err := Dene(yol)
	if err != nil {
		t.Fatal(err)
	}
	if d := TutuluMu(yol, ProcLocks); d != Tutuluyor {
		t.Fatalf("gerçek tablo: %v", d)
	}
	_ = k.Birak()
	if d := TutuluMu(yol, ProcLocks); d != Bos {
		t.Fatalf("bırakılınca: %v", d)
	}
}

type sahteBirimler struct {
	b   []Birim
	err error
}

func (s sahteBirimler) Etkin(context.Context) ([]Birim, error) { return s.b, s.err }

// Kabul: çakışma kapısı bekletir.
func TestCakismaKapisiBekletir(t *testing.T) {
	d := t.TempDir()
	pl := filepath.Join(d, "locks")
	_ = os.WriteFile(pl, nil, 0o600)
	rk := filepath.Join(d, "openbao-rotate.lock")
	durumlar := []struct {
		ad       string
		birimler []Birim
		err      error
		rotator  bool
		neden    []string
	}{
		{"boş sunucu", []Birim{{Ad: "dokploy.service", Aciklama: "Dokploy"}, {Ad: "skylab-deployer.service", Aciklama: "SKY LAB yayın ajanı"}}, nil, false, nil},
		{"gece rotasyonu", []Birim{{Ad: BirimRotasyon}}, nil, false, []string{NedenRotasyon}},
		{"gece yedeği", []Birim{{Ad: BirimYedek}}, nil, false, []string{NedenYedek}},
		{"aylık bakım", []Birim{{Ad: "skylab-aylik-bakim.service"}}, nil, false, []string{NedenBakim}},
		{"aylık bakımın zamanlayıcısı bekletmez", []Birim{{Ad: "skylab-aylik-bakim.timer", Aciklama: "SKY LAB: aylık bakım"}}, nil, false, nil},
		{"sihirbazın geri alma zamanlayıcısı", []Birim{{Ad: "run-u42.timer", Aciklama: "SKY LAB cf-kenar: geri alma", Gecici: true}}, nil, false, []string{NedenSihirbaz}},
		{"yazan sihirbaz birimi", []Birim{{Ad: "skylab-toplu-20261208-ozet-sf.service", Aciklama: "SKY LAB skylab-toplu-20261208: ozet-sf", Gecici: true}}, nil, false, []string{NedenSihirbaz}},
		{"kalıcı SKY LAB servisi bekletmez", []Birim{{Ad: "skylab-rabbitmq-bekci.service", Aciklama: "SKY LAB RabbitMQ bekçisi"}}, nil, false, nil},
		{"ajanın kendi birimi bekletmez", []Birim{{Ad: "skylab-deployer-adim.service", Aciklama: "SKY LAB deployer adım", Gecici: true}}, nil, false, nil},
		{"rotator kilidi tutuluyor", nil, nil, true, []string{NedenRotatorKilit}},
		{"birimler okunamadı", nil, errors.New("dbus"), false, []string{NedenOkunamadi}},
		{"iki neden", []Birim{{Ad: BirimRotasyon}, {Ad: BirimYedek}}, nil, false, []string{NedenRotasyon, NedenYedek}},
	}
	for _, c := range durumlar {
		_ = os.Remove(rk)
		_ = os.WriteFile(pl, nil, 0o600)
		if c.rotator {
			_ = os.WriteFile(rk, nil, 0o600)
			_ = os.WriteFile(pl, []byte(procSatiri(t, rk, false)), 0o600)
		}
		kr := Kapilar{Birimler: sahteBirimler{c.birimler, c.err}, ProcLocks: pl, RotatorKilidi: rk}.Denetle(context.Background())
		if kr.Bekle != (len(c.neden) > 0) || !slices.Equal(kr.Nedenler, c.neden) {
			t.Errorf("%s: %+v", c.ad, kr)
		}
	}
}

func TestSystemdCiktisi(t *testing.T) {
	var cagrilar []string
	s := Systemd{Komut: func(_ context.Context, ad string, arg ...string) ([]byte, error) {
		cagrilar = append(cagrilar, ad+" "+strings.Join(arg, " "))
		if arg[0] == "show" {
			if arg[len(arg)-1] == "skylab-toplu-x-ozet.service" {
				return []byte("yes\n"), nil
			}
			return []byte("no\n"), nil
		}
		return []byte("openbao-rotate.service loaded active running SKY LAB OpenBao rotasyonu\n" +
			"skylab-toplu-x-ozet.service loaded active running SKY LAB skylab-toplu-x: ozet\n" +
			"skylab-deployer.service loaded active running SKY LAB yayın ajanı\n" +
			"docker.service loaded active running Docker Application Container Engine\n"), nil
	}}
	b, err := s.Etkin(context.Background())
	if err != nil || len(b) != 4 {
		t.Fatalf("%v %v", b, err)
	}
	if !b[1].Gecici || b[0].Gecici || b[1].Aciklama != "SKY LAB skylab-toplu-x: ozet" {
		t.Fatalf("%+v", b)
	}
	// Yalnız okuyan alt komutlar.
	for _, c := range cagrilar {
		if !strings.HasPrefix(c, "systemctl list-units ") && !strings.HasPrefix(c, "systemctl show ") {
			t.Fatalf("yazan systemctl çağrısı: %s", c)
		}
	}
	// Ajanın kendi servisine "show" sorulmaz.
	for _, c := range cagrilar {
		if strings.HasSuffix(c, "skylab-deployer.service") {
			t.Fatalf("ajanın birimi soruldu: %s", c)
		}
	}
}

func TestKilitDosyasiUmasktanBagimsiz(t *testing.T) {
	eski := syscall.Umask(0o077)
	defer syscall.Umask(eski)
	yol := filepath.Join(t.TempDir(), "k.lock")
	k, err := Dene(yol)
	if err != nil {
		t.Fatal(err)
	}
	_ = k.Birak()
	fi, _ := os.Stat(yol)
	if fi.Mode().Perm() != 0o644 {
		t.Fatalf("umask 077 ile %v", fi.Mode().Perm())
	}
	// Var olan dosyanın kipine ve içeriğine dokunulmaz.
	_ = os.Chmod(yol, 0o640)
	_ = os.WriteFile(yol, []byte("x"), 0o640)
	k, _ = Dene(yol)
	_ = k.Birak()
	fi, _ = os.Stat(yol)
	b, _ := os.ReadFile(yol)
	if fi.Mode().Perm() != 0o640 || string(b) != "x" {
		t.Fatalf("var olan dosya değişti: %v %q", fi.Mode().Perm(), b)
	}
}
