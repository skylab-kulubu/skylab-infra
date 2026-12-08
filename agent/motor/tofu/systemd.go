package tofu

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Systemd OpenTofu'yu her çağrıda ayrı, geçici ve kısıtlı bir systemd biriminde koşar (sunucu):
//   - root değil: ayrı bir sistem kullanıcısı (kurulumda açılır; kabuğu ve parolası yok);
//   - ağ yalnız 127.0.0.1: OpenTofu ve sağlayıcı yalnız ajanın yerel vekillerine ulaşır, başka hiçbir yere bağlanamaz
//     (kimlikler vekilde; bkz. vekil.go);
//   - dosya sistemi salt okur; ajanın durum dizini gizlenir, yalnız bu çağrının içeriği ve araçları salt okur, çalışma
//     dizini ve kökün state dizini yazılabilir görünür;
//   - yetki yükseltme, ayrıcalıklı yetenek, aygıt, çekirdek ayarı yok.
//
// Ortam değişkenleri birimin özelliklerine ya da diske yazılmaz (aynı makinedeki başka bir kullanıcı birim
// özelliklerini okuyabilir): ajanın kendi ikilisi sarmalayıcı olarak koşar, ortamı standart girişten tek satır
// okur ve OpenTofu'yu o ortamla başlatır (skylab-deployer tofu-sarmal).
type Systemd struct {
	// Kullanici OpenTofu'nun koştuğu sistem kullanıcısı.
	Kullanici string
	// Sarmalayici ajanın kendi ikilisi (tofu-sarmal komutu).
	Sarmalayici string
	// Gizle birimde boş bir dizinle örtülen yol (ajanın durum dizini); içerik, araçlar, çalışma ve state dizinleri bu
	// yolun altındaysa yalnız onlar yeniden görünür.
	Gizle string
	// Araclar OpenTofu ve sağlayıcı aynasının dizini (salt okur bağlanır).
	Araclar string
	// SystemdRun systemd-run'ın yolu (boşsa /usr/bin/systemd-run).
	SystemdRun string
}

// Birim adı önekleri: salt okur birimler sihirbazların çakışma denetimine girmez; yazan birim yalnız ortak kilit
// tutulurken başlar (ortak kilit sözleşmesi).
const (
	okumaBirimi = "skylab-ajan-okuma-tofu"
	yazanBirim  = "skylab-deployer-tofu"
)

// Calistir OpenTofu'yu geçici birimde koşar ve bitmesini bekler.
func (s Systemd) Calistir(ctx context.Context, tofu string, is Is) (Sonuc, error) {
	u, err := user.Lookup(s.Kullanici)
	if err != nil {
		return Sonuc{}, fmt.Errorf("OpenTofu kullanıcısı yok: %w", err)
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	if uid == 0 || gid == 0 {
		return Sonuc{}, errors.New("OpenTofu kullanıcısı root olamaz")
	}
	// Çalışma ve state dizini yalnız bu kullanıcıya açık (0700); ajan root olduğu için okumaya devam eder.
	for _, d := range []string{is.Calisma, is.State} {
		if err := sahiplen(d, uid, gid); err != nil {
			return Sonuc{}, err
		}
	}
	// Birimin kendi /tmp'si var (PrivateTmp): geçici dosyalar ve sağlayıcının yerel soketi oraya. Uzun bir çalışma
	// dizini yolu Unix soketinin 108 baytlık yol sınırını aşıp sağlayıcının başlamasını engelleyebilirdi.
	ortamListesi := make([]string, 0, len(is.Ortam))
	for _, e := range is.Ortam {
		if !strings.HasPrefix(e, "TMPDIR=") {
			ortamListesi = append(ortamListesi, e)
		}
	}
	ortamListesi = append(ortamListesi, "TMPDIR=/tmp")
	ortam, err := json.Marshal(ortamListesi)
	if err != nil {
		return Sonuc{}, err
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	onek := okumaBirimi
	if is.Yazar {
		onek = yazanBirim
	}
	birim := onek + "-" + hex.EncodeToString(b)
	ozellikler := []string{
		"User=" + s.Kullanici, "Group=" + s.Kullanici,
		"NoNewPrivileges=yes", "ProtectSystem=strict", "ProtectHome=yes", "PrivateTmp=yes", "PrivateDevices=yes",
		"ProtectKernelTunables=yes", "ProtectKernelModules=yes", "ProtectKernelLogs=yes", "ProtectControlGroups=yes",
		"ProtectClock=yes", "ProtectHostname=yes", "RestrictSUIDSGID=yes", "RestrictRealtime=yes", "LockPersonality=yes",
		"RestrictNamespaces=yes", "CapabilityBoundingSet=", "AmbientCapabilities=", "SystemCallArchitectures=native",
		"RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX", "IPAddressDeny=any", "IPAddressAllow=localhost",
		"UMask=0077", "RuntimeMaxSec=1800", "ProtectProc=invisible", "ProcSubset=pid", "PrivateIPC=yes",
		"SystemCallFilter=@system-service", "SystemCallErrorNumber=EPERM", "MemoryMax=2G", "TasksMax=512",
		// Sunucudaki sır taşıyan yerler (varsa) birimde hiç görünmez.
		"InaccessiblePaths=-/etc/credstore -/run/credentials -/etc/dokploy -/var/lib/docker -/etc/skylab-db-backup -/etc/openbao -/etc/skylab-infra -/root",
	}
	if s.Gizle != "" {
		ozellikler = append(ozellikler, "TemporaryFileSystem="+s.Gizle+":ro")
	}
	if is.Icerik != "" {
		ozellikler = append(ozellikler, "BindReadOnlyPaths="+is.Icerik)
	}
	ozellikler = append(ozellikler, "BindReadOnlyPaths="+s.Araclar, "BindReadOnlyPaths="+s.Sarmalayici,
		"BindPaths="+is.Calisma, "BindPaths="+is.State, "WorkingDirectory="+is.Calisma)
	arglar := []string{"--quiet", "--wait", "--pipe", "--collect", "--service-type=exec", "--unit=" + birim,
		"--description=skylab-deployer OpenTofu"}
	for _, o := range ozellikler {
		arglar = append(arglar, "-p", o)
	}
	arglar = append(arglar, "--", s.Sarmalayici, "tofu-sarmal", tofu, "-chdir="+is.Kok)
	arglar = append(arglar, is.Arglar...)
	run := s.SystemdRun
	if run == "" {
		run = "/usr/bin/systemd-run"
	}
	c := exec.CommandContext(ctx, run, arglar...)
	c.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	c.Stdin = bytes.NewReader(append(ortam, '\n'))
	c.Cancel = func() error {
		// systemd-run'ı öldürmek birimi durdurmaz: birimi durdur.
		_ = exec.Command("/usr/bin/systemctl", "stop", birim+".service").Run()
		return c.Process.Signal(syscall.SIGTERM)
	}
	c.WaitDelay = 30 * time.Second
	var out, serr bytes.Buffer
	c.Stdout, c.Stderr = &out, &serr
	err = c.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return Sonuc{Kod: ee.ExitCode(), Cikti: out.Bytes(), Hata: serr.Bytes()}, nil
	}
	if err != nil {
		return Sonuc{}, err
	}
	return Sonuc{Cikti: out.Bytes(), Hata: serr.Bytes()}, nil
}

// sahiplen dizini ve içindekileri kullanıcıya verir; sembolik bağlantıları izlemez.
func sahiplen(dizin string, uid, gid int) error {
	return filepath.WalkDir(dizin, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(p, uid, gid)
	})
}

// SarmalayiciCalistir "tofu-sarmal" komutudur: standart girişten tek satır JSON ortam okur ve OpenTofu'yu yalnız o
// ortamla başlatır (bu süreç OpenTofu olur). Yalnız Systemd çalıştırıcısının birimi içinde kullanılır.
func SarmalayiciCalistir(arglar []string, giris io.Reader) error {
	if len(arglar) < 1 || !filepath.IsAbs(arglar[0]) || filepath.Base(arglar[0]) != "tofu" {
		return errors.New("tofu-sarmal: ilk bağımsız değişken OpenTofu'nun mutlak yolu olmalı")
	}
	satir, err := satirOku(giris, 1<<20)
	if err != nil {
		return err
	}
	var ortam []string
	if err := json.Unmarshal(satir, &ortam); err != nil {
		return errors.New("tofu-sarmal: ortam satırı çözülemedi")
	}
	for _, e := range ortam {
		if k, _, ok := strings.Cut(e, "="); !ok || k == "" || strings.ContainsAny(k, " \x00") {
			return errors.New("tofu-sarmal: geçersiz ortam değişkeni")
		}
	}
	return syscall.Exec(arglar[0], append([]string{"tofu"}, arglar[1:]...), ortam)
}

func satirOku(r io.Reader, sinir int) ([]byte, error) {
	var b []byte
	bir := make([]byte, 1)
	for len(b) <= sinir {
		n, err := r.Read(bir)
		if n == 1 {
			if bir[0] == '\n' {
				return b, nil
			}
			b = append(b, bir[0])
		}
		if err != nil {
			return nil, errors.New("tofu-sarmal: ortam satırı okunamadı")
		}
	}
	return nil, errors.New("tofu-sarmal: ortam satırı çok uzun")
}
