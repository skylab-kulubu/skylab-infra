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
	// Ürün kayıtlarını trenin App'i, ayar/plan/görev kayıtlarını GITHUB_TOKEN açar (production-config'de trenin
	// anahtarı yok). Onaysız tür yalnız plan.
	for _, k := range kurallar {
		bek := olusturanActions
		if k.Tur == Toplu {
			bek = olusturanTren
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
	}
}

func TestIzlenenOrtamlar(t *testing.T) {
	if got := IzlenenOrtamlar(); !slices.Equal(got, []string{"plan", "production", "production-config", "production-keycloak"}) {
		t.Fatal(got)
	}
}

func TestListeler(t *testing.T) {
	if !OnaylayiciMi("yustyy") || OnaylayiciMi("github-actions[bot]") || OnaylayiciMi("") {
		t.Fatal("onaylayıcı listesi")
	}
	if !GuvenilirPlanYazariMi("yustyy") || GuvenilirPlanYazariMi("dependabot[bot]") {
		t.Fatal("güvenilir plan yazarları")
	}
	if _, ok := UrunBul("forms-backend"); ok {
		t.Fatal("Forms katalogda (W9)")
	}
	if u, ok := UrunBul("skymail-frontend"); !ok || u.Goc || u.Ortam != OrtamProduction {
		t.Fatalf("pilot ürün %+v", u)
	}
}
