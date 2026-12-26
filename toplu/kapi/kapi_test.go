package kapi

import (
	"errors"
	"fmt"
	"testing"
)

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
