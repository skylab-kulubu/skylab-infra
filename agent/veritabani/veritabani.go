// Package veritabani, yayın ajanının production Postgres'ine baktığı yerdir. Sihirbazlarla aynı yol: sorgu Postgres
// kabının içindeki psql'e standart girdiden verilir ("docker exec"). Parola kabın kendi ortamında kalır; ne ajana ne komut
// satırına ne de günlüğe gelir.
//
// Her sorgu salt okur bir işlemde koşar, 60 saniyede kesilir ve kilit için en çok 5 saniye bekler. Yine de bir okuma,
// sihirbazın o an koşan göçünü bekletebilir: çağıran bu paketi yalnız ortak yayın kilidini tutarken kullanır.
package veritabani

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Komut bir programı koşar; hata çıkış kodudur (testte sahte).
type Komut func(ctx context.Context, argv []string, girdi io.Reader, cikti, hata io.Writer) error

// Istemci production Postgres'idir.
type Istemci struct {
	// Kap Postgres kabının kimliğini verir.
	Kap   func(ctx context.Context) (string, error)
	Komut Komut
}

const (
	oturum      = "-c default_transaction_read_only=on -c statement_timeout=60s -c lock_timeout=5s"
	sorguSuresi = 90 * time.Second
	enCokCikti  = 1 << 20
	// psql'in kabuğu kaptaki sh'tır: $POSTGRES_* orada açılır, veritabanının adı $1'dir.
	psql = `PGPASSWORD="$POSTGRES_PASSWORD" exec psql -X -q -At -v ON_ERROR_STOP=1 -v VERBOSITY=verbose -U "${POSTGRES_USER:-postgres}" -d "$1" -f -`
)

// uzunIslem: bundan uzun süredir açık bir işlem göçü bekletebilir. eskiKilit: göçün dokunduğu bir tabloda bundan eski bir
// işlemin kilidi varsa göç kendi 5 saniyelik kilit beklemesinde düşer. Sihirbazlardaki sınırlar.
var uzunIslem, eskiKilit = 300 * time.Second, 5 * time.Second

// oku sorguyu salt okur bir işlemde koşar ve çıktı satırlarını verir. Sorgu noktalı virgülsüz tek deyimdir.
func (i *Istemci) oku(ctx context.Context, veritabani, sorgu string) ([]string, error) {
	kap, err := i.Kap(ctx)
	if err != nil {
		return nil, err
	}
	ctx, iptal := context.WithTimeout(ctx, sorguSuresi)
	defer iptal()
	// Sorgu yorumla bitebilir: sonraki satır her durumda kendi satırında başlar.
	girdi := "BEGIN TRANSACTION READ ONLY;\n" + sorgu + "\n;\nROLLBACK;\n"
	var hata bytes.Buffer
	cikti := &sinirli{kalan: enCokCikti}
	err = i.komut()(ctx, []string{"docker", "exec", "-i", "-e", "PGOPTIONS=" + oturum, kap, "sh", "-c", psql, "sh", veritabani},
		strings.NewReader(girdi), cikti, &sinirli{Buffer: &hata, kalan: 1 << 16})
	if err != nil {
		return nil, fmt.Errorf("Postgres: %w", postgresHatasi(ctx, err, hata.String()))
	}
	metin := strings.TrimRight(cikti.metin(), "\n")
	if metin == "" {
		return nil, nil
	}
	return strings.Split(metin, "\n"), nil
}

func (i *Istemci) komut() Komut {
	if i.Komut != nil {
		return i.Komut
	}
	return kos
}

// kos programı yalnız PATH'le koşar. Docker'ın ayar dizini boş bir yere bakar: kök kullanıcınınkinde kayıt defteri girişi
// olabilir ve ajanın biriminde o dizin zaten görünmez.
func kos(ctx context.Context, argv []string, girdi io.Reader, cikti, hata io.Writer) error {
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	c.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "DOCKER_CONFIG=/nonexistent", "LC_ALL=C"}
	c.Stdin, c.Stdout, c.Stderr = girdi, cikti, hata
	// Kesilen komutun borularını tutan bir çocuk süreç beklemeyi uzatmasın.
	c.WaitDelay = 5 * time.Second
	return c.Run()
}

var reHata = regexp.MustCompile(`(?:ERROR|FATAL|PANIC):\s+([0-9A-Z]{5}): ([^\n]*)`)

// postgresHatasi psql'in hatasını günlüğe girebilir hale getirir: kod ve ilk cümle. Cümle yalnız tür, ad ya da zaman aşımı
// söyleyen sınıflarda alınır; ötekiler satırdaki veriyi taşıyabilir.
func postgresHatasi(ctx context.Context, err error, metin string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	m := reHata.FindStringSubmatch(metin)
	if m == nil {
		return fmt.Errorf("bağlanılamadı ya da kap yanıt vermedi (%v)", err)
	}
	switch m[1][:2] {
	case "25", "42", "53", "55", "57":
		if m[1] != "42601" { // sözdizimi hatası sorgunun parçasını taşır
			return fmt.Errorf("%s %.160s", m[1], strings.ToValidUTF8(m[2], "?"))
		}
	}
	return errors.New(m[1])
}

// sinirli yazılanın yalnız ilk kalan baytını tutar, gerisini yutar.
type sinirli struct {
	*bytes.Buffer
	kalan int
}

func (s *sinirli) Write(p []byte) (int, error) {
	if s.Buffer == nil {
		s.Buffer = &bytes.Buffer{}
	}
	n := min(len(p), s.kalan)
	s.kalan -= n
	s.Buffer.Write(p[:n])
	return len(p), nil
}

func (s *sinirli) metin() string {
	if s.Buffer == nil {
		return ""
	}
	return s.Buffer.String()
}

// tek sorgunun tam bir satır verdiğini denetler.
func tek(satirlar []string, err error) (string, error) {
	if err != nil {
		return "", err
	}
	if len(satirlar) != 1 {
		return "", fmt.Errorf("Postgres: bir satır beklenirken %d satır geldi", len(satirlar))
	}
	return satirlar[0], nil
}

func sayilar(satir string, n int) ([]int64, error) {
	p := strings.Split(satir, "|")
	if len(p) != n {
		return nil, errors.New("Postgres: beklenmeyen yanıt")
	}
	l := make([]int64, n)
	for j, x := range p {
		var err error
		if l[j], err = strconv.ParseInt(x, 10, 64); err != nil {
			return nil, errors.New("Postgres: beklenmeyen yanıt")
		}
	}
	return l, nil
}

func dize(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func dizeler(l []string) string {
	t := make([]string, len(l))
	for j, x := range l {
		t[j] = dize(x)
	}
	return "ARRAY[" + strings.Join(t, ", ") + "]::text[]"
}

func saniye(d time.Duration) string { return fmt.Sprintf("interval '%d seconds'", int(d.Seconds())) }
