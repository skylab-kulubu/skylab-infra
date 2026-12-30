package veritabani

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

const (
	alici = "age1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq"
	liste = "; başlık\n12; 0 1 TABLE DATA public schema_migrations sahip\n13; 0 2 TABLE DATA public mail_queue sahip\n"
)

var urun = politika.Veritabani{Ad: "skynotify", DokumTablolari: []string{"schema_migrations", "mail_queue"}}

// sahteDokum pg_dump, age ve pg_restore'un yerine geçer. Her programın çıkışı ayrı bozulabilir.
type sahteDokum struct {
	dump, age, restore error
	bas, liste         string
	argv               [][]string
}

func (s *sahteDokum) dokumcu(t *testing.T) *Dokumcu {
	t.Helper()
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "alici"), []byte("# gece yedeği\n"+alici+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ham := bytes.Repeat([]byte("PGDMP satır\n"), 50_000) // borunun tamponundan büyük
	return &Dokumcu{
		Dizin: filepath.Join(d, "dokum"), Alici: filepath.Join(d, "alici"),
		Saat: func() time.Time { return time.Date(2026, 12, 28, 10, 0, 5, 0, time.UTC) },
		Istemci: &Istemci{
			Kap: func(context.Context, string) (string, error) { return "kap-1", nil },
			Komut: func(_ context.Context, argv []string, girdi io.Reader, cikti, hata io.Writer) error {
				switch {
				case argv[0] == "age":
					n, _ := io.Copy(io.Discard, girdi)
					fmt.Fprintf(cikti, "%s\n%d", s.bas, n)
					return s.age
				case slices.Contains(argv, "pg_restore"):
					_, _ = io.ReadFull(girdi, make([]byte, 100)) // listeyi okuyunca çıkar
					fmt.Fprint(cikti, s.liste)
					return s.restore
				}
				s.argv = append(s.argv, argv)
				if _, err := cikti.Write(ham); err != nil {
					return err
				}
				fmt.Fprint(hata, "pg_dump: error: gizli")
				return s.dump
			},
		},
	}
}

func TestDokum(t *testing.T) {
	s := &sahteDokum{bas: ageBasligi, liste: liste}
	d := s.dokumcu(t)
	x, err := d.Al(t.Context(), urun)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(x.Yol) != "db-skynotify-oncesi-20261228T100005Z.dump.age" || !reDokumAdi.MatchString(filepath.Base(x.Yol)) || len(x.SHA256) != 64 {
		t.Fatalf("%+v", x)
	}
	// Döküm borunun iki okuyucusundan biri erken çıksa da eksiksizdir.
	b, _ := os.ReadFile(x.Yol)
	if string(b) != fmt.Sprintf("%s\n%d", ageBasligi, 50_000*len("PGDMP satır\n")) || int64(len(b)) != x.Boyut {
		t.Fatalf("dosya %q", b)
	}
	if fi, _ := os.Stat(x.Yol); fi.Mode().Perm() != 0o600 {
		t.Fatalf("kip %v", fi.Mode())
	}
	if fi, _ := os.Stat(d.Dizin); fi.Mode().Perm() != 0o700 {
		t.Fatalf("dizin kipi %v", fi.Mode())
	}
	if komut := strings.Join(s.argv[0], " "); !strings.Contains(komut, "pg_dump -Fc --lock-wait-timeout=5min") || !strings.Contains(komut, `PGPASSWORD="$POSTGRES_PASSWORD"`) {
		t.Fatal(komut)
	}
	if err := d.Saglam(x); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(x.Yol, append(b[:len(b)-1], 'x'), 0o600); err != nil {
		t.Fatal(err)
	}
	if d.Saglam(x) == nil {
		t.Fatal("değişen dosya sağlam sayıldı")
	}
}

func TestDokumTutmazsaDosyaKalmaz(t *testing.T) {
	dustu := errors.New("exit status 1")
	for ad, s := range map[string]*sahteDokum{
		"pg_dump düştü":     {bas: ageBasligi, liste: liste, dump: dustu},
		"age düştü":         {bas: ageBasligi, liste: liste, age: dustu},
		"pg_restore düştü":  {bas: ageBasligi, liste: liste, restore: dustu},
		"tablo verisi yok":  {bas: ageBasligi, liste: strings.Replace(liste, "public mail_queue ", "public mail_queue_eski ", 1)},
		"liste boş":         {bas: ageBasligi},
		"age çıktısı değil": {bas: "PGDMP düz metin dosya", liste: liste},
	} {
		d := s.dokumcu(t)
		x, err := d.Al(t.Context(), urun)
		if err == nil {
			t.Errorf("%s: kabul edildi", ad)
			continue
		}
		if strings.Contains(err.Error(), "gizli") {
			t.Errorf("%s: hata metni süzülmedi: %v", ad, err)
		}
		if l, _ := os.ReadDir(d.Dizin); len(l) != 0 || x != (Dokum{}) {
			t.Errorf("%s: geride dosya kaldı (%d) %+v", ad, len(l), x)
		}
	}
}

func TestDumpHatasi(t *testing.T) {
	cikis := errors.New("exit status 1")
	for metin, bek := range map[string]string{
		"pg_dump: error: query failed: ERROR:  canceling statement due to statement timeout\npg_dump: detail: Query was: LOCK TABLE public.gizli": "tablo kilidi beklenirken süre doldu",
		"pg_dump: error: connection to server on socket \"/x\" failed: FATAL:  gizli":                                                             "bağlanılamadı",
		"pg_dump: error: gizli": "exit status 1",
	} {
		if err := dumpHatasi(t.Context(), cikis, metin); err.Error() != bek {
			t.Errorf("%q: %v", metin, err)
		}
	}
	ctx, iptal := context.WithCancel(t.Context())
	iptal()
	if err := dumpHatasi(ctx, cikis, "permission denied"); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}

func TestAlici(t *testing.T) {
	for ad, d := range map[string]struct {
		metin string
		gecer bool
	}{
		"tek anahtar":         {alici + "\n", true},
		"yorumlu":             {"# yedek\n\n" + alici, true},
		"özel anahtar":        {alici + "\n# AGE-SECRET-KEY-1X\n", false},
		"iki anahtar":         {alici + "\n" + alici + "\n", false},
		"boş":                 {"", false},
		"tanınmayan satır":    {alici + "\nssh-ed25519 AAAA\n", false},
		"sonunda boşluk olan": {alici + " \n", false},
	} {
		yol := filepath.Join(t.TempDir(), "alici")
		if err := os.WriteFile(yol, []byte(d.metin), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := (&Dokumcu{Alici: yol}).AliciHazir(); (err == nil) != d.gecer {
			t.Errorf("%s: %v", ad, err)
		}
	}
	if (&Dokumcu{Alici: filepath.Join(t.TempDir(), "yok")}).AliciHazir() == nil {
		t.Error("olmayan dosya kabul edildi")
	}
}

func TestDokumTazeligi(t *testing.T) {
	d := (&sahteDokum{}).dokumcu(t)
	for yas, taze := range map[time.Duration]bool{0: true, 59 * time.Minute: true, time.Hour: false, -time.Minute: false} {
		if d.Taze(Dokum{Zaman: d.Saat().Add(-yas)}) != taze {
			t.Errorf("%s", yas)
		}
	}
}

func TestDokumTemizligi(t *testing.T) {
	d := (&sahteDokum{}).dokumcu(t)
	if l, err := d.Temizle(); l != nil || err != nil {
		t.Fatal("dizin yokken", l, err)
	}
	gun := 24 * time.Hour
	dosyalar := map[string]time.Duration{
		"db-skynotify-oncesi-20261201T000000Z.dump.age":       15 * gun,
		"db-skynotify-oncesi-20261220T000000Z.dump.age":       13 * gun,
		"db-skynotify-oncesi-20261226T000000Z.dump.age.yarim": 2 * gun,
		"db-skynotify-oncesi-20261228T000000Z.dump.age.yarim": time.Hour,
		"baska.dump.age": 90 * gun,
	}
	if err := os.MkdirAll(d.Dizin, 0o700); err != nil {
		t.Fatal(err)
	}
	for ad, yas := range dosyalar {
		yol := filepath.Join(d.Dizin, ad)
		if err := errors.Join(os.WriteFile(yol, nil, 0o600), os.Chtimes(yol, d.Saat(), d.Saat().Add(-yas))); err != nil {
			t.Fatal(err)
		}
	}
	silinen, err := d.Temizle()
	slices.Sort(silinen)
	if err != nil || !slices.Equal(silinen, []string{"db-skynotify-oncesi-20261201T000000Z.dump.age", "db-skynotify-oncesi-20261226T000000Z.dump.age.yarim"}) {
		t.Fatal(silinen, err)
	}
}
