package github

import (
	"context"
	"maps"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/internal/sahtegithub"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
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

// Toplu yayın "hazırlık tamam" metnini birebir arar: satır biçimi ("hazirlik: GEÇTİ — …") kabul edilmez.
func TestHazirlikTamamYaz(t *testing.T) {
	gh := sahtegithub.Yeni(t)
	i := &Istemci{Taban: gh.URL, Sahip: "o", Depo: "r"}
	if err := i.HazirlikTamamYaz(t.Context(), 5); err != nil {
		t.Fatal(err)
	}
	if len(gh.Yazimlar) != 1 || gh.Yazimlar[0] != "POST /repos/o/r/deployments/5/statuses" ||
		gh.YazimGovdeleri[0] != `{"auto_inactive":false,"description":"hazırlık tamam","state":"in_progress"}` {
		t.Fatalf("%v %v", gh.Yazimlar, gh.YazimGovdeleri)
	}
}

// Ayar iş akışı açıklamayı ^plan [0-9a-f]{64}$ ile okur.
func TestPlanOzetiYaz(t *testing.T) {
	gh := sahtegithub.Yeni(t)
	i := &Istemci{Taban: gh.URL, Sahip: "o", Depo: "r"}
	ozet := strings.Repeat("0a", 32)
	for _, yanlis := range []string{"", ozet[1:], ozet + "\n", strings.ToUpper(ozet), "x" + ozet[1:]} {
		if err := i.PlanOzetiYaz(t.Context(), 5, yanlis); err == nil {
			t.Errorf("%q yazıldı", yanlis)
		}
	}
	if err := i.PlanOzetiYaz(t.Context(), 5, ozet); err != nil {
		t.Fatal(err)
	}
	if len(gh.YazimGovdeleri) != 1 || gh.YazimGovdeleri[0] != `{"auto_inactive":false,"description":"plan `+ozet+`","state":"success"}` {
		t.Fatalf("%v", gh.YazimGovdeleri)
	}
}

func TestCanliIzinleri(t *testing.T) {
	c := CanliIzinleri()
	yazan := map[string]string{}
	for ad, izin := range c {
		if izin != "read" {
			yazan[ad] = izin
		}
	}
	if !maps.Equal(yazan, map[string]string{"checks": "write", "deployments": "write"}) {
		t.Fatalf("yazma izinleri %v", yazan)
	}
	for ad := range GolgeIzinleri() {
		if c[ad] == "" {
			t.Errorf("canlı kipte %s okuması yok", ad)
		}
	}
}

func TestTeslimOku(t *testing.T) {
	d := func(kim, durum, aciklama string) DagitimDurumu {
		return DagitimDurumu{Durum: durum, Aciklama: aciklama, Olusturan: Kisi{Login: kim, Tur: "Bot"}}
	}
	ajan, yayin := politika.AjanBot, politika.YayinBot
	hazir, terfi := d(ajan, "in_progress", HazirlikTamam), d(yayin, "in_progress", TerfiTamam)
	kuyruk := d(ajan, "queued", "x")
	kisi := terfi
	kisi.Olusturan = Kisi{Login: yayin, Tur: "User"}
	for ad, tc := range map[string]struct {
		liste []DagitimDurumu // en yeni önce
		bek   Teslim
	}{
		"boş":                          {nil, Teslim{}},
		"hazırlıkta kilit bekleniyor":  {[]DagitimDurumu{kuyruk}, Teslim{Bekliyor: true}},
		"hazır":                        {[]DagitimDurumu{hazir, kuyruk}, Teslim{Hazir: true}},
		"terfi":                        {[]DagitimDurumu{terfi, hazir}, Teslim{Hazir: true, Terfi: true}},
		"terfiden sonra bekleniyor":    {[]DagitimDurumu{kuyruk, terfi, hazir, kuyruk}, Teslim{Hazir: true, Terfi: true, Bekliyor: true}},
		"bekleyip kapandı":             {[]DagitimDurumu{d(ajan, "success", "x"), kuyruk, terfi, hazir}, Teslim{Hazir: true, Terfi: true, Bekliyor: true, Kapandi: true}},
		"beklemeyi başkası yazmış":     {[]DagitimDurumu{d(yayin, "queued", "x"), terfi, hazir}, Teslim{Hazir: true, Terfi: true}},
		"hazırlıktan önceki terfi":     {[]DagitimDurumu{hazir, terfi}, Teslim{Hazir: true}},
		"terfiyi ajan yazmış":          {[]DagitimDurumu{d(ajan, "in_progress", TerfiTamam), hazir}, Teslim{Hazir: true}},
		"terfiyi bir kullanıcı yazmış": {[]DagitimDurumu{kisi, hazir}, Teslim{Hazir: true}},
		"başka metin":                  {[]DagitimDurumu{d(yayin, "in_progress", "terfi sürüyor"), hazir}, Teslim{Hazir: true}},
		"toplu yayın durdu":            {[]DagitimDurumu{d(yayin, "failure", ""), hazir}, Teslim{Hazir: true, Durdu: true}},
		"kapandı":                      {[]DagitimDurumu{d(ajan, "success", "x"), terfi, hazir}, Teslim{Hazir: true, Terfi: true, Kapandi: true}},
	} {
		if g := TeslimOku(tc.liste); g != tc.bek {
			t.Errorf("%s: %+v, beklenen %+v", ad, g, tc.bek)
		}
	}
}
