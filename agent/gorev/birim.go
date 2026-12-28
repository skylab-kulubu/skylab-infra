package gorev

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Kosucu görev betiğini geçici bir systemd biriminde koşar.
//
// Birim root değildir (systemd'nin o koşu için açtığı kullanıcı), dosya sistemi salt okurdur ve ajanın durum dizini ile
// sunucudaki sır dizinleri görünmez; yalnız görevin kendi dizini görünür. Dışarıya çıkabilir ama sunucunun kendisine ve özel
// ağlara (OpenBao, Dokploy, kaplar) bağlanamaz: bir görev iç servislere ulaşamaz.
//
// Sır değeri komut satırına, birim özelliğine, ortama ya da diske yazılmaz: systemd onu ajanın bir Unix soketinden okur ve
// yalnız o birimin gördüğü $CREDENTIALS_DIRECTORY'ye koyar.
type Kosucu struct {
	// Gizle birimde boş görünen dizin: ajanın durum dizini. Görevin dizini onun altındadır.
	Gizle string
	// SoketKoku sır soketlerinin dizini (bellekte duran, yalnız root'a açık).
	SoketKoku string
	// SystemdRun ve Systemctl testte değişir.
	SystemdRun, Systemctl string
}

// SoketKoku sunucudaki yerdir.
const SoketKoku = "/run/skylab-deployer-gorev"

// birimOneki: sihirbazlar bu önekle koşan bir birim görünce başlamaz; ajan kendi birimleri için beklemez (kilit paketi).
const birimOneki = "skylab-deployer-gorev-"

// Sonuc betiğin sonucudur. Hata standart hatadır, sırları silinmiş olarak yalnız sunucudaki tam günlüğe gider.
type Sonuc struct {
	Kod       int
	SureDoldu bool
	Satirlar  []string
	Hata      string
}

// enCokMetin betiğin çıktısından ve hata metninden tutulan en çok bayt.
const enCokMetin = 64 << 10

// Kos betiği koşar ve bitmesini bekler. dizin görevin onaylı içerikteki dizinidir, id kaydın kimliği. Betiğin sıfır dışında
// bir kodla bitmesi hata değildir (Sonuc.Kod); hata, betiğin hiç başlatılamadığını söyler.
func (k *Kosucu) Kos(ctx context.Context, id int64, t Tanim, dizin string, sirlar map[string]string) (Sonuc, error) {
	return k.kos(ctx, id, t, dizin, sirlar, time.Duration(t.SureDk)*time.Minute)
}

func (k *Kosucu) kos(ctx context.Context, id int64, t Tanim, dizin string, sirlar map[string]string, sure time.Duration) (Sonuc, error) {
	if t.Kip != Betik || len(sirlar) != len(t.Sirlar) {
		return Sonuc{}, errors.New("görev betik değil ya da sırları eksik")
	}
	birim := fmt.Sprintf("%s%d.service", birimOneki, id)
	soketler := filepath.Join(k.SoketKoku, fmt.Sprint(id))
	_ = os.RemoveAll(soketler) // ölen bir ajandan kalmış olabilir
	if err := os.MkdirAll(soketler, 0o700); err != nil {
		return Sonuc{}, err
	}
	defer os.RemoveAll(soketler)
	kendi, err := kendiAdresleri()
	if err != nil {
		return Sonuc{}, err
	}
	arglar := []string{"--quiet", "--wait", "--pipe", "--collect", "--service-type=exec", "--unit=" + birim,
		"--description=skylab-deployer görev " + t.Ad}
	for _, o := range ozellikler(k.Gizle, dizin, kendi, sure) {
		arglar = append(arglar, "-p", o)
	}
	var degerler []string
	for _, ad := range t.Sirlar {
		d, var_ := sirlar[ad]
		if !var_ || d == "" {
			return Sonuc{}, errors.New("görevin bir sırrı eksik")
		}
		yol := filepath.Join(soketler, ad)
		kapat, err := sun(yol, d)
		if err != nil {
			return Sonuc{}, err
		}
		defer kapat()
		degerler = append(degerler, d, "[gizli]")
		arglar = append(arglar, "-p", "LoadCredential="+ad+":"+yol)
	}
	arglar = append(arglar, "--", "/bin/bash", "-euo", "pipefail", filepath.Join(dizin, t.Kip.Dosya()))

	c := exec.CommandContext(ctx, k.SystemdRun, arglar...)
	c.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	// systemd-run'ı öldürmek birimi durdurmaz.
	c.Cancel = func() error {
		return errors.Join(k.Durdur(context.WithoutCancel(ctx)), c.Process.Signal(syscall.SIGTERM))
	}
	c.WaitDelay = 30 * time.Second
	cikti, hata := &sinirli{kalan: enCokMetin}, &sinirli{kalan: enCokMetin}
	c.Stdout, c.Stderr = cikti, hata
	bas := time.Now()
	err = c.Run()
	if ctx.Err() != nil {
		return Sonuc{}, ctx.Err()
	}
	gizle := strings.NewReplacer(degerler...)
	s := Sonuc{Satirlar: strings.Split(gizle.Replace(cikti.b.String()), "\n"), Hata: gizle.Replace(hata.b.String())}
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee):
		s.Kod, s.SureDoldu = ee.ExitCode(), time.Since(bas) >= sure
	case err != nil:
		return Sonuc{}, err
	}
	return s, nil
}

// Durdur koşan bütün görev birimlerini durdurur. Ajan görevleri tek tek ve bekleyerek koşar: yeni başlayan bir ajanın
// bulduğu birim, ölen bir ajandan kalmıştır.
func (k *Kosucu) Durdur(ctx context.Context) error {
	ctx, iptal := context.WithTimeout(ctx, time.Minute)
	defer iptal()
	c := exec.CommandContext(ctx, k.Systemctl, "stop", birimOneki+"*.service")
	c.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	return c.Run()
}

// kendiAdresleri sunucunun bütün adresleridir. Dış adresi de içindedir: oraya giden bağlantı sunucudan çıkmaz, dışarıya
// kapalı bir kapıyı güvenlik duvarını atlayarak açardı.
func kendiAdresleri() (string, error) {
	l, err := net.InterfaceAddrs()
	if err != nil {
		return "", fmt.Errorf("sunucunun adresleri okunamadı: %w", err)
	}
	var b strings.Builder
	for _, a := range l {
		if n, var_ := a.(*net.IPNet); var_ {
			b.WriteString(" " + n.IP.String())
		}
	}
	return b.String(), nil
}

// ozellikler birimin kısıtlarıdır. kendi sunucunun adresleridir.
func ozellikler(gizle, dizin, kendi string, sure time.Duration) []string {
	return []string{
		"DynamicUser=yes", "NoNewPrivileges=yes", "ProtectSystem=strict", "ProtectHome=yes", "PrivateTmp=yes",
		"PrivateDevices=yes", "ProtectKernelTunables=yes", "ProtectKernelModules=yes", "ProtectKernelLogs=yes",
		"ProtectControlGroups=yes", "ProtectClock=yes", "ProtectHostname=yes", "ProtectProc=invisible", "ProcSubset=pid",
		"PrivateIPC=yes", "RestrictSUIDSGID=yes", "RestrictRealtime=yes", "RestrictNamespaces=yes", "LockPersonality=yes",
		"CapabilityBoundingSet=", "AmbientCapabilities=", "SystemCallArchitectures=native", "SystemCallFilter=@system-service",
		"SystemCallErrorNumber=EPERM", "UMask=0077", "MemoryMax=512M", "TasksMax=128", "TimeoutStopSec=10",
		fmt.Sprintf("RuntimeMaxSec=%d", int(sure.Seconds())),
		"RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX",
		// İzin listesi yasağa üstündür: yalnız sistemin yerel ad çözücüsü açık kalır.
		"IPAddressAllow=127.0.0.53 127.0.0.54",
		// Yasak satırları toplanır. systemd-run bir adı yalnız kendi satırında çözer, başka adresle yan yana gelirse birimi
		// başlatmaz.
		"IPAddressDeny=localhost", "IPAddressDeny=link-local", "IPAddressDeny=multicast",
		"IPAddressDeny=10.0.0.0/8 172.16.0.0/12 192.168.0.0/16 100.64.0.0/10 fc00::/7" + kendi,
		"InaccessiblePaths=-/etc/credstore -/etc/dokploy -/var/lib/docker -/etc/skylab-db-backup -/etc/openbao -/etc/skylab-infra -/root",
		"TemporaryFileSystem=" + gizle + ":ro", "BindReadOnlyPaths=" + dizin,
		"Environment=LANG=C.UTF-8 PATH=/usr/bin:/bin HOME=/tmp", "WorkingDirectory=/tmp",
	}
}

// sun değeri bir Unix soketinden okuyana verir. systemd LoadCredential'da soket yolunu bağlanıp sonuna dek okur.
func sun(yol, deger string) (kapat func(), err error) {
	l, err := net.Listen("unix", yol)
	if err != nil {
		return nil, fmt.Errorf("sır soketi açılamadı: %w", err)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = io.WriteString(c, deger)
			_ = c.Close()
		}
	}()
	return func() { _ = l.Close() }, nil
}

// sinirli yazılanın yalnız ilk kalan baytını tutar, gerisini yutar.
type sinirli struct {
	b     bytes.Buffer
	kalan int
}

func (s *sinirli) Write(p []byte) (int, error) {
	n := min(len(p), s.kalan)
	s.kalan -= n
	s.b.Write(p[:n])
	return len(p), nil
}
