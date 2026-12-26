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
	}
	if u, ok := UrunBul("skynotify-backend"); !ok || !u.Goc {
		t.Fatalf("ilk göçlü ürün %+v", u)
	}
}
