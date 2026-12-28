package kapi

import (
	"errors"
	"fmt"
	"testing"
)

func TestAcikNeden(t *testing.T) {
	gizli := errors.New("gizli")
	err := Goc.Hata(fmt.Errorf("dış: %w", Acik("Dosya yok. Eklenir.", gizli)))
	if AcikNeden(err) != "Dosya yok. Eklenir." || Adi(err) != "göç" || !errors.Is(err, gizli) {
		t.Errorf("açık neden %q", AcikNeden(err))
	}
	if AcikNeden(Goc.Hata(gizli)) != "" || AcikNeden(nil) != "" {
		t.Error("gizli hatanın metni dışarı çıktı")
	}
}

func TestAdi(t *testing.T) {
	neden := errors.New("gizli")
	for k, ad := range map[Kapi]string{
		Surum: "sürüm", Kaynak: "kaynak", Kapsam: "kapsam", Etiket: "etiket", Test: "test",
		Imaj: "imaj", Imza: "imza", Sandbox: "sandbox", Goc: "göç", 0: "", 99: "",
	} {
		err := fmt.Errorf("dış: %w", k.Hata(neden))
		if Adi(err) != ad || !errors.Is(err, neden) {
			t.Errorf("%d. kapının adı %q, beklenen %q", k, Adi(err), ad)
		}
	}
	if Adi(neden) != "" || Adi(nil) != "" || Kaynak.Hata(nil) != nil {
		t.Fatal("kapısı olmayan hataya ad verildi")
	}
}
