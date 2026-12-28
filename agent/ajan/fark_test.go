package ajan

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/fark"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

// Gece ölçümü kayıt işlenirken başlamaz: o turda işlenen kayıt da, süren kayıt da canlı ayarı ara hâlde bırakabilir.
func TestFarkTopla(t *testing.T) {
	g, err := gunluk.Ac(filepath.Join(t.TempDir(), "gunluk"))
	if err != nil {
		t.Fatal(err)
	}
	simdi := time.Date(2026, 12, 29, 1, 0, 0, 0, time.UTC)
	basladi := make(chan bool, 9)
	a := &Ajan{Gunluk: g}
	a.farkTopla(t.Context(), nil) // toplayıcı kapalı
	a.Fark = &fark.Toplayici{Dosya: filepath.Join(t.TempDir(), "f.json"), Mesgul: func(context.Context) bool { return false },
		Yaz: func(...rapor.Satir) {}, Ayrinti: func(string, ...any) {}, Saat: func() time.Time { return simdi },
		Kaynaklar: []fark.Kaynak{{Ad: "a", Bak: func(context.Context) (fark.Sonuc, error) {
			basladi <- true
			return fark.Sonuc{Durum: fark.FarkYok}, nil
		}}}}
	a.farkTopla(t.Context(), nil)
	simdi = simdi.Add(4 * time.Hour) // 08.00 İstanbul
	a.farkTopla(t.Context(), []int64{7})
	k, err := g.Sahiplen(gunluk.Bilgi{ID: 7, Tur: politika.Plan, Kosu: 7, Deneme: 1, Kip: gunluk.KipGolge}, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.farkTopla(t.Context(), nil)
	time.Sleep(20 * time.Millisecond)
	if len(basladi) != 0 {
		t.Fatal("kayıt işlenirken ölçüm başladı")
	}
	if err := k.DurumYaz(gunluk.DurumBitti, "bitti"); err != nil {
		t.Fatal(err)
	}
	a.farkTopla(t.Context(), nil)
	select {
	case <-basladi:
	case <-time.After(5 * time.Second):
		t.Fatal("ölçüm başlamadı")
	}
}
