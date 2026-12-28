package motor

import (
	"context"
	"errors"
	"testing"
)

type sahte struct {
	ad  string
	ham string
	err error
	uyg int
}

func (s *sahte) Ad() string { return s.ad }
func (s *sahte) Planla(context.Context, Girdi) (Plan, error) {
	return Plan{Ham: []byte(s.ham), Bos: s.ham == ""}, s.err
}
func (s *sahte) Uygula(context.Context, Girdi, Plan) error        { s.uyg++; return nil }
func (s *sahte) Drift(ctx context.Context, g Girdi) (Plan, error) { return s.Planla(ctx, g) }

func TestKayitVeOzet(t *testing.T) {
	a, b := &sahte{ad: "b-motor", ham: "x"}, &sahte{ad: "a-motor", ham: "y"}
	if err := Kaydet(a); err != nil {
		t.Fatal(err)
	}
	if err := Kaydet(b); err != nil {
		t.Fatal(err)
	}
	if err := Kaydet(&sahte{ad: "b-motor"}); err == nil {
		t.Fatal("iki kez kaydedildi")
	}
	if err := Kaydet(&sahte{ad: "Buyuk"}); err == nil {
		t.Fatal("büyük harfli ad")
	}
	m := Motorlar()
	if len(m) != 2 || m[0].Ad() != "a-motor" {
		t.Fatalf("sıra %v", m)
	}
	p1, err := HepsiniPlanla(context.Background(), m, Girdi{})
	if err != nil {
		t.Fatal(err)
	}
	ozet := BirlesikOzet(p1)
	// Aynı canlı ve istenen durum aynı özeti verir; değer değişirse özet değişir.
	p2, _ := HepsiniPlanla(context.Background(), m, Girdi{})
	if BirlesikOzet(p2) != ozet {
		t.Fatal("aynı plan farklı özet")
	}
	a.ham = "x2"
	p3, _ := HepsiniPlanla(context.Background(), m, Girdi{})
	if BirlesikOzet(p3) == ozet {
		t.Fatal("değer değişti, özet aynı")
	}
	// Motor adı da özete girer (aynı ham, farklı motor).
	if (Plan{Motor: "a", Ham: []byte("x")}).Ozet() == (Plan{Motor: "b", Ham: []byte("x")}).Ozet() {
		t.Fatal("motor adı özette yok")
	}
	b.err = errors.New("tofu")
	if _, err := HepsiniPlanla(context.Background(), m, Girdi{}); err == nil {
		t.Fatal("eksik plan onaya gidebilirdi")
	}
	if _, err := HepsiniPlanla(context.Background(), nil, Girdi{}); err == nil {
		t.Fatal("motorsuz plan kabul edildi")
	}
	if (Plan{Motor: "a", Bos: true}).Ozet() == (Plan{Motor: "a"}).Ozet() {
		t.Fatal("boş olma özete girmiyor")
	}
	if d := (Plan{Motor: "a", Durdu: true}).Ozet(); d == (Plan{Motor: "a"}).Ozet() || d == (Plan{Motor: "a", Bos: true}).Ozet() {
		t.Fatal("durmuş olma özete girmiyor")
	}
	if a.uyg != 0 || b.uyg != 0 {
		t.Fatal("planlama uyguladı")
	}
}
