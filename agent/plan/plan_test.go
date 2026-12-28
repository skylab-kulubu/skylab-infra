package plan

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func gecerli() map[string]any {
	return map[string]any{
		"surum": 1, "tur": "toplu", "ortam": "production", "kosu": 42, "deneme": 1,
		"kaynak_commit": strings.Repeat("a", 40), "ajan_surumu": "v0.1.0",
		"olusturma": "2026-12-08T10:00:00Z", "son_gecerlilik": "2026-12-08T16:00:00Z",
		"urunler": []any{map[string]any{
			"ad": "skymail-frontend", "kaynak_sha": strings.Repeat("b", 40), "agac": strings.Repeat("c", 40),
			"hedef_ozet": "sha256:" + strings.Repeat("d", 64), "onceki_ozet": "sha256:" + strings.Repeat("e", 64),
			"onceki_production": strings.Repeat("f", 40),
		}},
		"sonra": []any{map[string]any{"urun": "skymail-frontend", "denetim": "dis-saglik", "saat": 6}},
	}
}

func ham(t *testing.T, m map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func urun(m map[string]any) map[string]any { return m["urunler"].([]any)[0].(map[string]any) }

func TestAyristirGecerli(t *testing.T) {
	p, err := Ayristir(ham(t, gecerli()))
	if err != nil {
		t.Fatal(err)
	}
	if p.Urunler[0].Ad != "skymail-frontend" || p.Sonra[0].Saat != 6 {
		t.Fatalf("%+v", p)
	}
	g := map[string]any{
		"surum": 1, "tur": "gorev", "ortam": "production-config", "kosu": 42, "deneme": 2,
		"kaynak_commit": strings.Repeat("a", 40), "ajan_surumu": "v0.1.0",
		"olusturma": "2026-12-08T10:00:00Z", "son_gecerlilik": "2026-12-08T11:00:00Z", "gorev": map[string]any{"ad": "olgu", "ozet": strings.Repeat("c", 64)},
	}
	if p, err := Ayristir(ham(t, g)); err != nil || p.Gorev.Ad != "olgu" {
		t.Fatalf("görev planı: %v", err)
	}
	for ad, gorev := range map[string]any{
		"yok":             nil,
		"özetsiz":         map[string]any{"ad": "olgu"},
		"başka dizin":     map[string]any{"ad": "../toplu", "ozet": strings.Repeat("c", 64)},
		"özet kısa":       map[string]any{"ad": "olgu", "ozet": "c"},
		"bilinmeyen alan": map[string]any{"ad": "olgu", "ozet": strings.Repeat("c", 64), "betik": "curl"},
	} {
		if g["gorev"] = gorev; gorev == nil {
			delete(g, "gorev")
		}
		if _, err := Ayristir(ham(t, g)); err == nil {
			t.Errorf("%s kabul edildi", ad)
		}
	}
}

func TestAyristirRet(t *testing.T) {
	durumlar := map[string]func(m map[string]any){
		"bilinmeyen alan":          func(m map[string]any) { m["betik"] = "curl" },
		"üründe bilinmeyen alan":   func(m map[string]any) { urun(m)["uygulama"] = "baska-uygulama" },
		"sürüm 2":                  func(m map[string]any) { m["surum"] = 2 },
		"tür ayar":                 func(m map[string]any) { m["tur"] = "ayar" },
		"koşu yok":                 func(m map[string]any) { delete(m, "kosu") },
		"kaynak kısa":              func(m map[string]any) { m["kaynak_commit"] = "abc" },
		"ajan sürümü biçimsiz":     func(m map[string]any) { m["ajan_surumu"] = "son" },
		"geçerlilik ters":          func(m map[string]any) { m["son_gecerlilik"] = "2026-12-08T09:00:00Z" },
		"geçerlilik çok uzun":      func(m map[string]any) { m["son_gecerlilik"] = "2026-12-10T10:00:00Z" },
		"ürün yok":                 func(m map[string]any) { m["urunler"] = []any{} },
		"ürün iki kez":             func(m map[string]any) { m["urunler"] = []any{urun(m), urun(m)} },
		"özet etiket":              func(m map[string]any) { urun(m)["hedef_ozet"] = "production" },
		"önceki özet büyük harf":   func(m map[string]any) { urun(m)["onceki_ozet"] = "sha256:" + strings.Repeat("E", 64) },
		"sonra bilinmeyen ürün":    func(m map[string]any) { m["sonra"].([]any)[0].(map[string]any)["urun"] = "core-backend" },
		"sonra bilinmeyen denetim": func(m map[string]any) { m["sonra"].([]any)[0].(map[string]any)["denetim"] = "betik" },
		"sonra 0 saat":             func(m map[string]any) { m["sonra"].([]any)[0].(map[string]any)["saat"] = 0 },
		"toplu planda görev":       func(m map[string]any) { m["gorev"] = map[string]any{} },
	}
	for ad, boz := range durumlar {
		m := gecerli()
		boz(m)
		if _, err := Ayristir(ham(t, m)); err == nil {
			t.Errorf("%s: kabul edildi", ad)
		}
	}
	if _, err := Ayristir(append(ham(t, gecerli()), []byte(` {}`)...)); err == nil {
		t.Error("fazladan veri kabul edildi")
	}
}

func TestKatalogDisiUrun(t *testing.T) {
	for ad, boz := range map[string]func(m map[string]any){
		"katalogda yok":          func(m map[string]any) { urun(m)["ad"] = "forms-backend" },
		"bu ortamda yayınlanmaz": func(m map[string]any) { m["ortam"] = "production-keycloak" },
	} {
		m := gecerli()
		boz(m)
		_, err := Ayristir(ham(t, m))
		var h *Hata
		if !errors.As(err, &h) || !h.Urun {
			t.Errorf("%s: ürün hatası bekleniyordu, gelen %v", ad, err)
		}
	}
}

func TestOzet(t *testing.T) {
	if Ozet([]byte("")) != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatal("sha256 yanlış")
	}
}

func TestKatiAnahtarlar(t *testing.T) {
	for _, gecer := range []string{`{}`, `[]`, `{"a":[{"b":1},{"b":2}],"c":{"d":"D","e":[1,"x",{}]}}`, `"x"`} {
		if err := KatiAnahtarlar([]byte(gecer)); err != nil {
			t.Errorf("%s: %v", gecer, err)
		}
	}
	for _, kalir := range []string{`{"a":1,"a":2}`, `{"A":1}`, `{"x":{"b":1,"b":1}}`, `{"x":[{"c":1,"c":2}]}`, `{"a":`, `{"ğ":1}`} {
		if err := KatiAnahtarlar([]byte(kalir)); err == nil {
			t.Errorf("%s kabul edildi", kalir)
		}
	}
	// Ayristir da reddeder: Go'nun çözücüsü "KOSU"yu kosu'ya eşlerdi.
	m := gecerli()
	delete(m, "kosu")
	m["KOSU"] = 42
	if _, err := Ayristir(ham(t, m)); err == nil {
		t.Error("büyük harfli anahtar kabul edildi")
	}
}
