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
		if a.Goc != (u.Goc != nil) {
			t.Errorf("%s: göç taşıması iki tabloda farklı", u.Ad)
		}
		if g := u.Goc; g != nil && (!strings.HasSuffix(g.Dizin, "/") || g.Is == "" || g.Belge == "" || g.Cumle == "") {
			t.Errorf("%s: eksik göç bilgisi %+v", u.Ad, g)
		}
		if u.Gate == "" || u.SandboxKod == 0 || !strings.HasPrefix(u.SandboxSaglik, "https://sandbox") {
			t.Errorf("%s: eksik satır %+v", u.Ad, u)
		}
	}
	if _, ok := Bul("baska"); ok {
		t.Error("tabloda olmayan ürün bulundu")
	}
}
