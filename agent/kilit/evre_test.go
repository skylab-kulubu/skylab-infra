package kilit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
	"time"
)

type sahteSaat struct{ t time.Time }

func (s *sahteSaat) simdi() time.Time { return s.t }
func (s *sahteSaat) uyu(_ context.Context, d time.Duration) error {
	s.t = s.t.Add(d)
	return nil
}

func evreKur(t *testing.T) (string, string, Kapilar, *sahteSaat, *[]string) {
	t.Helper()
	d := t.TempDir()
	pl := filepath.Join(d, "locks")
	_ = os.WriteFile(pl, nil, 0o600)
	saat := &sahteSaat{t: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)}
	var bildirim []string
	return filepath.Join(d, "skylab-yayin.lock"), filepath.Join(d, "skylab-yayin.sahip"),
		Kapilar{Birimler: sahteBirimler{}, ProcLocks: pl, RotatorKilidi: filepath.Join(d, "yok.lock")}, saat, &bildirim
}

// Kabul: kilit tutuluyken ikinci iş bekler ve 60 dakika sonunda hiçbir şey yazmadan biter.
func TestEvreKilitTutuluyken60DakikaBekler(t *testing.T) {
	kl, sahip, k, saat, bildirim := evreKur(t)
	tutan, err := Dene(kl)
	if err != nil {
		t.Fatal(err)
	}
	defer tutan.Birak()
	b := VarsayilanBekleme()
	b.Saat, b.Uyu, b.Bildir = saat.simdi, saat.uyu, func(n string) { *bildirim = append(*bildirim, n) }
	yazdi := false
	bas := saat.t
	err = Evre(context.Background(), kl, sahip, k, b, "production/9001 skymail-frontend", func(context.Context) error { yazdi = true; return nil })
	if !errors.Is(err, ErrBosalmadi) || yazdi {
		t.Fatalf("hata %v, yazdı %v", err, yazdi)
	}
	if got := saat.t.Sub(bas); got != 60*time.Minute {
		t.Fatalf("bekleme süresi %v", got)
	}
	if !slices.Equal(*bildirim, []string{"ortak kilit bekleniyor"}) {
		t.Fatalf("bildirimler %v", *bildirim)
	}
	if _, err := os.Stat(sahip); err == nil {
		t.Fatal("kilit alınmadan sahip satırı yazıldı")
	}
}

func TestEvreKilidiAlirSahipYazarBirakir(t *testing.T) {
	kl, sahip, k, saat, _ := evreKur(t)
	b := VarsayilanBekleme()
	b.Saat, b.Uyu = saat.simdi, saat.uyu
	err := Evre(context.Background(), kl, sahip, k, b, "production/9001 skymail-frontend;\n\x60x\x60", func(context.Context) error {
		// İş koşarken kilit tutuluyor.
		if _, err := Dene(kl); !errors.Is(err, ErrTutuluyor) {
			t.Errorf("iş sırasında kilit boş: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if k2, err := Dene(kl); err != nil {
		t.Fatalf("iş bitince kilit bırakılmadı: %v", err)
	} else {
		_ = k2.Birak()
	}
	satir, _ := os.ReadFile(sahip)
	re := regexp.MustCompile(`^ajan\|[A-Za-z0-9._:@/+ -]{1,120}\|[0-9]+\|[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z\n$`)
	if !re.Match(satir) {
		t.Fatalf("sahip satırı biçimsiz: %q", satir)
	}
	fi, _ := os.Stat(sahip)
	if fi.Mode().Perm() != 0o644 {
		t.Fatalf("sahip dosyası %v", fi.Mode().Perm())
	}
}

// Kabul: çakışma kapısı bekletir; kilit alındıktan sonra sihirbaz birimi etkinse kilit bırakılır ve beklenir.
func TestEvreSihirbazBirimiBitinceYazar(t *testing.T) {
	kl, sahip, k, saat, bildirim := evreKur(t)
	sayac := 0
	k.Birimler = birimFn(func() []Birim {
		sayac++
		if sayac <= 2 {
			return []Birim{{Ad: "skylab-toplu-x-ozet.service", Aciklama: "SKY LAB skylab-toplu-x: ozet", Gecici: true}}
		}
		return nil
	})
	b := VarsayilanBekleme()
	b.Saat, b.Uyu, b.Bildir = saat.simdi, saat.uyu, func(n string) {
		*bildirim = append(*bildirim, n)
		// Beklerken kilit tutulmuyor (sihirbaz SONRA demesin).
		if k2, err := Dene(kl); err != nil {
			t.Errorf("beklerken kilit tutuluyor: %v", err)
		} else {
			_ = k2.Birak()
		}
	}
	yazdi := 0
	if err := Evre(context.Background(), kl, sahip, k, b, "x", func(context.Context) error { yazdi++; return nil }); err != nil {
		t.Fatal(err)
	}
	if yazdi != 1 || sayac != 3 || len(*bildirim) != 1 || (*bildirim)[0] != "çakışan iş bekleniyor: sihirbaz-birimi" {
		t.Fatalf("yazdı %d, denetim %d, bildirim %v", yazdi, sayac, *bildirim)
	}
}

type birimFn func() []Birim

func (f birimFn) Etkin(context.Context) ([]Birim, error) { return f(), nil }

func TestEvreSahipSatiriYazilamazsaIsSurer(t *testing.T) {
	kl, _, k, saat, bildirim := evreKur(t)
	b := VarsayilanBekleme()
	b.Saat, b.Uyu, b.Bildir = saat.simdi, saat.uyu, func(n string) { *bildirim = append(*bildirim, n) }
	yazdi := false
	err := Evre(context.Background(), kl, filepath.Join(t.TempDir(), "yok", "sahip"), k, b, "x", func(context.Context) error { yazdi = true; return nil })
	if err != nil || !yazdi || !slices.Equal(*bildirim, []string{"sahip satırı yazılamadı"}) {
		t.Fatalf("%v %v %v", err, yazdi, *bildirim)
	}
}

func TestAjanAdi(t *testing.T) {
	if a := sahipAdi(AjanAdi("production", 9001, "skymail-frontend")); a != "production/9001 skymail-frontend" {
		t.Fatal(a)
	}
}
