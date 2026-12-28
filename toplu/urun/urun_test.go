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
		if g := u.Goc; g != nil && (!strings.HasSuffix(g.Dizin, "/") || g.Is == "" || g.Belge == "" || g.Cumle == "" || g.Duzen == nil) {
			t.Errorf("%s: eksik göç bilgisi %+v", u.Ad, g)
		}
		h := u.Hat
		if u.Gate == "" || h.Test == (Akis{}) || h.Imaj == (Akis{}) || h.Kanit == "" || h.Terfi == "" || h.KanitAdimi == "" || h.TerfiAdimi == "" ||
			len(h.Derleme) == 0 || !strings.HasPrefix(h.Imzalayan, politika.Sahip+"/") {
			t.Errorf("%s: eksik satır %+v", u.Ad, u)
		}
		// Sandbox'ı olan ürün üç yerde de yazar, olmayan hiçbirinde.
		if var_ := u.SandboxSaglik != ""; var_ != (h.Sandbox != "") || var_ != (u.SandboxKod != 0) || var_ != strings.HasPrefix(u.SandboxSaglik, "https://sandbox") ||
			!var_ && u.SandboxSayfa != "" {
			t.Errorf("%s: sandbox bilgisi tutarsız %+v", u.Ad, u)
		}
		if (h.Matris != "") != (len(u.YanImajlar) > 0) {
			t.Errorf("%s: matris ile yan imajlar uyuşmuyor", u.Ad)
		}
	}
	if _, ok := Bul("baska"); ok {
		t.Error("tabloda olmayan ürün bulundu")
	}
}

// Göç dosyalarının düzeni ile ajanın kayıt biçimi aynı sürümü tanır, öteki ürünün sürümü hiçbirinden geçmez.
func TestGocDuzeni(t *testing.T) {
	surumler := map[int]string{4: "0011", 14: "20261228100000"}
	for _, u := range tablo {
		if u.Goc == nil {
			continue
		}
		for hane, s := range surumler {
			if u.Goc.Duzen.SurumMu(s) != (hane == u.SurumHanesi()) {
				t.Errorf("%s: %d haneli sürüm", u.Ad, hane)
			}
		}
	}
	type dosya struct {
		tur   Tur
		surum string
	}
	for ad, d := range map[string]struct {
		duzen    *Duzen
		dosyalar map[string]dosya
	}{
		"golang-migrate": {golangMigrate, map[string]dosya{
			"20261228100000_a_1.up.sql":        {Ileri, "20261228100000"},
			"20261228100000_a_1.down.sql":      {Geri, "20261228100000"},
			"20261228100000.verify.sql":        {Dogrulama, "20261228100000"},
			"0011_a.sql":                       {},
			"0011_a.up.sql":                    {},
			"verify/20261228100000.verify.sql": {},
			"20261228100000_A.up.sql":          {},
			"20261228100000_a.sql":             {},
		}},
		"account-center": {numaraliAd, map[string]dosya{
			"0011_a_1.sql":             {Ileri, "0011"},
			"verify/0011.verify.sql":   {Dogrulama, "0011"},
			"0011.verify.sql":          {},
			"verify/0011_a.sql":        {},
			"verify/a/0011.verify.sql": {},
			"00011_a.sql":              {},
			"011_a.sql":                {},
			"20261228100000_a.sql":     {},
			"20261228100000_a.up.sql":  {},
			"0011_a.down.sql":          {},
		}},
	} {
		for dosyaAdi, beklenen := range d.dosyalar {
			if tur, surum := d.duzen.Coz(dosyaAdi); (dosya{tur, surum}) != beklenen {
				t.Errorf("%s %s: %v %q", ad, dosyaAdi, tur, surum)
			}
		}
	}
}
