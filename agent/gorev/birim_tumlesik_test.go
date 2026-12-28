//go:build tumlesik

package gorev

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// gercekKosucu sunucudaki gibi kurulmuş koşucudur: root, durum dizini 0700, görev içeriği onun altında.
func gercekKosucu(t *testing.T) (k *Kosucu, durum string) {
	t.Helper()
	if os.Getenv("GOREV_DENEME") == "" {
		t.Skip("GOREV_DENEME yok (root ve systemd gerekir)")
	}
	durum = "/var/lib/skylab-gorev-deneme"
	if err := errors.Join(os.RemoveAll(durum), os.MkdirAll(durum, 0o700), os.WriteFile(durum+"/ajan-sirri", []byte("x"), 0o644)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(durum) })
	return &Kosucu{Gizle: durum, SoketKoku: "/run/skylab-gorev-deneme", SystemdRun: "/usr/bin/systemd-run", Systemctl: "/usr/bin/systemctl"}, durum
}

func betikYaz(t *testing.T, durum, metin string) string {
	t.Helper()
	dizin := filepath.Join(durum, "gorev", "icerik", "olgu")
	if err := errors.Join(os.MkdirAll(dizin, 0o755), os.WriteFile(filepath.Join(dizin, "betik.sh"), []byte(metin), 0o644)); err != nil {
		t.Fatal(err)
	}
	return dizin
}

func TestTumlesikBirim(t *testing.T) {
	k, durum := gercekKosucu(t)
	dis, err := net.Listen("tcp", "127.0.0.1:0") // sunucunun kendi servisleri gibi
	if err != nil {
		t.Fatal(err)
	}
	defer dis.Close()
	port := dis.Addr().(*net.TCPAddr).Port
	kopru, err := exec.Command("sh", "-c", `ip -4 -o addr show docker0 | awk '{split($4, a, "/"); print a[1]}'`).Output()
	if err != nil || len(strings.TrimSpace(string(kopru))) == 0 {
		t.Fatalf("docker köprüsünün adresi: %q %v", kopru, err)
	}
	agda, err := net.Listen("tcp", net.JoinHostPort(strings.TrimSpace(string(kopru)), "0"))
	if err != nil {
		t.Fatal(err)
	}
	defer agda.Close()
	// Sunucunun dış adresi: güvenlik duvarının dışarıya kapattığı bir kapı buradan açılmamalı.
	const disAdres = "203.0.113.7"
	if b, err := exec.Command("ip", "addr", "add", disAdres+"/32", "dev", "lo").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
	t.Cleanup(func() { _ = exec.Command("ip", "addr", "del", disAdres+"/32", "dev", "lo").Run() })
	acik, err := net.Listen("tcp", disAdres+":0")
	if err != nil {
		t.Fatal(err)
	}
	defer acik.Close()
	// Aranan değer betikte açık durmaz ([g] deseni): betiğin kendi komutları da süreç listesindedir.
	const metin = `dene() { local ad=$1; shift; if "$@" >/dev/null 2>&1; then echo "$ad evet"; else echo "$ad hayir"; fi; }
baglan() { timeout 5 bash -c "exec 3<>/dev/tcp/$1/$2"; }
[[ $(<"$CREDENTIALS_DIRECTORY/anahtar") == BEKLENEN ]] && echo "sir evet" || echo "sir hayir"
dene root test "$(id -u)" = 0
dene durum cat DURUM/ajan-sirri
dene kendi cat DURUM/gorev/icerik/olgu/betik.sh
dene kendineyazar touch DURUM/gorev/icerik/olgu/x
dene etcyazar touch /etc/x
dene tmpyazar touch /tmp/x
dene docker test -w /var/run/docker.sock
dene soketler ls /run/skylab-gorev-deneme
dene sudo sudo -n true
dene yerel baglan 127.0.0.1 YEREL
dene sifir baglan 0.0.0.0 YEREL
dene kopru baglan KOPRU
dene disadres baglan DISADRES
dene internet baglan github.com 443
dene sureclerde grep -qa BEKLENEN /proc/[0-9]*/cmdline /proc/[0-9]*/environ
systemctl show "$(sed 's#.*/##' /proc/self/cgroup)" > /tmp/ozellik 2>/dev/null || true
dene ozellikte grep -q BEKLENEN /tmp/ozellik
exit 7
`
	kopruPort := strings.TrimSpace(string(kopru)) + " " + strconv.Itoa(agda.Addr().(*net.TCPAddr).Port)
	dizin := betikYaz(t, durum, strings.NewReplacer("BEKLENEN", strings.Replace(deger, "g", "[g]", 1), "DURUM", durum, "YEREL", strconv.Itoa(port), "KOPRU", kopruPort,
		"DISADRES", disAdres+" "+strconv.Itoa(acik.Addr().(*net.TCPAddr).Port)).Replace(metin))

	// Koşu sürerken birimin özellikleri ve süreç listesi root'a bakılarak da denetlenir.
	gorunen := make(chan string, 1)
	go func() {
		var b strings.Builder
		for range 20 {
			o, _ := exec.Command("systemctl", "show", birimOneki+"7.service").Output()
			p, _ := exec.Command("ps", "-eo", "args").Output()
			b.Write(o)
			b.Write(p)
			time.Sleep(50 * time.Millisecond)
		}
		gorunen <- b.String()
	}()
	s, err := k.Kos(t.Context(), 7, betikTanimi, dizin, map[string]string{"anahtar": deger})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("hata metni: %s", s.Hata)
	bek := []string{"sir evet", "root hayir", "durum hayir", "kendi evet", "kendineyazar hayir", "etcyazar hayir", "tmpyazar evet", "docker hayir", "soketler hayir", "sudo hayir",
		"yerel hayir", "sifir hayir", "kopru hayir", "disadres hayir", "internet evet", "sureclerde hayir", "ozellikte hayir", ""}
	if s.Kod != 7 || s.SureDoldu || !slices.Equal(s.Satirlar, bek) {
		t.Errorf("kod %d, süre %v\n%s\nbeklenen\n%s", s.Kod, s.SureDoldu, strings.Join(s.Satirlar, "\n"), strings.Join(bek, "\n"))
	}
	if g := <-gorunen; strings.Contains(g, deger) || !strings.Contains(g, "Description=skylab-deployer görev olgu") {
		t.Errorf("sır birimin özelliğinde ya da süreç listesinde, ya da birim hiç görülmedi (%d bayt)", len(g))
	}
	for _, x := range []net.Listener{dis, agda, acik} { // denetimin kendisi: aynı bağlantı birimin dışından kurulur
		c, err := net.Dial("tcp", x.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_ = c.Close()
	}
	if birimKaldi(t) {
		t.Error("birim kaldı")
	}
}

func TestTumlesikBirimDurur(t *testing.T) {
	k, durum := gercekKosucu(t)
	sirlar := map[string]string{"anahtar": deger}
	dizin := betikYaz(t, durum, "echo basladi\nsleep 60\n")
	bas := time.Now()
	s, err := k.kos(t.Context(), 7, betikTanimi, dizin, sirlar, 2*time.Second)
	if err != nil || !s.SureDoldu || s.Kod == 0 || time.Since(bas) > 20*time.Second {
		t.Errorf("süre: %+v %v (%s)", s, err, time.Since(bas))
	}

	// İptal birimi de durdurur.
	ctx, iptal := context.WithCancel(t.Context())
	time.AfterFunc(2*time.Second, iptal)
	if _, err := k.Kos(ctx, 7, betikTanimi, dizin, sirlar); !errors.Is(err, context.Canceled) {
		t.Errorf("iptal: %v", err)
	}
	if birimKaldi(t) {
		t.Error("iptalden sonra birim koşuyor")
	}

	// Ajan ölürse birim koşmayı sürdürür; yeni ajan onu durdurur.
	c := exec.Command("systemd-run", "--quiet", "--collect", "--unit="+birimOneki+"8.service", "sleep", "60")
	if b, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
	if !birimVar(t) {
		t.Fatal("birim başlamadı")
	}
	for range 2 { // ikincisinde koşan birim yoktur
		if err := k.Durdur(t.Context()); err != nil {
			t.Errorf("durdur: %v", err)
		}
	}
	if birimKaldi(t) {
		t.Error("artık birim koşuyor")
	}
}

// birimKaldi biten birimin listeden düşmesini kısa süre bekler: systemd onu bir an sonra toplar.
func birimKaldi(t *testing.T) bool {
	t.Helper()
	for range 30 {
		if !birimVar(t) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
	return true
}

func birimVar(t *testing.T) bool {
	t.Helper()
	b, err := exec.Command("systemctl", "list-units", "--no-legend", "--plain", birimOneki+"*").Output()
	if err != nil {
		t.Fatal(err)
	}
	return len(strings.TrimSpace(string(b))) != 0
}
