package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/docker"
)

// Dolu hedef adres denetiminden önce reddedilmeli. Boş hedefte olağan
// doğrulama sürmeli. Adresli örnekte keşif kapalı ve günlük yolu geçersiz.
func TestGolgeYedekHedefi(t *testing.T) {
	const ret = "-tofu-yedek-hedefi yalnız -canli-ayar ile verilir"
	const adres = "-bao-adresi gerekli"
	const hedef = "ornek:ornek-kova/yansitma"
	for _, ornek := range []struct {
		ad   string
		args []string
		hata string
	}{
		{"varsayilan", []string{"calis"}, adres},
		{"bos", []string{"bir-kez", "-tofu-yedek-hedefi="}, adres},
		{"yalniz-ayar", []string{"calis", "-tofu-yedek-ayari", "ornek.conf"}, adres},
		{"olcum", []string{"dokploy-olc"}, adres},
		{"servis", []string{"calis", "-tofu-yedek-hedefi", hedef}, ret},
		{"adresli", []string{"calis", "-bao-adresi=http://bao.invalid", "-dokploy-adresi=http://dokploy.invalid",
			"-gunluk=", "-tofu-yedek-hedefi", hedef}, ret},
		{"yoklama", []string{"bir-kez", "-kip=golge", "-tofu-yedek-hedefi=" + hedef}, ret},
		{"bosluk", []string{"calis", "-tofu-yedek-hedefi", " "}, ret},
		{"kapali", []string{"calis", "-tofu=false", "-tofu-yedek-hedefi", hedef}, ret},
		{"yalniz-urun", []string{"calis", "-kip=canli", "-canli-urunler=skymail-frontend", "-tofu-yedek-hedefi", hedef}, ret},
		{"ayar", []string{"calis", "-kip=canli", "-canli-ayar", "-tofu-yedek-hedefi", hedef}, adres},
		{"olcum-hedef", []string{"dokploy-olc", "-tofu-yedek-hedefi", hedef}, ret},
		{"komut-yerine", []string{"-tofu-yedek-hedefi=" + hedef}, "bilinmeyen komut"},
		{"komut-yardim", []string{"-tofu-yedek-hedefi=" + hedef, "-h"}, "bilinmeyen komut"},
	} {
		t.Run(ornek.ad, func(t *testing.T) {
			if os.Getenv("GOLGE_YEDEK_TEST") == "1" {
				os.Args = append([]string{"skylab-deployer"}, ornek.args...)
				main()
				return
			}
			c := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestGolgeYedekHedefi$/^"+ornek.ad+"$")
			c.Env = []string{"GOLGE_YEDEK_TEST=1"}
			cikti, err := c.CombinedOutput()
			if err == nil || c.ProcessState == nil || c.ProcessState.ExitCode() != 1 {
				t.Fatalf("çıkış kodu 1 bekleniyordu: %v", err)
			}
			if string(cikti) != "skylab-deployer: "+ornek.hata+"\n" {
				t.Errorf("yalnız %q hatası bekleniyordu", ornek.hata)
			}
		})
	}
}

// Canlı kip iki anahtarın ikisini de ister ve ikisi de varsayılan kapalıdır. Eksik ya da yanlış ayarda ajan başlamaz.
func TestKipAnahtarlari(t *testing.T) {
	for _, o := range []struct {
		komut, kip, urunler, hata string
		acik                      []string
	}{
		{"calis", "golge", "", "", nil},
		{"calis", "canli", "skymail-frontend", "", []string{"skymail-frontend"}},
		{"bir-kez", "canli", " skymail-frontend , skymail-frontend,", "", []string{"skymail-frontend"}},
		{"calis", "canli", "", "gölge", nil},
		{"calis", "canli", " , ", "gölge", nil},
		{"calis", "golge", "skymail-frontend", "gölge", nil},
		{"calis", "canli", "core-backend", "açılamayan", nil},
		{"calis", "canli", "skymail-frontend,core-backend", "açılamayan", nil},
		{"calis", "", "", "golge ya da canli", nil},
		{"calis", "CANLI", "skymail-frontend", "golge ya da canli", nil},
		{"dokploy-olc", "canli", "skymail-frontend", "ölçüm", nil},
		{"gece-farki", "canli", "skymail-frontend", "ölçüm", nil},
		{"gece-farki", "golge", "", "", nil},
	} {
		acik, err := kipDenetle(o.komut, ayar{kip: o.kip, canliUrunler: o.urunler})
		if !slices.Equal(acik, o.acik) || (err == nil) != (o.hata == "") || err != nil && !strings.Contains(err.Error(), o.hata) {
			t.Errorf("%+v: %v %v", o, acik, err)
		}
	}
	for _, u := range []string{"skynotify-frontend", "core-frontend", "account-center", "keycloak"} {
		if _, err := kipDenetle("calis", ayar{kip: "canli", canliUrunler: u}); err == nil {
			t.Errorf("%s canlı kipe açılabiliyor", u)
		}
	}
}

// Issue yazımı ayrı anahtardır: toplayıcı onsuz da açılır, gölge kipte ya da toplayıcı kapalıyken verilmez.
func TestGeceFarkiAnahtari(t *testing.T) {
	for _, o := range []struct {
		kip         string
		fark, issue bool
		gecer       bool
	}{
		{"golge", true, false, true}, {"canli", true, false, true}, {"canli", true, true, true},
		{"golge", true, true, false}, {"canli", false, true, false},
	} {
		a := ayar{kip: o.kip, geceFarki: o.fark, geceFarkiIssue: o.issue}
		if o.kip == "canli" {
			a.canliUrunler = "skymail-frontend"
		}
		if _, err := kipDenetle("calis", a); (err == nil) != o.gecer {
			t.Errorf("%+v: %v", o, err)
		}
	}
}

// Sunucudaki sihirbazlar bu satırları birebir arar (canlıya alma, kurulum ve yükseltme): bulamayan sihirbaz ajanı gölgeye
// döndürür. Metin değişmez, yeni bilgi yalnız sona eklenir.
func TestBaslangicMetni(t *testing.T) {
	for _, d := range []struct {
		canli       bool
		urunler     []string
		ayar, gorev bool
		bek         string
	}{
		{false, nil, false, false, "gölge kipte başladı (yazım yok)"},
		{true, []string{"skymail-frontend"}, false, false, "canlı kipte başladı (yazılabilen ürünler: skymail-frontend)"},
		{true, []string{"a", "b"}, false, false, "canlı kipte başladı (yazılabilen ürünler: a, b)"},
		{true, []string{"skymail-frontend"}, true, false, "canlı kipte başladı (yazılabilen ürünler: skymail-frontend); ayar planını uygular"},
		{true, nil, true, false, "canlı kipte başladı (yazılabilen ürünler: yok); ayar planını uygular"},
		{true, nil, false, true, "canlı kipte başladı (yazılabilen ürünler: yok); onaylı görevleri koşar"},
		{true, []string{"skymail-frontend"}, true, true, "canlı kipte başladı (yazılabilen ürünler: skymail-frontend); ayar planını uygular; onaylı görevleri koşar"},
	} {
		if m := baslangicMetni(d.canli, d.urunler, d.ayar, d.gorev); m != d.bek {
			t.Errorf("%q, beklenen %q", m, d.bek)
		}
	}
}

// Görev anahtarı ayrıdır: tek başına canlı kipi açar, ürün ya da ayar açmaz; gölge kipte verilemez.
func TestGorevAnahtari(t *testing.T) {
	if l, err := kipDenetle("calis", ayar{kip: "canli", canliGorev: true}); err != nil || len(l) != 0 {
		t.Errorf("tek başına açılmalı: %v, %v", l, err)
	}
	if _, err := kipDenetle("calis", ayar{kip: "golge", canliGorev: true}); err == nil || !strings.Contains(err.Error(), "gölge") {
		t.Errorf("gölgede kabul edildi: %v", err)
	}
}

// Ayar anahtarı ayrıdır: tek başına canlı kipi açar ve ürün açmaz; state'in yedek hedefi olmadan açılmaz.
func TestAyarAnahtari(t *testing.T) {
	const hedef = "ornek:ornek-kova/state"
	tam := ayar{kip: "canli", canliAyar: true, tofu: true, tofuYedekHedefi: hedef}
	if l, err := kipDenetle("calis", tam); err != nil || len(l) != 0 {
		t.Errorf("ürünsüz açılmalı: %v, %v", l, err)
	}
	for _, o := range []struct {
		hata string
		boz  func(a *ayar)
	}{
		{"gölge", func(a *ayar) { a.kip = "golge" }},
		{"-tofu kapalıyken", func(a *ayar) { a.tofu = false }},
		{"-tofu-yedek-hedefi gerekli", func(a *ayar) { a.tofuYedekHedefi = "" }},
		{"-tofu-yedek-hedefi gerekli", func(a *ayar) { a.tofuYedekHedefi = "/yerel/dizin" }},
	} {
		a := tam
		o.boz(&a)
		if _, err := kipDenetle("calis", a); err == nil || !strings.Contains(err.Error(), o.hata) {
			t.Errorf("%q beklenirken: %v", o.hata, err)
		}
	}
	if _, err := kipDenetle("dokploy-olc", tam); err == nil {
		t.Error("ölçüm canlı kipte koşmamalı")
	}
}

// Sunucudaki betikler bu çıktıyı satır satır, bütün olarak karşılaştırır: biçim, sıra ve çıkış kodları sözleşmedir. Komut
// ortamsız bir süreçte koşar: hiçbir ayar, sır ya da servis istemez.
func TestUrunler(t *testing.T) {
	if fazla, var_ := os.LookupEnv("URUNLER_TEST"); var_ {
		os.Args = append([]string{"skylab-deployer", "urunler"}, strings.Fields(fazla)...)
		main()
		return
	}
	liste := "skymail-frontend|production|yok\nskynotify-backend|production|acilista\n" +
		"core-backend|production|acilista\naccount-center|production|ayri-is\nskynotify-frontend|production|yok\nskymail-backend|production|acilista\n"
	for _, o := range []struct {
		fazla, cikti, hata string
		kod                int
	}{
		{"", liste, "", 0},
		{"skynotify-backend", "", "skylab-deployer: urunler seçenek almaz\n", 64},
		{"-h", "", "skylab-deployer: urunler seçenek almaz\n", 64},
	} {
		c := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestUrunler$")
		c.Env = []string{"URUNLER_TEST=" + o.fazla}
		var cikti, hata bytes.Buffer
		c.Stdout, c.Stderr = &cikti, &hata
		if err := c.Run(); err != nil && c.ProcessState == nil {
			t.Fatal(err)
		}
		if kod := c.ProcessState.ExitCode(); kod != o.kod || cikti.String() != o.cikti || hata.String() != o.hata {
			t.Errorf("%q: çıkış %d\n%s%s", o.fazla, kod, cikti.String(), hata.String())
		}
	}
	oku, yaz := io.Pipe()
	_ = oku.Close()
	var hata bytes.Buffer
	if kod := urunler(nil, yaz, &hata); kod != 1 || hata.Len() == 0 {
		t.Errorf("yazılamayan liste %d koduyla bitti", kod)
	}
}

func TestDokployAdresi(t *testing.T) {
	var port, kesif, anahtar, istek atomic.Int32
	dk := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kesif.Add(1)
		if r.URL.Path != "/services/dokploy" || r.Header.Get("x-api-key") != "" {
			t.Error("Docker sorgusunun hedefi veya başlığı yanlış")
		}
		fmt.Fprintf(w, `{"Spec":{"Name":"dokploy"},"Endpoint":{"Ports":[{"Protocol":"tcp","TargetPort":3000,"PublishedPort":%d}]}}`, port.Load())
	}))
	defer dk.Close()
	dp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		istek.Add(1)
		if r.Header.Get("x-api-key") != "deneme" || r.URL.Path != "/api/project.all" {
			t.Error("Dokploy isteği beklenenden farklı")
		}
		fmt.Fprint(w, "[]")
	}))
	defer dp.Close()
	ctx := t.Context()
	d := &docker.Istemci{Taban: dk.URL}
	var degistir bool
	oku := func(context.Context, bool) (string, error) {
		anahtar.Add(1)
		if degistir {
			port.Store(0)
		}
		return "deneme", nil
	}
	// Yönetici adresi açıkça verdiyse keşif yapılmaz.
	sabit, err := dokployIstemcisi(ctx, dp.URL, d, oku)
	if err != nil || sabit.Ulasilabilir(ctx) != nil || kesif.Load() != 0 || istek.Load() != 1 {
		t.Fatal("açık Dokploy adresi kullanılmadı")
	}
	if _, err := dokployIstemcisi(ctx, "", d, oku); err == nil || anahtar.Load() != 1 {
		t.Fatal("geçersiz portta durmadı")
	}
	port.Store(int32(dp.Listener.Addr().(*net.TCPAddr).Port))
	otomatik, err := dokployIstemcisi(ctx, "", d, oku)
	if err != nil || otomatik.Taban != dp.URL || otomatik.Ulasilabilir(ctx) != nil || istek.Load() != 2 {
		t.Fatal("doğrulanan yerel adrese ulaşılamadı")
	}
	iptal, dur := context.WithCancel(ctx)
	dur()
	sureDoldu, birak := context.WithDeadline(ctx, time.Time{})
	defer birak()
	for _, c := range []context.Context{iptal, sureDoldu} {
		if _, err := dokployIstemcisi(c, "", d, oku); !errors.Is(err, c.Err()) {
			t.Error("keşif kesildiğinde bağlam hatası kayboldu")
		}
		if err := otomatik.Ulasilabilir(c); !errors.Is(err, c.Err()) {
			t.Error("port denetimi kesildiğinde bağlam hatası kayboldu")
		}
	}
	// Ajan çalışırken port değişirse eski adres hâlâ yanıt verse bile kullanılmamalı.
	port.Store(port.Load()%65535 + 1)
	if err := otomatik.Ulasilabilir(ctx); err == nil {
		t.Fatal("eski hedef kullanıldı")
	}
	// Sağlayıcı vekili de aynı anahtar işlevini çağırır.
	if _, err := otomatik.Anahtar(ctx, true); err == nil || anahtar.Load() != 2 || istek.Load() != 2 {
		t.Fatal("hedef değişince anahtar alındı veya istek gönderildi")
	}
	// OpenBao yanıtı beklenirken eşleme kaybolabilir.
	port.Store(int32(dp.Listener.Addr().(*net.TCPAddr).Port))
	degistir = true
	if err := otomatik.Ulasilabilir(ctx); err == nil || istek.Load() != 2 {
		t.Fatal("anahtar alınırken kaybolan hedefe istek gönderildi")
	}
}

// Komutun gerçek sinyal ve çıkış yolunu ayrı süreçte, herhangi bir hizmete bağlanmadan sınar.
func TestOlcumIptalCikisi(t *testing.T) {
	if komut := os.Getenv("OLCUM_TEST_KOMUTU"); komut != "" {
		os.Args = []string{"skylab-deployer", komut}
		komutSatiri(func(ctx context.Context, _ string, _ ayar, _ io.Writer) error {
			durum := os.Getenv("OLCUM_TEST_DURUMU")
			if durum == "tamam" {
				return nil
			}
			if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
				os.Exit(90)
			}
			select {
			case <-ctx.Done():
				switch durum {
				case "yazım hatası":
					return errors.Join(ctx.Err(), errors.New("örnek rapor hatası"))
				case "geç iptal":
					return nil
				}
				return ctx.Err()
			case <-time.After(5 * time.Second):
				os.Exit(91)
				return nil
			}
		})
		return
	}
	for _, ornek := range []struct {
		komut, durum string
		kod          int
	}{
		{"dokploy-olc", "iptal", 1},
		{"dokploy-olc", "yazım hatası", 1},
		{"dokploy-olc", "geç iptal", 1},
		{"dokploy-olc", "tamam", 0},
		{"calis", "iptal", 0},
		{"bir-kez", "iptal", 0},
	} {
		c := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestOlcumIptalCikisi$")
		c.Env = []string{"OLCUM_TEST_KOMUTU=" + ornek.komut, "OLCUM_TEST_DURUMU=" + ornek.durum}
		var hata bytes.Buffer
		c.Stderr = &hata
		if err := c.Run(); err != nil && c.ProcessState == nil {
			t.Fatal(err)
		}
		if kod := c.ProcessState.ExitCode(); kod != ornek.kod {
			t.Errorf("%s %s: çıkış %d, beklenen %d", ornek.komut, ornek.durum, kod, ornek.kod)
		}
		if ornek.kod == 1 && hata.String() != "skylab-deployer: ölçüm iptal edildi, raporu kullanmayın\n" {
			t.Errorf("%s: iptal mesajı eksik veya hata ayrıntısı sızdı", ornek.durum)
		}
	}
}

// Katalogdaki veritabanı production kabında aranır; katalogda olmayan için hiçbir kaba bakılmaz.
func TestPostgresKabiSecimi(t *testing.T) {
	aranan := ""
	kap := postgresKabi(func(_ context.Context, onek string) (string, error) { aranan = onek; return "kap-1", nil })
	if id, err := kap(t.Context(), "skynotify"); id != "kap-1" || err != nil || aranan != "sky-lab-production-postgres-" {
		t.Fatalf("%q %q %v", id, aranan, err)
	}
	aranan = ""
	if id, err := kap(t.Context(), "bilinmeyen"); id != "" || err == nil || aranan != "" {
		t.Fatalf("bilinmeyen veritabanı: %q %q %v", id, aranan, err)
	}
}
