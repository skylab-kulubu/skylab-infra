package gunluk

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

func TestYarim(t *testing.T) {
	g, err := Ac(filepath.Join(t.TempDir(), "gunluk"))
	if err != nil {
		t.Fatal(err)
	}
	var kayitlar []*Kayit
	for id := int64(1); id <= 3; id++ {
		k, err := g.Sahiplen(Bilgi{ID: id, Tur: politika.Toplu, Kosu: id, Deneme: 1, Kip: KipCanli}, nil)
		if err != nil {
			t.Fatal(err)
		}
		kayitlar = append(kayitlar, k)
	}
	k := kayitlar[0]
	if _, var_, err := k.YarimOku(); var_ || err != nil {
		t.Fatalf("işaret yokken %v %v", var_, err)
	}
	if k.YarimYaz(Yarim{Urun: "u", Yon: "yana", Ozet: "o"}) == nil {
		t.Fatal("bilinmeyen yön yazıldı")
	}
	if k.YarimYaz(Yarim{Urun: "u", Yon: YonIleri, Ozet: "o", Goc: "belki"}) == nil {
		t.Fatal("bilinmeyen göç yeri yazıldı")
	}
	for _, yon := range []string{YonGeri, YonIptal} {
		if err := k.YarimYaz(Yarim{Urun: "u", Yon: yon, Ozet: "o"}); err != nil {
			t.Fatalf("%s: %v", yon, err)
		}
	}
	for _, k := range kayitlar[:2] {
		if err := k.YarimYaz(Yarim{Urun: "u", Yon: YonIleri, Ozet: "o", DagitimIstendi: true, OncekiDagitim: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	y, var_, err := k.YarimOku()
	if err != nil || !var_ || !y.DagitimIstendi || y.OncekiDagitim != "x" || y.Baslama.IsZero() {
		t.Fatalf("%+v %v %v", y, var_, err)
	}
	yol := filepath.Join(g.Kok, "1", yarimDosyasi)
	// Göçünü açılışta uygulayan üründe işaret eskisinden farklı görünmez.
	if ham, _ := os.ReadFile(yol); strings.Contains(string(ham), "goc") {
		t.Fatalf("%s", ham)
	}
	if err := k.YarimYaz(Yarim{Urun: "u", Yon: YonIleri, Ozet: "o", Goc: GocBasladi}); err != nil {
		t.Fatal(err)
	}
	if y, _, err := k.YarimOku(); err != nil || y.Goc != GocBasladi {
		t.Fatalf("%+v %v", y, err)
	}
	if fi, err := os.Stat(yol); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("kip %v %v", fi.Mode(), err)
	}
	// Elle kurtarılan kayıt yarım sayılmaz.
	if err := os.WriteFile(filepath.Join(g.Kok, "2", kurtarmaDosyasi), []byte(KurtarmaTamamlandi+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ids, err := g.YarimKalanlar(); err != nil || !slices.Equal(ids, []int64{1}) {
		t.Fatalf("%v %v", ids, err)
	}
	// Bozuk işaret "işaret yok" sayılmaz.
	if err := os.WriteFile(yol, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := k.YarimOku(); err == nil {
		t.Fatal("bozuk işaret kabul edildi")
	}
	if ids, err := g.YarimKalanlar(); err != nil || !slices.Equal(ids, []int64{1}) {
		t.Fatalf("bozuk işaret: %v %v", ids, err)
	}
	if err := k.YarimSil(); err != nil {
		t.Fatal(err)
	}
	if err := k.YarimSil(); err != nil {
		t.Fatalf("ikinci silme: %v", err)
	}
	if ids, _ := g.YarimKalanlar(); len(ids) != 0 {
		t.Fatalf("%v", ids)
	}
}
