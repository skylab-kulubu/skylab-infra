package panelmodul

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func surum(no string) Surum {
	v := "sha-" + strings.Repeat(no, 7)
	return Surum{
		Satir: Satir{ID: "notify", Version: v, Entry: "/_mf/notify/" + v + "/remoteEntry.js", Integrity: "sha384-" + strings.Repeat(no, 64)},
		Ozet:  "sha256:" + strings.Repeat(no, 64),
	}
}

func bosDurum(s ...Surum) Durum {
	return Durum{Ortam: ortamlar[0], Kayit: Kayit{Modules: []Satir{}}, Surumler: s}
}

func surumler(d Durum) string {
	var l []string
	for _, s := range d.Surumler {
		l = append(l, s.Version[4:5])
	}
	k := "-"
	if len(d.Kayit.Modules) > 0 {
		k = d.Kayit.Modules[0].Version[4:5]
	}
	return strings.Join(l, "") + "/" + k
}

func bekle(t *testing.T, d Durum, istenen string) {
	t.Helper()
	if s := surumler(d); s != istenen {
		t.Fatalf("barındırılan/kayıtlı %s, istenen %s", s, istenen)
	}
}

func olmali(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Depodaki her ortam kurallara uyar ve compose.yml'si günceldir. Tanımsız ortam dizini olamaz.
func TestDepodakiDurum(t *testing.T) {
	for _, o := range ortamlar {
		d, err := Oku(".", o)
		olmali(t, err)
		olmali(t, d.ComposeGuncel("."))
	}
	kayitlar, err := filepath.Glob("*/modules.*.json")
	olmali(t, err)
	if len(kayitlar) != len(ortamlar) {
		t.Fatalf("tanımlı %d ortam var, kayıt dosyaları %v", len(ortamlar), kayitlar)
	}
}

func TestTerfiVeGeri(t *testing.T) {
	// Barındırılan ama hiç kaydedilmemiş sürüm, ilk terfiden sonra geri alma hedefi olmaz.
	d := bosDurum(surum("9"))
	olmali(t, d.Terfi(surum("1")))
	bekle(t, d, "1/1")
	if err := d.Geri("notify"); err == nil || !strings.Contains(err.Error(), "önceki kaydı yok") {
		t.Fatalf("ilk kayıttan geri alındı: %v", err)
	}
	bekle(t, d, "1/1")
	olmali(t, d.Terfi(surum("2")))
	bekle(t, d, "21/2")
	olmali(t, d.Terfi(surum("3")))
	bekle(t, d, "32/3")
	olmali(t, d.Geri("notify"))
	bekle(t, d, "32/2")
	if d.Geri("notify") == nil {
		t.Fatal("daha eski sürüm yokken geri alındı")
	}
	// Geri alınan sürüm değil, yüklü olan sürüm önceki sürüm olarak kalır.
	olmali(t, d.Terfi(surum("4")))
	bekle(t, d, "42/4")
	olmali(t, d.Kapat("notify"))
	bekle(t, d, "42/-")
	if d.Kapat("notify") == nil || d.Geri("notify") == nil {
		t.Fatal("kayıtta olmayan modül değiştirildi")
	}
	farkli := surum("4")
	farkli.Ozet = surum("5").Ozet
	if d.Terfi(farkli) == nil {
		t.Fatal("aynı sürüm başka özetle kabul edildi")
	}
	olmali(t, d.Terfi(surum("4")))
	bekle(t, d, "4/4")
	if d.Terfi(surum("4")) == nil {
		t.Fatal("kayıttaki sürüm yeniden terfi etti")
	}
}

func TestDenetleReddeder(t *testing.T) {
	for ad, boz := range map[string]func(*Durum){
		"barındırılmayan sürüm": func(d *Durum) { d.Kayit.Modules[0] = surum("2").Satir },
		"özeti farklı satır":    func(d *Durum) { d.Kayit.Modules[0].Integrity = surum("2").Integrity },
		"modül iki kez":         func(d *Durum) { d.Kayit.Modules = append(d.Kayit.Modules, d.Kayit.Modules[0]) },
		"sürüm iki kez":         func(d *Durum) { d.Surumler = append(d.Surumler, d.Surumler[0]) },
		"başka sürümün yolu":    func(d *Durum) { d.Surumler[0].Entry = surum("2").Entry },
		"tam olmayan özet":      func(d *Durum) { d.Surumler[0].Ozet = "sha256:1" },
		"etiketle imaj":         func(d *Durum) { d.Surumler[0].Ozet = "sandbox" },
		"kısa SHA-384":          func(d *Durum) { d.Surumler[0].Integrity = "sha384-1" },
		"SemVer":                func(d *Durum) { d.Surumler[0].Version = "v1.0.0" },
		"tanınmayan modül": func(d *Durum) {
			d.Surumler[0].ID = "baska"
			d.Surumler[0].Entry = "/_mf/baska/sha-1111111/remoteEntry.js"
		},
		"sonunda satır sonu olan": func(d *Durum) { d.Surumler[0].Version += "\n" },
	} {
		d := bosDurum()
		olmali(t, d.Terfi(surum("1")))
		boz(&d)
		if d.Denetle() == nil {
			t.Errorf("%s kabul edildi", ad)
		}
	}
}

// core yalnız şemadaki alanları kabul eder: kayda yazılan satır tam olarak onları taşır.
func TestKayitAlanlariSemayla(t *testing.T) {
	ham, err := json.Marshal(surum("1").Satir)
	olmali(t, err)
	var m map[string]string
	olmali(t, json.Unmarshal(ham, &m))
	if len(m) != len(semaDesenleri) {
		t.Fatalf("satırın alanları %v şemayla aynı değil", m)
	}
	for ad := range m {
		if semaDesenleri[ad] == nil {
			t.Errorf("şemada olmayan alan: %s", ad)
		}
	}
	for _, bozuk := range []string{`{"id":"notify","fazla":1}`, string(ham) + "{}", `{}`} {
		if _, err := AyristirSatir([]byte(bozuk)); err == nil {
			t.Errorf("kabul edildi: %s", bozuk)
		}
	}
}

func TestCompose(t *testing.T) {
	d := bosDurum()
	olmali(t, d.Terfi(surum("1")))
	olmali(t, d.Terfi(surum("2")))
	b, err := d.Compose()
	olmali(t, err)
	c := string(b)
	kayit, _ := json.Marshal(d.Kayit)
	for _, s := range []string{
		"image: " + surum("1").Imaj(), "image: " + surum("2").Imaj(),
		"PathPrefix(`/_mf/notify/sha-1111111/`)", "PathPrefix(`/_mf/notify/sha-2222222/`)", "PathPrefix(`/_mf/`)",
		"KAYIT: '" + string(kayit) + "'",
	} {
		if strings.Count(c, s+"\n") != 1 {
			t.Errorf("compose'ta bir kez geçmeli: %s", s)
		}
	}
	for _, l := range strings.Split(c, "\n") {
		if strings.Contains(l, " image: ") && !strings.Contains(l, "@sha256:") {
			t.Errorf("özetle sabit değil: %s", l)
		}
	}
}

func TestYazOku(t *testing.T) {
	kok := t.TempDir()
	olmali(t, os.Mkdir(filepath.Join(kok, "sandbox"), 0o755))
	d := bosDurum()
	olmali(t, d.Terfi(surum("1")))
	olmali(t, d.Yaz(kok))
	o, err := Oku(kok, d.Ortam)
	olmali(t, err)
	bekle(t, o, "1/1")
	olmali(t, o.ComposeGuncel(kok))
	olmali(t, o.Kapat("notify"))
	if o.ComposeGuncel(kok) == nil {
		t.Fatal("eski compose.yml güncel sayıldı")
	}
}
