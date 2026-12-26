package imaj

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/toplu/kapi"
	"github.com/skylab-kulubu/skylab-infra/toplu/urun"
)

var (
	urunu, _    = urun.Bul("skymail-frontend")
	kaynak      = strings.Repeat("a", 40)
	production  = strings.Repeat("b", 40)
	hedef       = "sha256:" + strings.Repeat("c", 64)
	onceki      = "sha256:" + strings.Repeat("d", 64)
	okumaHatasi = errors.New("yanıtta özel bilgi var")
)

type sahte struct {
	kosular                []Kosu
	ozetler                map[string]string
	kosuHatasi, imzaHatasi error
	saglik                 int
	kosan                  string // Sandbox sayfasındaki derleme.
	kanitlar               []string
}

func ornek() *sahte {
	return &sahte{
		kosular: []Kosu{
			{ID: 12, Numara: 4, Deneme: 1, Ad: "Checks", Yol: ".github/workflows/checks.yml",
				Olay: "push", Dal: "main", SHA: kaynak, Durum: "completed", Sonuc: "success",
				Isler: []Is{{Ad: "checks", Sonuc: "success"}}},
			{ID: 14, Numara: 8, Deneme: 1, Ad: "GHCR", Yol: ".github/workflows/ghcr.yml",
				Olay: "push", Dal: "main", SHA: kaynak, Durum: "completed", Sonuc: "success",
				Isler: []Is{{Ad: "imaj / kanit", Sonuc: "success"}, {Ad: "imaj / sandbox", Sonuc: "success"}}},
		},
		ozetler: map[string]string{"sha-aaaaaaa": hedef, "production": onceki},
		saglik:  200,
		kosan:   kaynak,
	}
}

func (s *sahte) Kosular(_ context.Context, sha string) ([]Kosu, error) {
	if sha != kaynak && sha != production {
		return nil, okumaHatasi
	}
	return s.kosular, s.kosuHatasi
}

func (s *sahte) Ozet(_ context.Context, imaj, etiket string) (string, error) {
	ozet, varMi := s.ozetler[etiket]
	if !varMi || imaj != "ghcr.io/skylab-kulubu/skymail-frontend" {
		return "", okumaHatasi
	}
	return ozet, nil
}

func (s *sahte) Dogrula(_ context.Context, sha, ozet string) error {
	s.kanitlar = append(s.kanitlar, sha+" "+ozet)
	return s.imzaHatasi
}

func (s *sahte) Saglik(_ context.Context, adres string) (int, error) {
	if adres != "https://sandbox-mail.yildizskylab.com/api/health" {
		return 0, okumaHatasi
	}
	return s.saglik, nil
}

func (s *sahte) Derleme(_ context.Context, adres string) (string, error) {
	if adres != "https://sandbox-mail.yildizskylab.com/login" || s.kosan == "hata" {
		return "", okumaHatasi
	}
	return s.kosan, nil
}

// Sandbox kaynağı ya da main'e ondan sonra giren bir commit'i çalıştırıyor olmalı.
func TestSandboxKaynagiCalistiriyor(t *testing.T) {
	yeni, dahaYeni := strings.Repeat("e", 40), strings.Repeat("f", 40)
	for _, kosan := range []string{kaynak, yeni, dahaYeni} {
		s := ornek()
		s.kosan = kosan
		if _, err := Denetle(t.Context(), s, urunu, kaynak, false, dahaYeni, yeni); err != nil {
			t.Fatalf("%.7s: %v", kosan, err)
		}
	}
	s := ornek()
	s.kosan = strings.Repeat("9", 40)
	if _, err := Denetle(t.Context(), s, urunu, kaynak, false, dahaYeni, yeni); kapi.Bul(err) != kapi.Sandbox {
		t.Fatalf("eski sandbox kabul edildi: %v", err)
	}
}

// Geri almada sandbox'ın şu anki hali yayını durdurmaz, yalnız bildirilir. Kaynağın kendi kanıtları yine aranır.
func TestGeriAlmadaSandboxBilgi(t *testing.T) {
	const saglik, eski = "sağlık denetimi geçmedi", "kaynağı ya da main'de ondan sonrasını çalıştırmıyor"
	for ad, d := range map[string]struct {
		boz   func(*sahte)
		sorun string
	}{
		"sağlıklı":           {func(*sahte) {}, ""},
		"sağlık 503":         {func(s *sahte) { s.saglik = 503 }, saglik},
		"eski kopya":         {func(s *sahte) { s.kosan = strings.Repeat("9", 40) }, eski},
		"sayfa açılmıyor":    {func(s *sahte) { s.kosan = "hata" }, eski},
		"sağlık da sayfa da": {func(s *sahte) { s.saglik, s.kosan = 503, "hata" }, saglik},
	} {
		s := ornek()
		d.boz(s)
		if got, err := Denetle(t.Context(), s, urunu, kaynak, true); err != nil || got != (Sonuc{HedefOzet: hedef, OncekiOzet: onceki, SandboxSorunu: d.sorun}) {
			t.Errorf("%s: %v %v", ad, got, err)
		}
	}
	for ad, boz := range map[string]func(*sahte){
		"kaynağın sandbox işi": func(s *sahte) { s.kosular[1].Isler[1].Sonuc = "failure" },
		"imza":                 func(s *sahte) { s.imzaHatasi = okumaHatasi },
	} {
		s := ornek()
		boz(s)
		if _, err := Denetle(t.Context(), s, urunu, kaynak, true); err == nil {
			t.Errorf("%s: geri alma geçti", ad)
		}
	}
}

func TestKaynakVeTerfiOncesi(t *testing.T) {
	s := ornek()
	got, err := Denetle(t.Context(), s, urunu, kaynak, false)
	if err != nil || got != (Sonuc{HedefOzet: hedef, OncekiOzet: onceki}) {
		t.Fatalf("plan özeti %v, hata %v", got, err)
	}
	if err := TerfiOncesi(t.Context(), s, urunu, kaynak, hedef); err != nil {
		t.Fatal(err)
	}
	if len(s.kanitlar) != 2 || s.kanitlar[0] != kaynak+" "+hedef || s.kanitlar[1] != s.kanitlar[0] {
		t.Fatalf("aynı kaynak ve özet tekrar doğrulanmadı: %v", s.kanitlar)
	}
	s.imzaHatasi = okumaHatasi
	if err := TerfiOncesi(t.Context(), s, urunu, kaynak, hedef); err == nil || strings.Contains(err.Error(), okumaHatasi.Error()) {
		t.Fatalf("ikinci doğrulama hatası: %v", err)
	}
	s.imzaHatasi = nil
	s.ozetler["sha-aaaaaaa"] = onceki
	if err := TerfiOncesi(t.Context(), s, urunu, kaynak, hedef); err == nil {
		t.Fatal("etiket değişti")
	}
}

// Göçlü üründe kaynağın göç denetimi koşusu da yeşil olmalı. Geri alma göç uygulamaz, o koşuyu aramaz.
func TestGocDenetimiKosusu(t *testing.T) {
	u := urunu
	u.Goc, u.SandboxSayfa = &urun.Goc{Is: "goc / denetim"}, ""
	goc := Kosu{ID: 15, Numara: 3, Deneme: 1, Ad: "Migrations", Yol: ".github/workflows/goc.yml", Olay: "push", Dal: "main",
		SHA: kaynak, Durum: "completed", Sonuc: "success", Isler: []Is{{Ad: "goc / denetim", Sonuc: "success"}, {Ad: "sira", Sonuc: "skipped"}}}
	s := ornek()
	s.kosan = "hata" // Derleme sayfası olmayan üründe okunmaz.
	s.kosular = append(s.kosular, goc)
	if got, err := Denetle(t.Context(), s, u, kaynak, false); err != nil || got.GocKosusu != 15 || got.SandboxSorunu != "" {
		t.Fatalf("%+v %v", got, err)
	}
	for ad, boz := range map[string]func(*Kosu){
		"yok":             func(k *Kosu) { k.Ad = "Başka" },
		"başka akış":      func(k *Kosu) { k.Yol = ".github/workflows/baska.yml" },
		"sürüyor":         func(k *Kosu) { k.Durum, k.Sonuc = "in_progress", "" },
		"kırmızı":         func(k *Kosu) { k.Sonuc = "failure" },
		"denetim atlandı": func(k *Kosu) { k.Isler = []Is{{Ad: "goc / denetim", Sonuc: "skipped"}} },
	} {
		k := goc
		boz(&k)
		s.kosular[2] = k
		if _, err := Denetle(t.Context(), s, u, kaynak, false); kapi.Bul(err) != kapi.Goc {
			t.Errorf("%s: kapı %q, %v", ad, kapi.Adi(err), err)
		}
		if got, err := Denetle(t.Context(), s, u, kaynak, true); err != nil || got.GocKosusu != 0 {
			t.Errorf("%s: geri alma %+v %v", ad, got, err)
		}
	}
}

func TestGecersizKimlik(t *testing.T) {
	for _, sha := range []string{"", kaynak[:7], strings.Repeat("0", 40), strings.ToUpper(kaynak)} {
		s := ornek()
		if _, err := Denetle(t.Context(), s, urunu, sha, false); err == nil || errors.Is(err, ErrCI) {
			t.Fatal("geçersiz kaynak SHA kabul edildi")
		}
		if err := TerfiOncesi(t.Context(), s, urunu, sha, hedef); err == nil {
			t.Fatal("geçersiz kaynakla doğrulama yapıldı")
		}
		if err := Terfi(t.Context(), s, urunu, kaynak, sha, hedef); err == nil || errors.Is(err, ErrKosuYok) {
			t.Fatal("geçersiz production SHA için koşu arandı")
		}
	}
	if err := TerfiOncesi(t.Context(), ornek(), urunu, kaynak, "sha256:kisa"); err == nil {
		t.Fatal("eksik özet kabul edildi")
	}
}

func TestKaynakReddedilir(t *testing.T) {
	for _, tt := range []struct {
		ad       string
		ci       bool
		degistir func(*sahte)
	}{
		{"koşu yok", true, func(s *sahte) { s.kosular = s.kosular[:1] }},
		{"son deneme kırmızı", true, func(s *sahte) {
			k := s.kosular[0]
			k.Deneme++
			k.Sonuc = "failure"
			s.kosular = append([]Kosu{k}, s.kosular...)
		}},
		{"yeni koşu sürüyor", true, func(s *sahte) {
			k := s.kosular[1]
			k.ID++
			k.Numara++
			k.Durum = "in_progress"
			k.Sonuc = ""
			s.kosular = append(s.kosular, k)
		}},
		{"yanlış SHA", false, func(s *sahte) { s.kosular[0].SHA = kaynak[:7] + production[7:] }},
		{"koşu kimliği yok", false, func(s *sahte) { s.kosular[0].ID = 0 }},
		{"koşu sonucu yok", false, func(s *sahte) { s.kosular[0].Sonuc = "" }},
		{"bilinmeyen durum", false, func(s *sahte) { s.kosular[0].Durum, s.kosular[0].Sonuc = "bozuk", "" }},
		{"bilinmeyen sonuç", false, func(s *sahte) { s.kosular[0].Sonuc = "bozuk" }},
		{"çelişkili durum", false, func(s *sahte) { s.kosular[1].Durum = "pending" }},
		{"çift koşu", false, func(s *sahte) { s.kosular = append(s.kosular, s.kosular[0]) }},
		{"aynı adlı başka iş akışı", false, func(s *sahte) { s.kosular[1].Yol = ".github/workflows/farkli.yml" }},
		{"PR", false, func(s *sahte) { s.kosular[0].Olay = "pull_request" }},
		{"yanlış dal", false, func(s *sahte) { s.kosular[1].Dal = "production" }},
		{"yanlış iş", false, func(s *sahte) { s.kosular[0].Isler[0].Ad = "checks taklidi" }},
		{"checks atlandı", false, func(s *sahte) { s.kosular[0].Isler[0].Sonuc = "skipped" }},
		{"kanıt eksik", false, func(s *sahte) { s.kosular[1].Isler = s.kosular[1].Isler[1:] }},
		{"sandbox işi başarısız", false, func(s *sahte) { s.kosular[1].Isler[1].Sonuc = "failure" }},
		{"çift iş", false, func(s *sahte) { s.kosular[0].Isler = append(s.kosular[0].Isler, s.kosular[0].Isler[0]) }},
		{"başarısız okuma", false, func(s *sahte) { s.kosuHatasi = okumaHatasi }},
		{"imza yok", false, func(s *sahte) { s.imzaHatasi = okumaHatasi }},
		{"sağlık yönlendirme", false, func(s *sahte) { s.saglik = 302 }},
		{"sağlık başarısız", false, func(s *sahte) { s.saglik = 503 }},
		{"sandbox eski kopyada", false, func(s *sahte) { s.kosan = strings.Repeat("9", 40) }},
		{"sandbox kısa SHA", false, func(s *sahte) { s.kosan = kaynak[:7] }},
		{"sandbox işareti yok", false, func(s *sahte) { s.kosan = "" }},
		{"sandbox sayfası açılmıyor", false, func(s *sahte) { s.kosan = "hata" }},
		{"aday özeti eksik", false, func(s *sahte) { delete(s.ozetler, "sha-aaaaaaa") }},
		{"production özeti bozuk", false, func(s *sahte) { s.ozetler["production"] = "sha256:bozuk" }},
	} {
		t.Run(tt.ad, func(t *testing.T) {
			s := ornek()
			tt.degistir(s)
			got, err := Denetle(t.Context(), s, urunu, kaynak, false)
			if err == nil || got != (Sonuc{}) || errors.Is(err, ErrCI) != tt.ci || strings.Contains(err.Error(), okumaHatasi.Error()) {
				t.Fatalf("sonuç %v, hata %v", got, err)
			}
		})
	}
}

func terfiOrnegi() *sahte {
	s := ornek()
	k := s.kosular[1]
	k.SHA, k.Dal = production, "production"
	k.Isler = []Is{
		{Ad: "imaj / derle", Sonuc: "skipped"},
		{Ad: "imaj / terfi", Sonuc: "success", Adimlar: []Adim{
			{Ad: "Test edilmiş imajın kanıtını doğrula (attestation)", Sonuc: "success"},
			{Ad: "Test edilmiş imajı terfi ettir (yeniden derleme yok)", Sonuc: "success"},
		}},
	}
	s.kosular = []Kosu{k}
	s.ozetler["production"] = hedef
	return s
}

func TestTerfi(t *testing.T) {
	denetle := func(s *sahte) error { return Terfi(t.Context(), s, urunu, kaynak, production, hedef) }
	if err := denetle(terfiOrnegi()); err != nil {
		t.Fatal(err)
	}
	s := terfiOrnegi()
	s.kosular = nil
	if err := denetle(s); !errors.Is(err, ErrKosuYok) {
		t.Fatalf("koşu yok: %v", err)
	}
	// Bitmemiş ya da o an okunamayan terfi beklenir, yanlış terfi beklenmez.
	henuz := []string{"API okunamadı", "koşu sürüyor", "koşu sırada", "production özeti okunamadı", "production özeti değişti", "kaynak özeti okunamadı"}
	for ad, degistir := range map[string]func(*sahte){
		"API okunamadı":              func(s *sahte) { s.kosular = nil; s.kosuHatasi = okumaHatasi },
		"koşu sürüyor":               func(s *sahte) { s.kosular[0].Durum, s.kosular[0].Sonuc = "in_progress", "" },
		"koşu sırada":                func(s *sahte) { s.kosular[0].Durum, s.kosular[0].Sonuc = "queued", "" },
		"production özeti okunamadı": func(s *sahte) { delete(s.ozetler, "production") },
		"kaynak özeti okunamadı":     func(s *sahte) { delete(s.ozetler, "sha-aaaaaaa") },
		"boş kayıt":                  func(s *sahte) { s.kosular = []Kosu{{}} },
		"başka commit":               func(s *sahte) { s.kosular[0].SHA = kaynak },
		"main":                       func(s *sahte) { s.kosular[0].Dal = "main" },
		"başarısız koşu":             func(s *sahte) { s.kosular[0].Sonuc = "failure" },
		"derleme başarılı":           func(s *sahte) { s.kosular[0].Isler[0].Sonuc = "success" },
		"derleme işi yok":            func(s *sahte) { s.kosular[0].Isler = s.kosular[0].Isler[1:] },
		"atlanan başka iş":           func(s *sahte) { s.kosular[0].Isler[0].Ad = "ön derleme" },
		"matrisin bir kolu derledi": func(s *sahte) {
			k := &s.kosular[0]
			k.Isler = append(k.Isler, Is{Ad: "imaj / derle (linux/amd64)", Sonuc: "success"})
		},
		"derleme adımı koştu": func(s *sahte) {
			i := &s.kosular[0].Isler[1]
			i.Adimlar = append(i.Adimlar, Adim{Ad: "Derle", Sonuc: "success"})
		},
		"terfi başarısız":          func(s *sahte) { s.kosular[0].Isler[1].Adimlar[1].Sonuc = "failure" },
		"kanıt atlandı":            func(s *sahte) { s.kosular[0].Isler[1].Adimlar[0].Sonuc = "skipped" },
		"kanıt sonra":              func(s *sahte) { a := s.kosular[0].Isler[1].Adimlar; a[0], a[1] = a[1], a[0] },
		"production özeti değişti": func(s *sahte) { s.ozetler["production"] = onceki },
		"kaynak özeti değişti":     func(s *sahte) { s.ozetler["sha-aaaaaaa"] = onceki },
	} {
		t.Run(ad, func(t *testing.T) {
			s := terfiOrnegi()
			degistir(s)
			err := denetle(s)
			if err == nil || errors.Is(err, ErrKosuYok) || strings.Contains(err.Error(), okumaHatasi.Error()) {
				t.Fatalf("hata %v", err)
			}
			if errors.Is(err, ErrHenuz) != slices.Contains(henuz, ad) {
				t.Fatalf("bekleme sınıfı yanlış: %v", err)
			}
		})
	}
}
