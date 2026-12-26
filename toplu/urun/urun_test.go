package urun

import (
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

// Toplu yayının ürünü ile ajanın ürünü aynı imajdır.
func TestAjaninKatalogu(t *testing.T) {
	for _, u := range tablo {
		a, ok := politika.UrunBul(u.Ad)
		if !ok || a.Imaj != u.Imaj() || a.Ortam != politika.OrtamProduction {
			t.Errorf("%s: ajanın kataloğu %+v", u.Ad, a)
		}
		if u.Gate == "" || u.SandboxKod == 0 || !strings.HasPrefix(u.SandboxSaglik, "https://sandbox") {
			t.Errorf("%s: eksik satır %+v", u.Ad, u)
		}
	}
	if _, ok := Bul("baska"); ok {
		t.Error("tabloda olmayan ürün bulundu")
	}
}
