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
	kayitlar := map[string]KayitBicimi{"skynotify-backend": KayitGolangMigrate, "skymail-backend": KayitGolangMigrate, "core-backend": KayitSurumSatiri, "account-center": KayitDosyaAdi}
	uygulamalar := map[string]bool{}
	for _, u := range katalog {
		if u.CanliOlabilir != (u.Ad == "skymail-frontend") {
			t.Errorf("%s canlı kipe açılabilir: %v", u.Ad, u.CanliOlabilir)
		}
		if u.Imaj != "ghcr.io/"+Sahip+"/"+u.Ad || (u.Saglik == "") != (u.SaglikKod == 0) || uygulamalar[u.Uygulama] {
			t.Errorf("eksik ya da yinelenen ürün bilgisi: %+v", u)
		}
		// Dış sağlık adresi unutulursa ajan denetimi sessizce atlar: adressiz ürün burada adıyla yazılır ve kapalı kalır.
		if (u.Saglik == "") != (u.Ad == "skymail-backend") || u.Saglik == "" && u.CanliOlabilir {
			t.Errorf("%s dış sağlık adresi %q, canlı kipe açılabilir %v", u.Ad, u.Saglik, u.CanliOlabilir)
		}
		uygulamalar[u.Uygulama] = true
		v := u.Veritabani
		if u.Goc != (v.Ad != "") || v.Kayit != kayitlar[u.Ad] || u.Goc && (v.DuzenHatasi() != nil || !slices.Contains(v.DokumTablolari, v.GocTablosu)) {
			t.Errorf("%s veritabanı tanımı eksik: %+v", u.Ad, v)
		}
		// Uygulaması açılışta göç koşan ürünün rolleri ayrılana dek düzeni değişmez; koşmayanın göçünü yalnız ayrı iş uygulayabilir.
		if u.Goc && (v.Duzen == GocAyriIs) != v.KipAyariYok {
			t.Errorf("%s göç düzeni %s", u.Ad, v.Duzen)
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

// Ürün yalnız adıyla aranır ve göç kabı ürünün adını taşır: ad bütün ortamlarda tek olmalıdır. Biri öbürünün başı olan iki ad
// da kabul edilmez; kabı ön ekle arayan bir komut yanlış kabı bulmasın.
func TestUrunAdiTek(t *testing.T) {
	satirlar := map[string]bool{}
	for i, u := range katalog {
		for _, x := range katalog[i+1:] {
			if u.Ad == x.Ad {
				t.Errorf("%s katalogda iki kez var (%s, %s)", u.Ad, u.Ortam, x.Ortam)
			}
			if a, b := GocKabi(u.Ad), GocKabi(x.Ad); strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
				t.Errorf("göç kaplarının adları çakışıyor: %s, %s", a, b)
			}
			if v := u.Veritabani; v.Ad != "" && (v.Ad == x.Veritabani.Ad || v.SahipRolu == x.Veritabani.SahipRolu) {
				t.Errorf("%s ile %s aynı veritabanını ya da sahibi paylaşıyor", u.Ad, x.Ad)
			}
		}
		if b, ok := UrunBul(u.Ad); !ok || b.Uygulama != u.Uygulama || b.Ortam != u.Ortam {
			t.Errorf("%s adıyla başka ürün bulunuyor: %+v", u.Ad, b)
		}
		satirlar[u.Ad] = true
	}
	if len(satirlar) != len(Urunler()) {
		t.Errorf("%d ad, %d ürün", len(satirlar), len(Urunler()))
	}
}

func TestDuzenHatasi(t *testing.T) {
	v := skynotify
	for d, kosar := range map[GocDuzeni]bool{GocAcilista: true, GocAyriIs: true, "": false, "elle": false} {
		if v.Duzen = d; (v.DuzenHatasi() == nil) != kosar {
			t.Errorf("%q: %v", d, v.DuzenHatasi())
		}
	}
	v.Duzen, v.GocKomutu = GocAyriIs, nil
	if v.DuzenHatasi() == nil {
		t.Error("göç komutu olmayan ürün ayrı işte koşturuluyor")
	}
	v = hesapMerkezi
	if v.Duzen = GocAcilista; v.DuzenHatasi() == nil {
		t.Error("uygulaması göç koşmayan ürünün göçü açılışa bırakılıyor")
	}
}

// Kaydı ya da kilidi tarif edilmemiş ürün hiçbir düzende yayınlanmaz: ajan yanlış tabloya ya da boş görünen bir kilide bakardı.
func TestKayitHatasi(t *testing.T) {
	for ad, boz := range map[string]func(v *Veritabani){
		"biçim yok":         func(v *Veritabani) { v.Kayit = "" },
		"tanınmayan biçim":  func(v *Veritabani) { v.Kayit = "flyway" },
		"tablo yok":         func(v *Veritabani) { v.GocTablosu = "" },
		"tablo tırnaklı":    func(v *Veritabani) { v.GocTablosu = "a'; DROP" },
		"kilit yok":         func(v *Veritabani) { v.AracKilidi, v.AracKilidiSayisi = "", 0 },
		"kilit iki biçimde": func(v *Veritabani) { v.AracKilidi, v.AracKilidiSayisi = "a", 1 },
	} {
		for _, v := range []Veritabani{skynotify, skymail, core, hesapMerkezi} {
			if err := v.DuzenHatasi(); err != nil {
				t.Fatalf("%s: %v", v.Ad, err)
			}
			if boz(&v); v.KayitHatasi() == nil || v.DuzenHatasi() == nil {
				t.Errorf("%s: %s kabul edildi", v.Ad, ad)
			}
		}
	}
	for b, hane := range map[KayitBicimi]int{KayitGolangMigrate: 14, KayitSurumSatiri: 14, KayitDosyaAdi: 4, "": 0} {
		if b.SurumHanesi() != hane {
			t.Errorf("%q: %d hane", b, b.SurumHanesi())
		}
	}
}

func TestRolHatasi(t *testing.T) {
	iyi := Veritabani{Ad: "deneme", Duzen: GocAyriIs, Kayit: KayitDosyaAdi, AracKilidiSayisi: 7, UygulamaRolu: "account_center", SahipRolu: "account_center_owner", GocTablosu: "account_center_schema_migrations",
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

// Kabın adı ürünün ortamından gelir. Bugünkü bütün ürünler production'ın kabına gider; tanınmayan ortam ya da veritabanı hiçbir
// kaba düşmez.
func TestPostgresKabi(t *testing.T) {
	const production, sandbox = "sky-lab-production-postgres-", "sky-lab-sandbox-postgres-"
	for ortam, want := range map[string]string{OrtamProduction: production, OrtamSandbox: sandbox, "": "", OrtamPlan: "", "Production": ""} {
		if got, err := PostgresKabi(ortam); got != want || (err != nil) != (want == "") {
			t.Errorf("%q: %q, %v", ortam, got, err)
		}
	}
	for _, u := range katalog {
		if got, err := VeritabaniKabi(u.Veritabani.Ad); u.Goc && (got != production || err != nil) || !u.Goc && err == nil {
			t.Errorf("%s: %q, %v", u.Ad, got, err)
		}
	}
	eski := katalog
	t.Cleanup(func() { katalog = eski })
	katalog = []Urun{{Ad: "a", Ortam: OrtamProduction, Veritabani: Veritabani{Ad: "a"}}, {Ad: "b", Ortam: OrtamSandbox, Veritabani: Veritabani{Ad: "b"}},
		{Ad: "c", Ortam: "baska", Veritabani: Veritabani{Ad: "c"}}, {Ad: "d1", Ortam: OrtamProduction, Veritabani: Veritabani{Ad: "d"}},
		{Ad: "d2", Ortam: OrtamSandbox, Veritabani: Veritabani{Ad: "d"}}}
	for ad, want := range map[string]string{"a": production, "b": sandbox, "c": "", "d": "", "e": "", "": ""} {
		if got, err := VeritabaniKabi(ad); got != want || (err != nil) != (want == "") {
			t.Errorf("veritabanı %q: %q, %v", ad, got, err)
		}
	}
	// Sandbox ürünü bir yayın kaydıyla dağıtılamaz: o ortamın kuralı yoktur.
	for _, k := range kurallar {
		if slices.Contains(k.Ortamlar, OrtamSandbox) {
			t.Errorf("%s kuralı sandbox'ı kabul ediyor", k.Tur)
		}
	}
}
