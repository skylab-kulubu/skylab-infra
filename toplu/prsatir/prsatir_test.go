package prsatir

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// e-skylab pr-yayin-satirlari.yml'nin fikstürleri (.github/yayin-satirlari-deneme): iki uygulama aynı sonucu verir.
func TestOrtakFiksturler(t *testing.T) {
	dizinler, err := os.ReadDir("testdata/ortak")
	if err != nil {
		t.Fatal(err)
	}
	sayi := 0
	for _, d := range dizinler {
		if !d.IsDir() {
			continue
		}
		sayi++
		t.Run(d.Name(), func(t *testing.T) {
			govde, err := os.ReadFile(filepath.Join("testdata/ortak", d.Name(), "govde.md"))
			if err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(filepath.Join("testdata/ortak", d.Name(), "beklenen.txt"))
			if err != nil {
				t.Fatal(err)
			}
			beklenen := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
			if len(b) == 0 {
				beklenen = nil
			}
			s := Ayristir(string(govde))
			if got := s.Satirlar(); !reflect.DeepEqual(got, beklenen) {
				t.Errorf("sonuç satırları:\n  alınan   %q\n  beklenen %q", got, beklenen)
			}
			hataVar := strings.Contains(string(b), "hata ")
			if s.Gecerli() == hataVar {
				t.Errorf("Gecerli() = %v, beklenen hatalar %v", s.Gecerli(), hataVar)
			}
		})
	}
	if sayi < 6 {
		t.Fatalf("ortak fikstür sayısı %d (en az 6 beklenir)", sayi)
	}
}

func TestCRLFFikstürüSatırSonunuKoruyor(t *testing.T) {
	b, err := os.ReadFile("testdata/ortak/crlf/govde.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "\r\n") {
		t.Fatal("crlf/govde.md CRLF taşımıyor (.gitattributes -text kaybolmuş)")
	}
}

func TestAlanlar(t *testing.T) {
	s := Ayristir(strings.Join([]string{
		"Bağımlılık: core-backend#582",
		"Keycloak rolü: ~skymail:addresses|ADMIN YK",
		"Keycloak rolü: skynotify:mails:read|ADMIN YK DK|-",
		"Ayar: skymail-backend.SKYMAIL_PILOT_SUBS",
		"Bağımlılık: core-backend#582",
	}, "\n"))
	if want := []Bagimlilik{{Depo: "core-backend", No: 582, Satir: 1}}; !reflect.DeepEqual(s.Bagimliliklar, want) {
		t.Errorf("bağımlılıklar %+v", s.Bagimliliklar)
	}
	want := []KeycloakRolu{
		{Rol: "skymail:addresses", Gruplar: []string{"ADMIN", "YK"}, Yumusak: true, Satir: 2},
		{Rol: "skynotify:mails:read", Gruplar: []string{"ADMIN", "YK", "DK"}, Aciklama: "-", AciklamaVar: true, Satir: 3},
	}
	if !reflect.DeepEqual(s.Roller, want) {
		t.Errorf("roller %+v", s.Roller)
	}
	if got := s.Roller[0].Tanim(); got != "'skymail:addresses|ADMIN YK|" {
		t.Errorf("yumuşak tanım %q", got)
	}
	if got := s.Roller[1].Tanim(); got != "'skynotify:mails:read|ADMIN YK DK|-'" {
		t.Errorf("tam tanım %q", got)
	}
	if want := []Ayar{{Uygulama: "skymail-backend", Ad: "SKYMAIL_PILOT_SUBS", Satir: 4}}; !reflect.DeepEqual(s.Ayarlar, want) {
		t.Errorf("ayarlar %+v", s.Ayarlar)
	}
	if want := []Hata{{Satir: 5, Kod: KodTekrar, Onceki: 1}}; !reflect.DeepEqual(s.Hatalar, want) {
		t.Errorf("hatalar %+v", s.Hatalar)
	}
	if got := s.Hatalar[0].Error(); got != "5. satır 1. satırın tekrarı" {
		t.Errorf("hata metni %q", got)
	}
}

// Satırlar gövdeden aynen alınır; Satirlar() dışarıdan değiştirilemez.
func TestSatirlarKopya(t *testing.T) {
	s := Ayristir("Ayar: a.B")
	s.Satirlar()[0] = "x"
	if s.Satirlar()[0] != "ayar a.B" {
		t.Fatal("Satirlar() iç diliminin kopyası değil")
	}
}

func govdeler(t *testing.T, prs ...string) []Govde {
	t.Helper()
	var g []Govde
	for _, p := range prs {
		depo, no, _ := strings.Cut(p, "#")
		b, err := os.ReadFile(filepath.Join("testdata/toplu-2026-12-06", depo+"-"+no+".md"))
		if err != nil {
			t.Fatal(err)
		}
		n, err := strconv.Atoi(no)
		if err != nil {
			t.Fatal(err)
		}
		g = append(g, Govde{Depo: depo, No: n, Metin: string(b)})
	}
	return g
}

// Kabul (bilet 04): 6 Aralık toplu yayınının (ops/wizards/toplu-2026-12-06-wizard.sh) DEPS ve KC_ROL değerleri
// PR gövdelerinin yayın satırlarından aynen. Gövdeler o PR'ların Yayın/Bağımlılık bölümlerinin kısaltılmışı ve
// bölümün yapılandırılmış satırlarla yazılmış halidir (eski gövdelerde satır biçimi yoktu; değerleri orkestratör
// bu bölümlerden elle yazıyordu).
func TestToplu20261206(t *testing.T) {
	deps, kcRol, err := SihirbazDegerleri(govdeler(t,
		"skynotify-backend#188", "skynotify-backend#190", "skynotify-frontend#249", "skynotify-frontend#248",
		"skynotify-frontend#246", "skymail-frontend#25", "skymail-frontend#26", "skymail-frontend#27",
		"core-frontend#262", "core-frontend#264", "core-frontend#263", "core-frontend#260"))
	if err != nil {
		t.Fatal(err)
	}
	const DEPS = "SN#190=NF#249 NF#249=SN#190 NF#248=SN#188 NF#246=SN#187 SF#25=SM#45 SF#26=SM#44 SF#27=SM#42 CF#262=CB#579 CF#264=CB#582 CF#263=CB#583 CF#260=CB#580"
	const KC_ROL = "SN#188|'skynotify:mails:read|ADMIN YK DK|-'\n" +
		"SN#190|'skynotify:mails:send|ADMIN YK|-'\n" +
		"SN#190|'skynotify:mails:write|ADMIN YK|-'\n"
	if deps != DEPS {
		t.Errorf("DEPS\n  alınan   %q\n  beklenen %q", deps, DEPS)
	}
	if kcRol != KC_ROL {
		t.Errorf("KC_ROL\n  alınan   %q\n  beklenen %q", kcRol, KC_ROL)
	}
}

// 6 Aralık (b) yayını (toplu-2026-12-06b-wizard.sh): SkyMail ADMIN adres yönetimi eklendi; yumuşak rol ~SM#49.
func TestToplu20261206b(t *testing.T) {
	deps, kcRol, err := SihirbazDegerleri(govdeler(t,
		"skynotify-backend#188", "skynotify-backend#190", "skynotify-frontend#249", "skynotify-frontend#248",
		"skynotify-frontend#246", "skymail-frontend#25", "skymail-frontend#26", "skymail-frontend#27",
		"skymail-frontend#30", "core-frontend#262", "core-frontend#264", "core-frontend#263", "core-frontend#260",
		"skymail-backend#49"))
	if err != nil {
		t.Fatal(err)
	}
	const DEPS = "SN#190=NF#249 NF#249=SN#190 NF#248=SN#188 NF#246=SN#187 SF#25=SM#45 SF#26=SM#44 SF#27=SM#42 SF#30=SM#49 CF#262=CB#579 CF#264=CB#582 CF#263=CB#583 CF#260=CB#580"
	const KC_ROL = "SN#188|'skynotify:mails:read|ADMIN YK DK|-'\n" +
		"SN#190|'skynotify:mails:send|ADMIN YK|-'\n" +
		"SN#190|'skynotify:mails:write|ADMIN YK|-'\n" +
		"~SM#49|'skymail:addresses|ADMIN YK|\n"
	if deps != DEPS {
		t.Errorf("DEPS\n  alınan   %q\n  beklenen %q", deps, DEPS)
	}
	if kcRol != KC_ROL {
		t.Errorf("KC_ROL\n  alınan   %q\n  beklenen %q", kcRol, KC_ROL)
	}
}

func TestSihirbazHatalari(t *testing.T) {
	for _, tc := range []struct {
		ad     string
		govde  []Govde
		icerir string
	}{
		{"yanlış satır", []Govde{{Depo: "core-frontend", No: 1, Metin: "Bağımlılık: yok"}}, "core-frontend#1: 1. satır"},
		{"anahtarsız sağlayan", []Govde{{Depo: "core-frontend", No: 1, Metin: "Bağımlılık: yildizplace-backend#3"}}, "yildizplace-backend: sihirbazda ürün anahtarı yok"},
		{"anahtarsız tüketen", []Govde{{Depo: "e-skylab-keycloak", No: 2, Metin: "Bağımlılık: core-backend#3"}}, "e-skylab-keycloak: sihirbazda ürün anahtarı yok"},
	} {
		t.Run(tc.ad, func(t *testing.T) {
			_, _, err := SihirbazDegerleri(tc.govde)
			if err == nil || !strings.Contains(err.Error(), tc.icerir) {
				t.Fatalf("hata %v, %q içermeli", err, tc.icerir)
			}
		})
	}
	// Satırı olmayan anahtarsız depo sorun değildir.
	if deps, kc, err := SihirbazDegerleri([]Govde{{Depo: "e-skylab-keycloak", No: 2, Metin: "Göç yok."}}); err != nil || deps != "" || kc != "" {
		t.Fatalf("boş: %q %q %v", deps, kc, err)
	}
}

func TestSahipOnekiVeIsaretliSatir(t *testing.T) {
	s := Ayristir("Bağımlılık: skylab-kulubu/core-backend#583\n- Bağımlılık: core-backend#1\n**Ayar:** a.B\n- Bağımlılık: core PR'ı ayrı")
	if want := []Bagimlilik{{Depo: "core-backend", No: 583, Satir: 1}}; !reflect.DeepEqual(s.Bagimliliklar, want) {
		t.Errorf("bağımlılıklar %+v", s.Bagimliliklar)
	}
	if want := []Hata{{Satir: 2, Kod: KodOnekYazimi}, {Satir: 3, Kod: KodOnekYazimi}}; !reflect.DeepEqual(s.Hatalar, want) {
		t.Errorf("hatalar %+v", s.Hatalar)
	}
}
