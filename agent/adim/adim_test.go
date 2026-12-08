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
	k, err := g.Sahiplen(gunluk.Bilgi{ID: 1, Tur: politika.Toplu, Kosu: 1, Deneme: 1, Kip: "canli"}, nil)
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

func TestAyniBeklemeBirKezYazilir(t *testing.T) {
	_, k := kayit(t)
	s := &sahne{bekleNeden: "gece-yedegi"}
	var yeni []bool
	for i := 0; i < 3; i++ {
		err := (&Yurutucu{Kayit: k}).Yurut(context.Background(), s.adimlar())
		var b *Bekle
		if !errors.As(err, &b) {
			t.Fatal(err)
		}
		yeni = append(yeni, b.Yeni)
	}
	a, _ := k.Adimlar()
	if len(a) != 1 || !slices.Equal(yeni, []bool{true, false, false}) {
		t.Fatalf("günlük %v, yeni %v", a, yeni)
	}
}

// Önceki koşuda düşmüş yazan adım (ör. yazdı ama zaman aşımıyla hata döndü): yeniden yazmadan önce kanıta bakılır.
func TestDusmusYazanAdimOnceKanitaBakar(t *testing.T) {
	_, k := kayit(t)
	s := &sahne{uygulaHata: errors.New("zaman aşımı")}
	if err := (&Yurutucu{Kayit: k}).Yurut(context.Background(), s.adimlar()); err == nil {
		t.Fatal("hata bekleniyordu")
	}
	s.uygulaHata, s.yerinde, s.cagri = nil, true, nil // yazım aslında yerine ulaşmıştı
	if err := (&Yurutucu{Kayit: k}).Yurut(context.Background(), s.adimlar()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.cagri, []string{"uygula-kanit", "dogrula"}) {
		t.Fatalf("düşmüş yazan adım kanıtsız yeniden koştu: %v", s.cagri)
	}
}

// Gölge kipte alınmış bir kayıt, ajan canlı kipe geçip yeniden başlasa bile yazan adımını koşmaz.
func TestGolgedeAlinanKayitCanlidaYazmaz(t *testing.T) {
	g, err := gunluk.Ac(filepath.Join(t.TempDir(), "g"))
	if err != nil {
		t.Fatal(err)
	}
	k, _ := g.Sahiplen(gunluk.Bilgi{ID: 2, Tur: politika.Toplu, Kosu: 2, Deneme: 1, Kip: "golge"}, nil)
	s := &sahne{}
	if err := (&Yurutucu{Kayit: k, Golge: false}).Yurut(context.Background(), s.adimlar()); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(s.cagri, "uygula") || slices.Contains(s.cagri, "uygula-kanit") {
		t.Fatalf("gölge kaydı canlıda yazdı: %v", s.cagri)
	}
}

// "Kanıt tutmuyor" kalıcıdır: ajan yeniden sürse de adım ne kanıtla ne yeniden koşar (elle değişikliğin üstüne yazılmaz).
func TestKanitTutmuyorKalicidir(t *testing.T) {
	_, k := kayit(t)
	s := &sahne{}
	_ = (&Yurutucu{Kayit: k}).Yurut(context.Background(), s.adimlar())
	s.yerinde = false
	for i := 0; i < 2; i++ {
		s.cagri = nil
		if err := (&Yurutucu{Kayit: k}).Yurut(context.Background(), s.adimlar()); !errors.Is(err, ErrKanitTutmuyor) {
			t.Fatalf("%d. sürme: %v", i+1, err)
		}
		if slices.Contains(s.cagri, "uygula") {
			t.Fatalf("%d. sürmede yazan adım yeniden koştu: %v", i+1, s.cagri)
		}
	}
}

// Ajan arada gölge ayarıyla açılsa bile "kanıt tutmuyor" silinmez; canlıya dönünce adım yine koşmaz.
func TestKanitTutmuyorGolgeArasindaKalir(t *testing.T) {
	_, k := kayit(t)
	s := &sahne{}
	_ = (&Yurutucu{Kayit: k}).Yurut(context.Background(), s.adimlar())
	s.yerinde = false
	_ = (&Yurutucu{Kayit: k}).Yurut(context.Background(), s.adimlar())
	s.cagri = nil
	if err := (&Yurutucu{Kayit: k, Golge: true}).Yurut(context.Background(), s.adimlar()); !errors.Is(err, ErrKanitTutmuyor) {
		t.Fatalf("gölge: %v", err)
	}
	if err := (&Yurutucu{Kayit: k}).Yurut(context.Background(), s.adimlar()); !errors.Is(err, ErrKanitTutmuyor) {
		t.Fatalf("canlıya dönüş: %v", err)
	}
	if slices.Contains(s.cagri, "uygula") {
		t.Fatalf("yazan adım yeniden koştu: %v", s.cagri)
	}
}
