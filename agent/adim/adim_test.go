package adim

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

// sahne: üç adım (salt okur denetim, sunucuya yazan uygulama, salt okur doğrulama); her çağrı kaydedilir.
type sahne struct {
	cagri      []string
	yerinde    bool
	bekleNeden string
	uygulaHata error
}

func (s *sahne) adimlar() []Adim {
	return []Adim{
		{Ad: "hazirlik", Kos: func(context.Context) (string, error) {
			s.cagri = append(s.cagri, "hazirlik")
			if s.bekleNeden != "" {
				return "", &Bekle{Neden: s.bekleNeden}
			}
			return "hazırlık tamam", nil
		}},
		{Ad: "uygula", Yazar: true,
			Kos: func(context.Context) (string, error) {
				s.cagri = append(s.cagri, "uygula")
				if s.uygulaHata != nil {
					return "", s.uygulaHata
				}
				s.yerinde = true
				return "imaj alanı yazıldı", nil
			},
			Kanit: func(context.Context) (bool, error) { s.cagri = append(s.cagri, "uygula-kanit"); return s.yerinde, nil }},
		{Ad: "dogrula", Kos: func(context.Context) (string, error) { s.cagri = append(s.cagri, "dogrula"); return "", nil }},
	}
}

func kayit(t *testing.T) (*gunluk.Gunluk, *gunluk.Kayit) {
	t.Helper()
	g, err := gunluk.Ac(filepath.Join(t.TempDir(), "g"))
	if err != nil {
		t.Fatal(err)
	}
	k, err := g.Sahiplen(gunluk.Bilgi{ID: 1, Tur: politika.Toplu, Kosu: 1, Deneme: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return g, k
}

// Kabul: günlükten sürme.
func TestGunluktenSurme(t *testing.T) {
	_, k := kayit(t)
	s := &sahne{}
	if err := (&Yurutucu{Kayit: k}).Yurut(context.Background(), s.adimlar()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.cagri, []string{"hazirlik", "uygula", "dogrula"}) {
		t.Fatalf("ilk koşu %v", s.cagri)
	}
	// Ajan yeniden başladı: salt okur adımlar koşmaz, yazan adım yalnız ucuz kanıtla geçer.
	s.cagri = nil
	if err := (&Yurutucu{Kayit: k}).Yurut(context.Background(), s.adimlar()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.cagri, []string{"uygula-kanit"}) {
		t.Fatalf("sürme %v", s.cagri)
	}
	// Açık istekle pahalı denetimler yeniden koşar; yazan adım yine yalnız kanıtla.
	s.cagri = nil
	if err := (&Yurutucu{Kayit: k, YenidenDenetle: true}).Yurut(context.Background(), s.adimlar()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.cagri, []string{"hazirlik", "uygula-kanit", "dogrula"}) {
		t.Fatalf("yeniden denetle %v", s.cagri)
	}
	// Arada biri yazılanı değiştirdi: kanıt tutmaz, ajan durur, sonraki adım koşmaz.
	s.cagri, s.yerinde = nil, false
	if err := (&Yurutucu{Kayit: k}).Yurut(context.Background(), s.adimlar()); !errors.Is(err, ErrKanitTutmuyor) {
		t.Fatalf("kanıt tutmuyor: %v", err)
	}
	if slices.Contains(s.cagri, "uygula") || slices.Contains(s.cagri, "dogrula") {
		t.Fatalf("kanıt tutmazken koştu: %v", s.cagri)
	}
}

func TestYaridaKalanYazim(t *testing.T) {
	// Ajan yazan adımın ortasında öldü: günlükte "basladi" var, "gecti" yok.
	for _, yerinde := range []bool{true, false} {
		_, k := kayit(t)
		_ = k.AdimYaz("hazirlik", gunluk.SonucGecti, "")
		_ = k.AdimYaz("uygula", gunluk.SonucBasladi, "")
		s := &sahne{yerinde: yerinde}
		if err := (&Yurutucu{Kayit: k}).Yurut(context.Background(), s.adimlar()); err != nil {
			t.Fatal(err)
		}
		bek := []string{"uygula-kanit", "dogrula"}
		if !yerinde {
			bek = []string{"uygula-kanit", "uygula", "dogrula"}
		}
		if !slices.Equal(s.cagri, bek) {
			t.Fatalf("yerinde=%v: %v", yerinde, s.cagri)
		}
	}
}

func TestBekle(t *testing.T) {
	_, k := kayit(t)
	s := &sahne{bekleNeden: "gece-yedegi"}
	err := (&Yurutucu{Kayit: k}).Yurut(context.Background(), s.adimlar())
	var b *Bekle
	if !errors.As(err, &b) || b.Neden != "gece-yedegi" {
		t.Fatalf("%v", err)
	}
	if son, _, _ := k.SonAdim("hazirlik"); son.Sonuc != gunluk.SonucBekle {
		t.Fatalf("%+v", son)
	}
	s.bekleNeden, s.cagri = "", nil
	if err := (&Yurutucu{Kayit: k}).Yurut(context.Background(), s.adimlar()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.cagri, []string{"hazirlik", "uygula", "dogrula"}) {
		t.Fatalf("beklemeden sonra %v", s.cagri)
	}
}

// Kurtarma sihirbazı işi elle bitirdiyse ajan hiçbir adım koşmaz.
func TestElleKurtarildi(t *testing.T) {
	g, k := kayit(t)
	_ = k.AdimYaz("hazirlik", gunluk.SonucGecti, "")
	_ = k.AdimYaz("uygula", gunluk.SonucBasladi, "")
	if err := os.WriteFile(filepath.Join(g.Kok, "1", "elle-kurtarildi"), []byte("geri-donuldu\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &sahne{}
	err := (&Yurutucu{Kayit: k}).Yurut(context.Background(), s.adimlar())
	var e *ElleKurtarildi
	if !errors.As(err, &e) || e.Sonuc != gunluk.KurtarmaGeriDonuldu {
		t.Fatalf("%v", err)
	}
	if len(s.cagri) != 0 {
		t.Fatalf("işaret varken adım koştu: %v", s.cagri)
	}
}

// Kabul: gölge kipte yazım çağrısı sayısı 0.
func TestGolgeKipteYazanAdimKosmaz(t *testing.T) {
	_, k := kayit(t)
	s := &sahne{}
	for i := 0; i < 2; i++ {
		if err := (&Yurutucu{Kayit: k, Golge: true}).Yurut(context.Background(), s.adimlar()); err != nil {
			t.Fatal(err)
		}
	}
	if slices.Contains(s.cagri, "uygula") || slices.Contains(s.cagri, "uygula-kanit") {
		t.Fatalf("gölge kipte yazan adım koştu: %v", s.cagri)
	}
	if son, _, _ := k.SonAdim("uygula"); son.Sonuc != gunluk.SonucAtlandi {
		t.Fatalf("%+v", son)
	}
}

func TestKanitsizYazanAdimReddedilir(t *testing.T) {
	_, k := kayit(t)
	err := (&Yurutucu{Kayit: k}).Yurut(context.Background(), []Adim{{Ad: "x", Yazar: true, Kos: func(context.Context) (string, error) { return "", nil }}})
	if err == nil {
		t.Fatal("kanıtsız yazan adım kabul edildi")
	}
}
