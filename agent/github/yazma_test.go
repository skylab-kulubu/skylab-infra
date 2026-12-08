package github

import (
	"context"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/internal/sahtegithub"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

func TestYazmaIzinliSatirlar(t *testing.T) {
	gh := sahtegithub.Yeni(t)
	i := &Istemci{Taban: gh.URL, Sahip: "o", Depo: "r"}
	ctx := context.Background()
	kotu := rapor.Satir{Adim: "dogrula", Urun: "skymail-frontend", Sonuc: rapor.Kaldi, Ileti: "dial tcp 192.0.2.7:3001"}
	if err := i.DurumYaz(ctx, 5, "failure", kotu); err != nil {
		t.Fatal(err)
	}
	dogrudan := rapor.Satir{Adim: "198.51.100.7", Urun: "ops@example.com", Sonuc: rapor.Kaldi}
	if err := i.KontrolYaz(ctx, strings.Repeat("a", 40), "ad 198.51.100.8", false, kotu, []rapor.Satir{kotu, dogrudan}); err != nil {
		t.Fatal(err)
	}
	if err := i.DurumYaz(ctx, 5, "approved", kotu); err == nil {
		t.Fatal("bilinmeyen durum yazıldı")
	}
	if gh.YazimSayisi() != 2 {
		t.Fatalf("yazımlar %v", gh.Yazimlar)
	}
	for _, g := range gh.YazimGovdeleri {
		if strings.Contains(g, "192.0.2.7") || strings.Contains(g, "198.51.100") || strings.Contains(g, "@") {
			t.Fatalf("public metne adres gitti: %s", g)
		}
	}
}
