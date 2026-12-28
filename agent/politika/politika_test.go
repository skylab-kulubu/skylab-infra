package politika

import (
	"slices"
	"strings"
	"testing"
)

func TestKuralBul(t *testing.T) {
	for _, d := range []struct {
		ortam, gorev string
		tur          Tur
		isAkisi      string
	}{
		{"production", "deploy:toplu", Toplu, ".github/workflows/toplu-yayin.yml"},
		{"production-keycloak", "deploy:toplu", Toplu, ".github/workflows/toplu-yayin.yml"},
		{"plan", "plan", Plan, ".github/workflows/ayar-uygula.yml"},
		{"production-config", "deploy:ayar", Ayar, ".github/workflows/ayar-uygula.yml"},
		{"production-config", "deploy:gorev", Gorev, ".github/workflows/gorev.yml"},
	} {
		k, ok := KuralBul(d.ortam, d.gorev)
		if !ok || k.Tur != d.tur || k.IsAkisi != d.isAkisi {
			t.Errorf("%s/%s: %+v %v", d.ortam, d.gorev, k, ok)
		}
	}
	// GitHub'ın ortam işi için açtığı kayıt (task deploy) ve çapraz eşleşmeler ajanın değildir.
	for _, d := range [][2]string{
		{"production", "deploy"}, {"production-config", "deploy"}, {"production", "deploy:ayar"},
		{"production-config", "deploy:toplu"}, {"production-config", "plan"}, {"sandbox", "deploy:toplu"},
	} {
		if _, ok := KuralBul(d[0], d[1]); ok {
			t.Errorf("%s/%s ajanın sayıldı", d[0], d[1])
		}
	}
}

func TestKurallarinOlusturanlari(t *testing.T) {
	// Ürün kayıtlarını toplu yayının App'i (skylab-release), ayar, plan ve görev kayıtlarını iş akışının kendi
	// token'ı açar (production-config ortamında toplu yayının anahtarı yok). Onaysız tür yalnız plan.
	for _, k := range kurallar {
		bek := olusturanActions
		if k.Tur == Toplu {
			bek = olusturanToplu
		}
		if k.Olusturan != bek {
			t.Errorf("%s oluşturanı %s", k.Tur, k.Olusturan)
		}
		if k.Onay != (k.Tur != Plan) {
			t.Errorf("%s onay %v", k.Tur, k.Onay)
		}
		if !strings.HasPrefix(k.IsAkisi, ".github/workflows/") || k.Is == "" {
			t.Errorf("%s iş akışı/iş eksik", k.Tur)
		}
		if k.EnSon != (k.Tur == Plan || k.Tur == Ayar) {
			t.Errorf("%s en son koşu kuralı %v", k.Tur, k.EnSon)
		}
	}
}

func TestIzlenenOrtamlar(t *testing.T) {
	if got := IzlenenOrtamlar(); !slices.Equal(got, []string{"plan", "production", "production-config", "production-keycloak"}) {
		t.Fatal(got)
	}
}

func TestListeler(t *testing.T) {
	if !OnaylayiciMi("yustyy", 72147465) || OnaylayiciMi("github-actions[bot]", 41898282) || OnaylayiciMi("", 0) {
		t.Fatal("onaylayıcı listesi")
	}
	// Ad tek başına yetmez: adı başka bir hesap alırsa kimlik numarası tutmaz.
	if OnaylayiciMi("yustyy", 1) {
		t.Fatal("onaylayıcı yalnız adla tanındı")
	}
	if !GuvenilirPlanYazariMi("yustyy", 72147465) || GuvenilirPlanYazariMi("dependabot[bot]", 49699333) {
		t.Fatal("güvenilir plan yazarları")
	}
	if _, ok := UrunBul("forms-backend"); ok {
		t.Fatal("Forms katalogda: Forms otomatik hatta alınmaz")
	}
	if u, ok := UrunBul("skymail-frontend"); !ok || u.Goc || u.Ortam != OrtamProduction {
		t.Fatalf("pilot ürün %+v", u)
	}
}

// Canlı kipe açılabilen tek ürün pilottur; göçlü ürün kataloğa kapalı girer ve bu sürümün koşturabildiği düzendedir.
func TestKatalog(t *testing.T) {
	uygulamalar := map[string]bool{}
	for _, u := range katalog {
		if u.CanliOlabilir != (u.Ad == "skymail-frontend") {
			t.Errorf("%s canlı kipe açılabilir: %v", u.Ad, u.CanliOlabilir)
		}
		if u.Imaj != "ghcr.io/"+Sahip+"/"+u.Ad || u.Saglik == "" || u.SaglikKod == 0 || uygulamalar[u.Uygulama] {
			t.Errorf("eksik ya da yinelenen ürün bilgisi: %+v", u)
		}
		uygulamalar[u.Uygulama] = true
		v := u.Veritabani
		if u.Goc != (v.Ad != "") || u.Goc && (v.Duzen != GocAcilista || v.AracKilidi == "" || !slices.Contains(v.DokumTablolari, "schema_migrations")) {
			t.Errorf("%s veritabanı tanımı eksik: %+v", u.Ad, v)
		}
		// Ürün göçü ayrı işe yalnız Duzen değişerek geçer; o satırın geri kalanı bugünden doğru olmalı.
		if v.Duzen = GocAyriIs; u.Goc && v.RolHatasi() != nil {
			t.Errorf("%s ayrı göç işine geçemez: %v", u.Ad, v.RolHatasi())
		}
	}
	if u, ok := UrunBul("skynotify-backend"); !ok || !u.Goc {
		t.Fatalf("ilk göçlü ürün %+v", u)
	}
}

func TestRolHatasi(t *testing.T) {
	iyi := Veritabani{Ad: "deneme", Duzen: GocAyriIs, UygulamaRolu: "account_center", SahipRolu: "account_center_owner", GocTablosu: "account_center_schema_migrations",
		GocKomutu: []string{"node", "scripts/migrate.mjs"}}
	if err := iyi.RolHatasi(); err != nil {
		t.Fatal(err)
	}
	for ad, boz := range map[string]func(v *Veritabani){
		"açılışta göç düzeni":       func(v *Veritabani) { v.Duzen = GocAcilista },
		"veritabanı yok":            func(v *Veritabani) { v.Ad = "" },
		"roller boş":                func(v *Veritabani) { v.UygulamaRolu, v.SahipRolu = "", "" },
		"yalnız ek":                 func(v *Veritabani) { v.UygulamaRolu, v.SahipRolu = "", "_owner" },
		"_owner ile bitmeyen sahip": func(v *Veritabani) { v.SahipRolu = "account_center_admin" },
		"sahip uygulama rolü":       func(v *Veritabani) { v.SahipRolu = v.UygulamaRolu },
		"sahip uygulama girişi":     func(v *Veritabani) { v.SahipRolu = "account_center_a" },
		"başka ürünün sahibi":       func(v *Veritabani) { v.SahipRolu = "core_owner" },
		"sahip boşlukla":            func(v *Veritabani) { v.SahipRolu += " " },
		"uygulama rolü _owner":      func(v *Veritabani) { v.UygulamaRolu, v.SahipRolu = "x_owner", "x_owner_owner" },
		"uygulama rolü bir giriş":   func(v *Veritabani) { v.UygulamaRolu, v.SahipRolu = "core_a", "core_a_owner" },
		"büyük harf":                func(v *Veritabani) { v.UygulamaRolu, v.SahipRolu = "Core", "Core_owner" },
		"Türkçe harf":               func(v *Veritabani) { v.UygulamaRolu, v.SahipRolu = "kayıt", "kayıt_owner" },
		"tırnak":                    func(v *Veritabani) { v.UygulamaRolu, v.SahipRolu = `a"b`, `a"b_owner` },
		"satır sonu":                func(v *Veritabani) { v.UygulamaRolu, v.SahipRolu = "a\nb", "a\nb_owner" },
		"rakamla başlayan":          func(v *Veritabani) { v.UygulamaRolu, v.SahipRolu = "1a", "1a_owner" },
		"uzun ad": func(v *Veritabani) {
			v.UygulamaRolu = strings.Repeat("a", 41)
			v.SahipRolu = v.UygulamaRolu + "_owner"
		},
		"göç tablosu yok":      func(v *Veritabani) { v.GocTablosu = "" },
		"göç tablosu şemalı":   func(v *Veritabani) { v.GocTablosu = "public.schema_migrations" },
		"göç tablosu tırnaklı": func(v *Veritabani) { v.GocTablosu = "a'; DROP" },
		"göç komutu yok":       func(v *Veritabani) { v.GocKomutu = nil },
		"boş göç komutu":       func(v *Veritabani) { v.GocKomutu = []string{""} },
	} {
		v := iyi
		if boz(&v); v.RolHatasi() == nil {
			t.Errorf("%s kabul edildi: %+v", ad, v)
		}
	}
}
