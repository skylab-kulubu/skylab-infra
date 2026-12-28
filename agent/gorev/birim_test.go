package gorev

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const deger = "sifre-gibi-bir-deger"

// sahte systemd-run ile systemctl: ikisi de argümanlarını bir dosyaya yazar, sonra betik koşar.
func sahteKosucu(t *testing.T, betik string) (k *Kosucu, arglar func(ad string) string) {
	t.Helper()
	dizin := t.TempDir()
	ac := func(ad, govde string) string {
		yol := filepath.Join(dizin, ad)
		if err := os.WriteFile(yol, []byte("#!/bin/bash\nprintf '%s\\n' \"$@\" >> '"+yol+".arg'\nenv >> '"+yol+".arg'\n"+govde+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return yol
	}
	// Soket yolu macOS'ta 104 bayttan kısa olmalı.
	soket, err := os.MkdirTemp("", "g")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(soket) })
	k = &Kosucu{Gizle: "/var/lib/x", SoketKoku: soket, SystemdRun: ac("systemd-run", betik), Systemctl: ac("systemctl", "")}
	return k, func(ad string) string {
		b, _ := os.ReadFile(filepath.Join(dizin, ad+".arg"))
		return string(b)
	}
}

var betikTanimi = Tanim{Ad: "olgu", Kip: Betik, Sirlar: []string{"anahtar"}, SureDk: 5}

func TestKos(t *testing.T) {
	k, arglar := sahteKosucu(t, `echo silinen 3; echo "deger `+deger+`"; echo "hata `+deger+`" >&2; exit 4`)
	s, err := k.Kos(t.Context(), 7, betikTanimi, "/var/lib/x/gorev/olgu", map[string]string{"anahtar": deger})
	if err != nil || s.Kod != 4 || s.SureDoldu || !slices.Equal(s.Satirlar, []string{"silinen 3", "deger [gizli]", ""}) || s.Hata != "hata [gizli]\n" {
		t.Fatalf("%+v %v", s, err)
	}
	a := arglar("systemd-run")
	if strings.Contains(a, deger) {
		t.Error("sır komut satırında ya da ortamda")
	}
	for _, bek := range []string{"--unit=skylab-deployer-gorev-7.service", "--wait", "--collect", "DynamicUser=yes", "ProtectSystem=strict", "RuntimeMaxSec=300",
		"TemporaryFileSystem=/var/lib/x:ro", "BindReadOnlyPaths=/var/lib/x/gorev/olgu", "LoadCredential=anahtar:" + k.SoketKoku + "/7/anahtar",
		"--\n/bin/bash\n-euo\npipefail\n/var/lib/x/gorev/olgu/betik.sh\n"} {
		if !strings.Contains(a, bek) {
			t.Errorf("%q yok:\n%s", bek, a)
		}
	}
	// systemd-run bir ağ adını ("localhost") yalnız kendi satırında çözer. Sunucunun her adresi yasaktır.
	var aglar []string
	for _, satir := range strings.Split(a, "\n") {
		if yasak, var_ := strings.CutPrefix(satir, "IPAddressDeny="); var_ {
			l := strings.Fields(yasak)
			for _, x := range l {
				if _, _, err := net.ParseCIDR(x); len(l) > 1 && err != nil && net.ParseIP(x) == nil {
					t.Errorf("%q başka adresle yan yana: %s", x, satir)
				}
			}
			aglar = append(aglar, l...)
		}
	}
	for _, x := range []string{"localhost", "link-local", "multicast", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "fc00::/7"} {
		if !slices.Contains(aglar, x) {
			t.Errorf("%s yasak değil", x)
		}
	}
	kendi, err := net.InterfaceAddrs()
	if err != nil || len(kendi) == 0 {
		t.Fatal(kendi, err)
	}
	for _, x := range kendi {
		if !slices.Contains(aglar, x.(*net.IPNet).IP.String()) {
			t.Errorf("sunucunun %s adresi yasak değil: %s", x, aglar)
		}
	}
	if l, err := os.ReadDir(k.SoketKoku); err != nil || len(l) != 0 {
		t.Errorf("soket kaldı: %v %v", l, err)
	}
}

func TestKosDurur(t *testing.T) {
	k, arglar := sahteKosucu(t, "exit 0")
	for ad, sirlar := range map[string]map[string]string{"sır yok": {}, "başka sır": {"baska": "x"}, "boş sır": {"anahtar": ""}} {
		if _, err := k.Kos(t.Context(), 7, betikTanimi, "/x", sirlar); err == nil {
			t.Errorf("%s: koştu", ad)
		}
	}
	teshis := betikTanimi
	teshis.Kip = Teshis
	if _, err := k.Kos(t.Context(), 7, teshis, "/x", map[string]string{"anahtar": deger}); err == nil {
		t.Error("teşhis betik gibi koştu")
	}
	if a := arglar("systemd-run"); a != "" {
		t.Errorf("birim başladı: %s", a)
	}
	k.SystemdRun = filepath.Join(t.TempDir(), "yok")
	if _, err := k.Kos(t.Context(), 7, betikTanimi, "/x", map[string]string{"anahtar": deger}); err == nil || strings.Contains(err.Error(), deger) {
		t.Errorf("başlatılamayan birim: %v", err)
	}
}

func TestKosSureVeIptal(t *testing.T) {
	sirlar := map[string]string{"anahtar": deger}
	k, _ := sahteKosucu(t, "sleep 0.3; exit 1")
	if s, err := k.kos(t.Context(), 7, betikTanimi, "/x", sirlar, 200*time.Millisecond); err != nil || !s.SureDoldu {
		t.Errorf("süre: %+v %v", s, err)
	}
	// systemd-run'ın ölmesi birimi durdurmaz: iptalde birim ayrıca durdurulur.
	k, arglar := sahteKosucu(t, "exec sleep 30")
	ctx, iptal := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, iptal)
	if _, err := k.Kos(ctx, 7, betikTanimi, "/x", sirlar); err != context.Canceled {
		t.Errorf("iptal: %v", err)
	}
	if a := arglar("systemctl"); !strings.HasPrefix(a, "stop\nskylab-deployer-gorev-*.service\n") {
		t.Errorf("birim durdurulmadı: %q", a)
	}
}

func TestSun(t *testing.T) {
	soket, err := os.MkdirTemp("", "g")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(soket)
	yol := filepath.Join(soket, "a")
	kapat, err := sun(yol, deger)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // systemd bağlantıyı yineleyebilir
		c, err := net.Dial("unix", yol)
		if err != nil {
			t.Fatal(err)
		}
		if b, err := io.ReadAll(c); err != nil || string(b) != deger {
			t.Errorf("%q %v", b, err)
		}
		_ = c.Close()
	}
	kapat()
	if _, err := net.Dial("unix", yol); err == nil {
		t.Error("kapandıktan sonra okunuyor")
	}
}

func TestSinirli(t *testing.T) {
	s := &sinirli{kalan: 5}
	for _, p := range []string{"abc", "defg", "h"} {
		if n, err := io.WriteString(s, p); n != len(p) || err != nil {
			t.Errorf("%d %v", n, err)
		}
	}
	if s.b.String() != "abcde" {
		t.Errorf("%q", s.b.String())
	}
}
