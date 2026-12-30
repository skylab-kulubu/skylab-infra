package veritabani

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

const (
	// VarsayilanAlici gece yedeğinin de kullandığı age açık anahtarıdır. Özel anahtar sunucuda yoktur.
	VarsayilanAlici = "/etc/skylab-db-backup/age-recipient.txt"
	// VarsayilanDokumDizini ajanın durum dizininin altındadır: ajanın birimi kök kullanıcının ev dizinini görmez.
	VarsayilanDokumDizini = "/var/lib/skylab-deployer/dokum"
	// DokumOmru: göçü başlatacak yazımdan hemen önce döküm bundan eskiyse yenisi alınır.
	DokumOmru = time.Hour
	// dokumSaklama: bundan eski dökümleri ajan siler.
	dokumSaklama = 14 * 24 * time.Hour
	dokumSuresi  = 30 * time.Minute

	pgDump     = `PGPASSWORD="$POSTGRES_PASSWORD" exec pg_dump -Fc --lock-wait-timeout=5min -U "${POSTGRES_USER:-postgres}" -d "$1"`
	ageBasligi = "age-encryption.org/v1"
)

// Dokum yayından önce alınmış şifreli bir dökümdür.
type Dokum struct {
	Yol    string    `json:"yol"`
	Boyut  int64     `json:"boyut"`
	SHA256 string    `json:"sha256"`
	Zaman  time.Time `json:"zaman"`
}

// Dokumcu veritabanının yayın öncesi dökümünü alır. Döküm diske açık inmez: pg_dump'ın çıktısı doğrudan age'e akar, aynı
// akış pg_restore'a da verilir ve içindekiler listesi oradan okunur.
type Dokumcu struct {
	Istemci *Istemci
	Dizin   string
	Alici   string
	Saat    func() time.Time
}

func (d *Dokumcu) simdi() time.Time {
	if d.Saat != nil {
		return d.Saat()
	}
	return time.Now()
}

var (
	reAlici    = regexp.MustCompile(`^age1[0-9a-z]{58}$`)
	reDokumAdi = regexp.MustCompile(`^db-[a-z0-9_]+-oncesi-[0-9]{8}T[0-9]{6}Z\.dump\.age(\.yarim)?$`)
)

// Hazir dökümün alınabileceğini, döküm almadan denetler: age kurulu ve alıcısı yerinde.
func (d *Dokumcu) Hazir() error {
	if _, err := exec.LookPath("age"); err != nil {
		return errors.New("döküm: age kurulu değil")
	}
	return d.AliciHazir()
}

// AliciHazir alıcı dosyasında tam bir açık anahtar olduğunu denetler. Özel anahtar bulunursa durur: sunucuda olmamalı.
func (d *Dokumcu) AliciHazir() error {
	f, err := os.Open(d.Alici)
	if err != nil {
		return errors.New("döküm: age alıcısı okunamadı")
	}
	defer f.Close()
	ham, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return errors.New("döküm: age alıcısı okunamadı")
	}
	if bytes.Contains(ham, []byte("AGE-SECRET-KEY-")) {
		return errors.New("döküm: age alıcı dosyasında özel anahtar var")
	}
	n := 0
	for _, satir := range strings.Split(string(ham), "\n") {
		switch {
		case reAlici.MatchString(satir):
			n++
		case strings.TrimSpace(satir) != "" && !strings.HasPrefix(satir, "#"):
			return errors.New("döküm: age alıcı dosyasında tanınmayan satır var")
		}
	}
	if n != 1 {
		return fmt.Errorf("döküm: age alıcı dosyasında bir açık anahtar beklenirken %d var", n)
	}
	return nil
}

// Al veritabanının dökümünü alır ve şifreli dosyayı verir. pg_dump, age ve pg_restore'un üçü de başarılı bitmeli,
// içindekiler listesinde ürünün tablolarının verisi olmalıdır; yoksa yarım dosya silinir.
func (d *Dokumcu) Al(ctx context.Context, v politika.Veritabani) (_ Dokum, err error) {
	if err := d.AliciHazir(); err != nil {
		return Dokum{}, err
	}
	if err := os.MkdirAll(d.Dizin, 0o700); err != nil {
		return Dokum{}, errors.New("döküm: dizin açılamadı")
	}
	if fi, err := os.Lstat(d.Dizin); err != nil || !fi.IsDir() || fi.Mode().Perm()&0o077 != 0 {
		return Dokum{}, errors.New("döküm: dizin başkalarına açık ya da dizin değil")
	}
	kap, err := d.Istemci.Kap(ctx, v.Ad)
	if err != nil {
		return Dokum{}, err
	}
	ctx, iptal := context.WithTimeout(ctx, dokumSuresi)
	defer iptal()
	son := Dokum{Zaman: d.simdi().UTC().Truncate(time.Second)}
	son.Yol = filepath.Join(d.Dizin, "db-"+v.Ad+"-oncesi-"+son.Zaman.Format("20060102T150405Z")+".dump.age")
	yarim := son.Yol + ".yarim"
	f, err := os.OpenFile(yarim, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return Dokum{}, errors.New("döküm: dosya açılamadı")
	}
	defer func() {
		_ = f.Close()
		if err != nil {
			_ = os.Remove(yarim)
			_ = os.Remove(son.Yol)
		}
	}()
	h := sha256.New()
	icindekiler := &sinirli{kalan: 8 << 20}
	if err := d.akit(ctx, kap, v.Ad, io.MultiWriter(f, h), icindekiler); err != nil {
		return Dokum{}, err
	}
	for _, t := range v.DokumTablolari {
		if !strings.Contains(icindekiler.metin(), " TABLE DATA public "+t+" ") {
			return Dokum{}, fmt.Errorf("döküm: içindekiler listesinde %s verisi yok", t)
		}
	}
	if err := errors.Join(f.Sync(), f.Close(), os.Rename(yarim, son.Yol), dizinEsle(d.Dizin)); err != nil {
		return Dokum{}, errors.New("döküm: dosya diske yazılamadı")
	}
	fi, err := os.Stat(son.Yol)
	if err != nil {
		return Dokum{}, errors.New("döküm: dosya okunamadı")
	}
	son.Boyut, son.SHA256 = fi.Size(), hex.EncodeToString(h.Sum(nil))
	if err := d.Saglam(son); err != nil {
		return Dokum{}, err
	}
	return son, nil
}

// akit üç programı aynı akışla koşar: pg_dump → age → sifreli ve pg_dump → pg_restore -l → icindekiler.
func (d *Dokumcu) akit(ctx context.Context, kap, veritabani string, sifreli io.Writer, icindekiler *sinirli) error {
	// İki okuyucu gerçek birer boruyla beslenir. pg_restore listeyi okuyunca çıkar; borusu kapanınca kalan akış ona yazılmaz.
	type okuyucu struct {
		yaz *os.File
		err chan error
	}
	baslat := func(ad string, argv []string, cikti io.Writer) (okuyucu, error) {
		oku, yaz, err := os.Pipe()
		if err != nil {
			return okuyucu{}, errors.New("döküm: boru açılamadı")
		}
		o := okuyucu{yaz, make(chan error, 1)}
		go func() {
			err := d.Istemci.komut()(ctx, argv, oku, cikti, io.Discard)
			_ = oku.Close()
			if err != nil {
				err = fmt.Errorf("döküm: %s düştü (%v)", ad, err)
			}
			o.err <- err
		}()
		return o, nil
	}
	age, err := baslat("age", []string{"age", "-R", d.Alici}, sifreli)
	if err != nil {
		return err
	}
	liste, err := baslat("pg_restore", []string{"docker", "exec", "-i", kap, "pg_restore", "-l"}, icindekiler)
	if err != nil {
		_ = age.yaz.Close()
		return errors.Join(err, <-age.err)
	}
	hata := &sinirli{kalan: 1 << 16}
	err = d.Istemci.komut()(ctx, []string{"docker", "exec", kap, "sh", "-c", pgDump, "sh", veritabani}, nil,
		io.MultiWriter(age.yaz, &birakan{liste.yaz}), hata)
	if err != nil {
		err = fmt.Errorf("döküm: pg_dump düştü (%w)", dumpHatasi(ctx, err, hata.metin()))
	}
	return errors.Join(err, age.yaz.Close(), liste.yaz.Close(), <-age.err, <-liste.err)
}

// dumpHatasi pg_dump'ın hatasını günlüğe girebilir hale getirir. pg_dump psql gibi hata kodu yazmaz, metni de ad taşır:
// bilinen nedenler tanınır, gerisinde yalnız çıkış kodu kalır.
func dumpHatasi(ctx context.Context, err error, metin string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for _, n := range []struct{ iz, neden string }{
		// --lock-wait-timeout Postgres'te süre sınırı olarak uygulanır.
		{"due to statement timeout", "tablo kilidi beklenirken süre doldu"},
		{"due to lock timeout", "tablo kilidi beklenirken süre doldu"},
		{"connection to server", "bağlanılamadı"},
		{"server version mismatch", "pg_dump sunucudan eski"},
		{"permission denied", "izin yok"},
	} {
		if strings.Contains(metin, n.iz) {
			return errors.New(n.neden)
		}
	}
	return err
}

// birakan okuyucusu gidince yazmayı bırakır; akışın öbür okuyucusu sürer. Okuyucunun başarısı kendi çıkış kodundadır.
type birakan struct{ w io.Writer }

func (b *birakan) Write(p []byte) (int, error) {
	if b.w != nil {
		if _, err := b.w.Write(p); err != nil {
			b.w = nil
		}
	}
	return len(p), nil
}

// Saglam dosyanın alındığı gibi durduğunu denetler: yalnız sahibine açık, age dosyası, boyutu ve özeti aynı.
func (d *Dokumcu) Saglam(x Dokum) error {
	fi, err := os.Lstat(x.Yol)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 || fi.Size() != x.Boyut || x.Boyut == 0 {
		return errors.New("döküm: dosya yok ya da değişmiş")
	}
	f, err := os.Open(x.Yol)
	if err != nil {
		return errors.New("döküm: dosya okunamadı")
	}
	defer f.Close()
	bas := make([]byte, len(ageBasligi))
	if _, err := io.ReadFull(f, bas); err != nil || string(bas) != ageBasligi {
		return errors.New("döküm: dosya bir age dosyasına benzemiyor")
	}
	h := sha256.New()
	h.Write(bas)
	if _, err := io.Copy(h, f); err != nil || hex.EncodeToString(h.Sum(nil)) != x.SHA256 {
		return errors.New("döküm: dosyanın özeti tutmuyor")
	}
	return nil
}

// Taze dökümün göçü başlatacak bir yazım için yeterince yeni olduğunu söyler.
func (d *Dokumcu) Taze(x Dokum) bool {
	yas := d.simdi().Sub(x.Zaman)
	return yas >= 0 && yas < DokumOmru
}

// Temizle 14 günden eski dökümleri ve bir günden eski yarım dosyaları siler; yalnız ajanın kendi dizininde, yalnız kendi
// koyduğu adlarda. Silinenlerin adlarını verir.
func (d *Dokumcu) Temizle() ([]string, error) {
	l, err := os.ReadDir(d.Dizin)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var silinen []string
	var hatalar error
	for _, e := range l {
		if !e.Type().IsRegular() || !reDokumAdi.MatchString(e.Name()) {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			hatalar = errors.Join(hatalar, err)
			continue
		}
		sinir := dokumSaklama
		if strings.HasSuffix(e.Name(), ".yarim") {
			sinir = 24 * time.Hour
		}
		if d.simdi().Sub(fi.ModTime()) < sinir {
			continue
		}
		if err := os.Remove(filepath.Join(d.Dizin, e.Name())); err != nil {
			hatalar = errors.Join(hatalar, err)
			continue
		}
		silinen = append(silinen, e.Name())
	}
	return silinen, hatalar
}

func dizinEsle(yol string) error {
	f, err := os.Open(yol)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
