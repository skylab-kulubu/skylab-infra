package gunluk

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

func yeniGunluk(t *testing.T) (*Gunluk, *time.Time) {
	t.Helper()
	g, err := Ac(filepath.Join(t.TempDir(), "gunluk"))
	if err != nil {
		t.Fatal(err)
	}
	simdi := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	g.Saat = func() time.Time { return simdi }
	return g, &simdi
}

func bilgi(id int64) Bilgi {
	return Bilgi{ID: id, Tur: politika.Toplu, Ortam: "production", Kosu: 42, Deneme: 1, SHA: "a", Kip: "golge"}
}

func TestSahiplenAtomik(t *testing.T) {
	g, _ := yeniGunluk(t)
	k, err := g.Sahiplen(bilgi(1), []byte(`{"plan":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := g.DagitimIslendi(1); !b {
		t.Fatal("kayıt işlenmiş görünmüyor")
	}
	if b, _ := g.KosuIslendi(politika.Toplu, 42, 1); !b {
		t.Fatal("onay sahiplenilmedi")
	}
	if p, _ := k.Plan(); string(p) != `{"plan":1}` {
		t.Fatalf("plan %q", p)
	}
	// Aynı kayıt ikinci kez alınamaz; aynı onayı gösteren başka kayıt da alınamaz (ve reddedilmiş kalır).
	if _, err := g.Sahiplen(bilgi(1), nil); !errors.Is(err, ErrIslenmis) {
		t.Fatalf("aynı kayıt: %v", err)
	}
	if _, err := g.Sahiplen(bilgi(2), nil); !errors.Is(err, ErrIslenmis) {
		t.Fatalf("aynı onay: %v", err)
	}
	k2, _ := g.Kayit(2)
	if b, _ := k2.Bilgi(); b.Durum != DurumReddedildi {
		t.Fatalf("ikinci kayıt %q", b.Durum)
	}
	// Eşzamanlı sahiplenmede yalnız biri kazanır.
	var wg sync.WaitGroup
	kazanan := make(chan int64, 20)
	for i := int64(10); i < 30; i++ {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			b := bilgi(id)
			b.Kosu = 77
			if _, err := g.Sahiplen(b, nil); err == nil {
				kazanan <- id
			}
		}(i)
	}
	wg.Wait()
	close(kazanan)
	if len(kazanan) != 1 {
		t.Fatalf("%d kayıt aynı onayı aldı", len(kazanan))
	}
}

func TestIzinler(t *testing.T) {
	g, _ := yeniGunluk(t)
	k, _ := g.Sahiplen(bilgi(5), []byte("x"))
	_ = k.AdimYaz("a", SonucGecti, "")
	_ = filepath.Walk(g.Kok, func(yol string, fi os.FileInfo, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		bek := os.FileMode(0o600)
		if fi.IsDir() {
			bek = 0o700
		}
		if fi.Mode().Perm() != bek {
			t.Errorf("%s: %v", yol, fi.Mode().Perm())
		}
		return nil
	})
	// Başkalarına açık kök açılmaz.
	d := filepath.Join(t.TempDir(), "acik")
	_ = os.MkdirAll(d, 0o755)
	_ = os.Chmod(d, 0o755)
	if _, err := Ac(d); err == nil {
		t.Fatal("0755 kök açıldı")
	}
}

func TestAdimlarVeSuren(t *testing.T) {
	g, _ := yeniGunluk(t)
	k, _ := g.Sahiplen(bilgi(7), nil)
	_ = k.AdimYaz("dogrula", SonucGecti, "kayıt onaylı")
	_ = k.AdimYaz("hazirlik", SonucBekle, "gece-yedegi")
	_ = k.AdimYaz("hazirlik", SonucGecti, "")
	// Yarım yazılmış son satır yok sayılır.
	f, _ := os.OpenFile(filepath.Join(g.Kok, "7", "adimlar.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString(`{"adim":"uygula","son`)
	_ = f.Close()
	a, err := k.Adimlar()
	if err != nil || len(a) != 3 {
		t.Fatalf("%v %v", a, err)
	}
	if s, ok, _ := k.SonAdim("hazirlik"); !ok || s.Sonuc != SonucGecti {
		t.Fatalf("son adım %+v", s)
	}
	if ids, _ := g.Suren(); len(ids) != 1 || ids[0] != 7 {
		t.Fatalf("süren %v", ids)
	}
	_ = k.DurumYaz(DurumBitti, "")
	if ids, _ := g.Suren(); len(ids) != 0 {
		t.Fatalf("biten süren sayıldı %v", ids)
	}
}

func TestKurtarmaIsareti(t *testing.T) {
	g, _ := yeniGunluk(t)
	k, _ := g.Sahiplen(bilgi(8), nil)
	yol := filepath.Join(g.Kok, "8", "elle-kurtarildi")
	if _, ok, err := k.KurtarmaIsareti(); ok || err != nil {
		t.Fatal("işaret yokken var")
	}
	for _, d := range []string{"tamamlandi\n", "geri-donuldu"} {
		_ = os.WriteFile(yol, []byte(d), 0o600)
		if s, ok, err := k.KurtarmaIsareti(); !ok || err != nil || (s != KurtarmaTamamlandi && s != KurtarmaGeriDonuldu) {
			t.Fatalf("%q: %q %v %v", d, s, ok, err)
		}
	}
	_ = os.WriteFile(yol, []byte("belki"), 0o600)
	if _, _, err := k.KurtarmaIsareti(); err == nil {
		t.Fatal("bilinmeyen değer kabul edildi")
	}
	_ = os.Chmod(yol, 0o666)
	_ = os.WriteFile(yol, []byte("tamamlandi"), 0o666)
	_ = os.Chmod(yol, 0o666)
	if _, _, err := k.KurtarmaIsareti(); err == nil {
		t.Fatal("herkesin yazabildiği işaret kabul edildi")
	}
	_ = os.Remove(yol)
	_ = os.Symlink("/etc/hostname", yol)
	if _, _, err := k.KurtarmaIsareti(); err == nil {
		t.Fatal("sembolik bağ kabul edildi")
	}
}

func TestAyarPlani(t *testing.T) {
	g, _ := yeniGunluk(t)
	if _, _, ok, _ := g.AyarPlani(1, 1); ok {
		t.Fatal("yokken var")
	}
	p := AyarPlanKaydi{Ozet: "abc", Motorlar: []MotorPlani{{Motor: "tofu", Ozet: "def", Durdu: true}}, Satirlar: []rapor.Satir{rapor.Yeni("plan", "tofu", rapor.Bilgi, "değişir")}}
	if err := g.AyarPlaniYaz(1, 1, p); err != nil {
		t.Fatal(err)
	}
	if err := g.AyarPlaniYaz(1, 1, AyarPlanKaydi{Ozet: "baska"}); !errors.Is(err, ErrIslenmis) {
		t.Fatal("ayar planı üstüne yazıldı")
	}
	if l, _ := filepath.Glob(filepath.Join(g.Kok, "ayar-plan", "*")); len(l) != 1 {
		t.Fatalf("geçici dosya kaldı: %v", l)
	}
	if o, _, err := g.AyarPlaniOku(1, 1); err != nil || !slices.Equal(o.Motorlar, p.Motorlar) || !slices.Equal(o.Satirlar, p.Satirlar) {
		t.Fatalf("motorlar ve satırlar: %+v %v", o, err)
	}
	o, z, ok, err := g.AyarPlani(1, 1)
	if !ok || err != nil || o != "abc" || !z.Equal(time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("%q %v %v %v", o, z, ok, err)
	}
}

func TestSonra(t *testing.T) {
	g, simdi := yeniGunluk(t)
	k, _ := g.Sahiplen(bilgi(9), nil)
	bitis := *simdi
	if err := k.SonraEkle(bitis, []SonraTanim{{Urun: "skymail-frontend", Denetim: "dis-saglik", Saat: 6}, {Urun: "skymail-frontend", Denetim: "kosan-ozet", Saat: 24}}); err != nil {
		t.Fatal(err)
	}
	if h, _ := g.SonraHazir(bitis.Add(5 * time.Hour)); len(h) != 0 {
		t.Fatalf("zamanından önce hazır: %v", h)
	}
	h, _ := g.SonraHazir(bitis.Add(6 * time.Hour))
	if len(h) != 1 || h[0].Denetim != "dis-saglik" {
		t.Fatalf("hazır %v", h)
	}
	// Koşul henüz yok: bir gün sonraya kayar.
	*simdi = bitis.Add(6 * time.Hour)
	s, err := g.SonraSonuc(h[0], SonraKosulYok)
	if err != nil || s.Durum != SonraBekliyor || !s.Zaman.Equal(bitis.Add(30*time.Hour)) || s.Deneme != 1 {
		t.Fatalf("%+v %v", s, err)
	}
	if h, _ := g.SonraHazir(bitis.Add(29 * time.Hour)); len(h) != 1 || h[0].Denetim != "kosan-ozet" {
		t.Fatalf("kaymış iş erken hazır: %v", h)
	}
	h, _ = g.SonraHazir(bitis.Add(30 * time.Hour))
	if len(h) != 2 {
		t.Fatalf("hazır %v", h)
	}
	for _, x := range h {
		if _, err := g.SonraSonuc(x, SonraGecti); err != nil {
			t.Fatal(err)
		}
	}
	if h, _ := g.SonraHazir(bitis.Add(100 * time.Hour)); len(h) != 0 {
		t.Fatalf("biten iş yeniden hazır: %v", h)
	}
	// Yedi kez koşul yoksa düşer.
	k2, _ := g.Sahiplen(func() Bilgi { b := bilgi(10); b.Kosu = 43; return b }(), nil)
	_ = k2.SonraEkle(bitis, []SonraTanim{{Urun: "skymail-frontend", Denetim: "dis-saglik", Saat: 1}})
	is := SonraIs{Dagitim: 10, Sira: 0}
	for i := 0; i < SonraEnCokDeneme; i++ {
		is, _ = g.SonraSonuc(is, SonraKosulYok)
	}
	if is.Durum != SonraKaldi {
		t.Fatalf("yedi denemeden sonra %q", is.Durum)
	}
}

func TestYarimSahiplenmeOburleriniEngellemez(t *testing.T) {
	g, _ := yeniGunluk(t)
	_, _ = g.Sahiplen(bilgi(1), nil)
	// Eski bir sürümün ya da elle açılmış yarım dizini: kayit.json yok.
	_ = os.Mkdir(filepath.Join(g.Kok, "2"), 0o700)
	if ids, err := g.Suren(); err != nil || len(ids) != 1 || ids[0] != 1 {
		t.Fatalf("süren %v %v", ids, err)
	}
	if b, err := g.Bozuklar(); err != nil || len(b) != 1 || b[0] != 2 {
		t.Fatalf("bozuklar %v %v", b, err)
	}
	if _, err := g.SonraHazir(time.Now()); err != nil {
		t.Fatalf("sonra: %v", err)
	}
	// Geçici dizin kalıntısı (taşınmadan ölmüş ajan) sayılmaz.
	_ = os.Mkdir(filepath.Join(g.Kok, ".yeni-123"), 0o700)
	if ids, _ := g.Suren(); len(ids) != 1 {
		t.Fatalf("geçici dizin sayıldı %v", ids)
	}
}

func TestSahiplenmeTasimadanOnceOlduysa(t *testing.T) {
	g, _ := yeniGunluk(t)
	// Onay bu kayda verilmiş ama dizin taşınmadan ajan ölmüş: aynı kayıt yeniden alınabilir.
	_ = os.WriteFile(filepath.Join(g.Kok, "sahip", "toplu-42-1"), []byte("3\n"), 0o600)
	if _, err := g.Sahiplen(bilgi(3), nil); err != nil {
		t.Fatalf("kendi onayı: %v", err)
	}
	// Başka kaydın onayı: reddedilir.
	if _, err := g.Sahiplen(bilgi(4), nil); !errors.Is(err, ErrIslenmis) {
		t.Fatalf("başka kayıt: %v", err)
	}
}

func TestGeciciHataKaydiReddetmez(t *testing.T) {
	g, _ := yeniGunluk(t)
	sahip := filepath.Join(g.Kok, "sahip")
	_ = os.Chmod(sahip, 0o500)
	defer os.Chmod(sahip, 0o700)
	if os.Geteuid() == 0 {
		t.Skip("root izinleri atlar")
	}
	if _, err := g.Sahiplen(bilgi(5), nil); err == nil || errors.Is(err, ErrIslenmis) {
		t.Fatalf("geçici hata: %v", err)
	}
	if b, _ := g.DagitimIslendi(5); b {
		t.Fatal("geçici hatada kayıt işlenmiş sayıldı")
	}
	girdiler, _ := os.ReadDir(g.Kok)
	for _, e := range girdiler {
		if e.Name() != "sahip" && e.Name() != "ayar-plan" {
			t.Fatalf("geçici hatadan kalıntı: %s", e.Name())
		}
	}
	_ = os.Chmod(sahip, 0o700)
	if _, err := g.Sahiplen(bilgi(5), nil); err != nil {
		t.Fatalf("düzelince alınamadı: %v", err)
	}
}

func TestYarimSatirdanSonraEkleme(t *testing.T) {
	g, _ := yeniGunluk(t)
	k, _ := g.Sahiplen(bilgi(6), nil)
	_ = k.AdimYaz("a", SonucGecti, "")
	f, _ := os.OpenFile(filepath.Join(g.Kok, "6", "adimlar.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString(`{"adim":"b","sonuc":"bas`)
	_ = f.Close()
	_ = k.AdimYaz("b", SonucBasladi, "")
	if s, ok, _ := k.SonAdim("b"); !ok || s.Sonuc != SonucBasladi {
		t.Fatalf("yarım satırdan sonraki satır kayboldu: %+v %v", s, ok)
	}
	if a, _ := k.Adimlar(); len(a) != 2 {
		t.Fatalf("%v", a)
	}
}

func TestSonraBirKezYazilirVeIsaretliKayitAtlanir(t *testing.T) {
	g, simdi := yeniGunluk(t)
	k, _ := g.Sahiplen(bilgi(11), nil)
	bitis := *simdi
	tanim := []SonraTanim{{Urun: "skymail-frontend", Denetim: "dis-saglik", Saat: 1}}
	_ = k.SonraEkle(bitis, tanim)
	h, _ := g.SonraHazir(bitis.Add(time.Hour))
	s, _ := g.SonraSonuc(h[0], SonraKosulYok)
	_ = k.SonraEkle(bitis, tanim)
	if isler, _ := k.Sonra(); isler[0].Deneme != 1 || !isler[0].Zaman.Equal(s.Zaman) {
		t.Fatalf("ikinci ekleme sıfırladı: %+v", isler[0])
	}
	_ = os.WriteFile(filepath.Join(g.Kok, "11", "elle-kurtarildi"), []byte("tamamlandi"), 0o600)
	if h, _ := g.SonraHazir(bitis.Add(100 * time.Hour)); len(h) != 0 {
		t.Fatalf("elle kurtarılmış kaydın denetimi hazır: %v", h)
	}
}

func TestBosSahipDosyasiVeKip(t *testing.T) {
	g, _ := yeniGunluk(t)
	_ = os.WriteFile(filepath.Join(g.Kok, "sahip", "toplu-42-1"), nil, 0o600)
	_, err := g.Sahiplen(bilgi(12), nil)
	if err == nil || errors.Is(err, ErrIslenmis) {
		t.Fatalf("boş sahip dosyası: %v", err)
	}
	if b, _ := g.DagitimIslendi(12); b {
		t.Fatal("boş sahip dosyasında kayıt reddedilmiş yazıldı")
	}
	b := bilgi(13)
	b.Kosu, b.Kip = 99, "belki"
	if _, err := g.Sahiplen(b, nil); err == nil {
		t.Fatal("bilinmeyen kip kabul edildi")
	}
	// Taşınmadan kalmış geçici dizinler açılışta temizlenir.
	_ = os.Mkdir(filepath.Join(g.Kok, ".yeni-eski"), 0o700)
	if _, err := Ac(g.Kok); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(g.Kok, ".yeni-eski")); err == nil {
		t.Fatal("geçici dizin kaldı")
	}
}
