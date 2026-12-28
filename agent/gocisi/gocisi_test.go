package gocisi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/skylab-kulubu/skylab-infra/agent/docker"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

const (
	ozet      = "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	eskiGizli = "uygulamanin-parolasi"
	yeniGizli = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
	sunucuAdi = "pg-ic-ad"
	tamamdir  = `{"event":"migrations","ok":true,"version":"20261228110000"}` + "\n"
	kapAdi    = "skylab-goc-skynotify-backend"
)

func urun() politika.Urun {
	u, _ := politika.UrunBul("skynotify-backend")
	u.Veritabani.Duzen = politika.GocAyriIs
	return u
}

// parola testin bildiği bir değeri taşıyan parolaymış; gerçeğini yalnız veritabani paketi üretir.
func parola(s string) (p veritabani.Parola) {
	*(**string)(unsafe.Pointer(&p)) = &s
	return p
}

func giris() veritabani.SahipGirisi {
	return veritabani.SahipGirisi{Rol: "skynotify_owner", Veritabani: "skynotify", Parola: parola(yeniGizli)}
}

// dunya içinde en çok bir göç kabı olan Docker'dır. Saat yalnız kaba bakılınca ilerler.
type dunya struct {
	t      *testing.T
	k      *Kosucu
	simdi  time.Time
	kap    docker.KapDurumu
	bitis  time.Time // koşan kabın biteceği an
	gorev  docker.GorevKabi
	komut  [][]string // koşan docker komutları
	ortam  string     // kaba verilen ortam dosyasının içi
	gunluk strings.Builder

	sure                 time.Duration // göçün süresi
	kod                  int
	cikti                string
	gorevHata, kapHata   error
	runHata, logHata     error
	acilmaz, kalir, ucar bool   // run: kap hiç başlamaz; rm silemez; kap kendiliğinden kaybolur
	bakinca              func() // koşan kaba her bakışta
}

func yeni(t *testing.T) *dunya {
	d := &dunya{t: t, simdi: time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC), sure: 30 * time.Second, cikti: "göç 1\n" + tamamdir,
		gorev: docker.GorevKabi{ID: "k1", Deger: "postgresql://skynotify_a:" + eskiGizli + "@" + sunucuAdi + ":5432/skynotify?sslmode=disable"}}
	d.k = &Kosucu{Docker: d, Komut: d.kos, Dizin: filepath.Join(t.TempDir(), "calisma"), Aralik: time.Nanosecond, Saat: func() time.Time { return d.simdi },
		Ayrinti: func(f string, a ...any) { fmt.Fprintf(&d.gunluk, f+"\n", a...) }}
	return d
}

func (d *dunya) GorevKabi(_ context.Context, servis, ad string) (docker.GorevKabi, error) {
	if servis != urun().Uygulama || ad != "DATABASE_URL" {
		d.t.Errorf("okunan %s %s", servis, ad)
	}
	return d.gorev, d.gorevHata
}

func (d *dunya) KapDurumu(_ context.Context, ad string) (docker.KapDurumu, error) {
	if ad != kapAdi {
		d.t.Errorf("bakılan kap %q", ad)
	}
	if d.kap.Kosuyor() {
		if l, _ := os.ReadDir(d.k.Dizin); len(l) != 0 {
			d.t.Errorf("kap koşarken ortam dosyası duruyor: %v", l)
		}
		d.simdi = d.simdi.Add(10 * time.Second)
		if d.bakinca != nil {
			d.bakinca()
		}
		if !d.simdi.Before(d.bitis) {
			if d.kap.Durum, d.kap.CikisKodu = "exited", d.kod; d.ucar {
				d.kap = docker.KapDurumu{}
			}
		}
	}
	return d.kap, d.kapHata
}

func (d *dunya) baslat() {
	d.kap, d.bitis = docker.KapDurumu{Durum: "running", Basladigi: d.simdi}, d.simdi.Add(d.sure)
}

func (d *dunya) kos(ctx context.Context, argv []string, girdi io.Reader, cikti, hata io.Writer) error {
	d.komut = append(d.komut, argv)
	if _, var_ := ctx.Deadline(); !var_ || girdi != nil || argv[0] != "docker" {
		d.t.Errorf("süresiz ya da beklenmeyen komut %q", argv)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	switch argv[1] {
	case "pull":
		return d.runHata
	case "rm":
		if !d.kalir {
			d.kap = docker.KapDurumu{}
		}
	case "logs":
		fmt.Fprint(cikti, d.cikti)
		fmt.Fprintf(hata, "bağlanılıyor: %s\nparola %s\nsunucu %s\n", strings.TrimPrefix(d.ortam, "DATABASE_MIGRATIONS_URL="), yeniGizli, sunucuAdi)
		return d.logHata
	case "run":
		if d.kap.Var() {
			d.t.Error("ikinci göç kabı")
		}
		yol := argv[slices.Index(argv, "--env-file")+1]
		b, err := os.ReadFile(yol)
		fi, err2 := os.Stat(yol)
		di, err3 := os.Stat(filepath.Dir(yol))
		if err := errors.Join(err, err2, err3); err != nil {
			d.t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 || di.Mode().Perm() != 0o700 {
			d.t.Errorf("ortam dosyası %v, dizini %v", fi.Mode(), di.Mode())
		}
		d.ortam = string(b)
		if d.acilmaz {
			d.kap = docker.KapDurumu{Durum: "created", CikisKodu: 127}
		} else {
			d.baslat()
		}
		if d.runHata != nil {
			fmt.Fprintf(hata, "docker: %s", d.ortam)
		}
		return d.runHata
	default:
		d.t.Errorf("beklenmeyen komut %q", argv)
	}
	return nil
}

// altlar koşan alt komutlardır.
func (d *dunya) altlar() string {
	var l []string
	for _, x := range d.komut {
		l = append(l, x[1])
	}
	return strings.Join(l, " ")
}

// temiz adresin, parolaların ve sunucunun adının kabın kendisinden başka hiçbir yere yazılmadığını denetler.
func (d *dunya) temiz(err error) {
	d.t.Helper()
	metin := d.gunluk.String() + fmt.Sprintf("%v %+v %#v", err, err, err)
	for _, x := range d.komut {
		metin += strings.Join(x, " ")
	}
	for _, gizli := range []string{eskiGizli, yeniGizli, sunucuAdi, "postgresql://"} {
		if strings.Contains(metin, gizli) {
			d.t.Errorf("%q sızdı:\n%s", gizli, metin)
		}
	}
	if l, _ := os.ReadDir(d.k.Dizin); len(l) != 0 {
		d.t.Errorf("ortam dosyası kaldı: %v", l)
	}
}

func bekHata(t *testing.T, err error, metin string, belirsiz bool) {
	t.Helper()
	if metin == "" {
		if err != nil {
			t.Errorf("hata %v", err)
		}
		return
	}
	var h *Hata
	if !errors.As(err, &h) || !strings.Contains(h.Neden, metin) || h.Belirsiz != belirsiz {
		t.Errorf("hata %v (%+v), beklenen %q belirsiz %v", err, h, metin, belirsiz)
	}
}

func TestKos(t *testing.T) {
	d := yeni(t)
	d.gorev.Deger = "postgresql://skynotify_a:" + eskiGizli + "@" + sunucuAdi + ":5432/skynotify?sslmode=verify-full&sslrootcert=/etc/kok/ca.crt"
	d.gorev.Baglar = []docker.Bag{{Tur: "bind", Kaynak: "/baska", Hedef: "/etc/koku"}, {Tur: "bind", Kaynak: "/srv/kok", Hedef: "/etc/kok"}}
	if err := d.k.Kos(t.Context(), urun(), ozet, giris()); err != nil {
		t.Fatal(err)
	}
	if bek := "DATABASE_MIGRATIONS_URL=postgresql://skynotify_owner:" + yeniGizli + "@" + sunucuAdi + ":5432/skynotify?sslmode=verify-full&sslrootcert=/etc/kok/ca.crt\n"; d.ortam != bek {
		t.Errorf("ortam %q", d.ortam)
	}
	bek := []string{"docker", "run", "-d", "--pull", "never", "--name", kapAdi, "--network", "container:k1", "--env-file", filepath.Join(d.k.Dizin, "goc-skynotify-backend.env"),
		"--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--log-driver", "json-file", "--log-opt", "max-size=1m",
		"--mount", "type=bind,source=/srv/kok,target=/etc/kok,readonly", "ghcr.io/skylab-kulubu/skynotify-backend@" + ozet, "./skynotify-backend", "migrate"}
	if !slices.Equal(d.komut[0], bek) {
		t.Errorf("komut %q\nbeklenen %q", d.komut[0], bek)
	}
	if d.altlar() != "run logs rm" || d.kap.Var() {
		t.Errorf("%s, kap %+v", d.altlar(), d.kap)
	}
	if !strings.Contains(d.gunluk.String(), "göç 1") {
		t.Error("göç komutunun çıktısı günlükte yok")
	}
	d.temiz(nil)
}

func TestKosSonuclari(t *testing.T) {
	for ad, tc := range map[string]struct {
		boz      func(d *dunya)
		metin    string
		belirsiz bool
		altlar   string
	}{
		"başarı":                     {func(*dunya) {}, "", false, "run logs rm"},
		"çıkış 1":                    {func(d *dunya) { d.kod = 1 }, "1 koduyla bitti", false, "run logs rm"},
		"çıkış 0, rapor yok":         {func(d *dunya) { d.cikti = "bitti\n" }, "son satırında söylemedi", false, "run logs rm"},
		"çıkış 0, çıktı boş":         {func(d *dunya) { d.cikti = "" }, "son satırında söylemedi", false, "run logs rm"},
		"çıkış 0, rapor ok değil":    {func(d *dunya) { d.cikti = `{"event":"migrations","ok":false}` }, "son satırında söylemedi", false, "run logs rm"},
		"çıkış 0, rapor sonda değil": {func(d *dunya) { d.cikti = tamamdir + "panic: x\n" }, "son satırında söylemedi", false, "run logs rm"},
		"çıkış 0, çıktı okunamadı":   {func(d *dunya) { d.logHata = errors.New("x") }, "çıktısı okunamadı", true, "run logs rm"},
		"süre aşımı":                 {func(d *dunya) { d.sure = time.Hour }, "süresinde bitmedi", false, "run logs rm"},
		"süre aşımı, silinemiyor":    {func(d *dunya) { d.sure, d.kalir = time.Hour, true }, "silinemedi", true, "run logs rm"},
		"kap kayboldu":               {func(d *dunya) { d.ucar = true }, "nasıl bittiği bilinmiyor", true, "run"},
		"kap açılamadı":              {func(d *dunya) { d.acilmaz, d.runHata = true, errors.New("exit status 127") }, "göç kabı açılamadı", true, "run rm"},
		// docker komutu birimle birlikte kesilmiş, kap açılmış: iş sürer.
		"docker komutu kesildi":     {func(d *dunya) { d.runHata = errors.New("signal: terminated") }, "", false, "run logs rm"},
		"bitmiş eski kap":           {func(d *dunya) { d.kap = docker.KapDurumu{Durum: "exited", Basladigi: d.simdi} }, "", false, "rm run logs rm"},
		"bitmiş kap silinemiyor":    {func(d *dunya) { d.kap.Durum, d.kalir = "exited", true }, "silinemedi", true, "rm"},
		"aynı adlı kap koşuyor":     {func(d *dunya) { d.baslat() }, "hâlâ koşuyor", true, ""},
		"kap okunamıyor":            {func(d *dunya) { d.kapHata = errors.New("x") }, "okunamadı", true, ""},
		"uygulamanın kabı yok":      {func(d *dunya) { d.gorevHata = errors.New("x") }, "koşan kabı", true, ""},
		"son silme düşse de başarı": {func(d *dunya) { d.kalir = true }, "", false, "run logs rm"},
	} {
		t.Run(ad, func(t *testing.T) {
			d := yeni(t)
			tc.boz(d)
			bas := d.simdi
			err := d.k.Kos(t.Context(), urun(), ozet, giris())
			bekHata(t, err, tc.metin, tc.belirsiz)
			if d.altlar() != tc.altlar {
				t.Errorf("komutlar %q, beklenen %q", d.altlar(), tc.altlar)
			}
			if g := d.simdi.Sub(bas); g > veritabani.EnUzunGoc+time.Minute {
				t.Errorf("%s beklendi", g)
			}
			d.temiz(err)
		})
	}
	d := yeni(t)
	bekHata(t, d.k.Kos(t.Context(), urun(), ozet, veritabani.SahipGirisi{Rol: "skynotify_owner"}), "parolası yok", true)
	if len(d.komut) != 0 {
		t.Error(d.altlar())
	}
}

// Ajan dururken başlamış göç kesilmez, sonuna dek beklenir; başlamamış iş hiç başlamaz.
func TestKosAjanDururken(t *testing.T) {
	d := yeni(t)
	d.sure = 5 * time.Minute
	ctx, iptal := context.WithCancel(t.Context())
	d.bakinca = iptal
	if err := d.k.Kos(ctx, urun(), ozet, giris()); err != nil || d.altlar() != "run logs rm" || ctx.Err() == nil {
		t.Errorf("%v %s", err, d.altlar())
	}
	d.temiz(nil)

	d = yeni(t)
	err := d.k.Kos(ctx, urun(), ozet, giris())
	bekHata(t, err, "önce durduruldu", true)
	if d.altlar() != "" {
		t.Error(d.altlar())
	}
	d.temiz(err)
}

// Ajan iş sürerken ölmüş: aynı kap bulunur ve beklenir, ikincisi açılmaz, sonucu okunur.
func TestTopla(t *testing.T) {
	for ad, tc := range map[string]struct {
		boz      func(d *dunya)
		metin    string
		belirsiz bool
		altlar   string
		enCok    time.Duration
	}{
		"koşuyor, başarıyla bitiyor": {func(d *dunya) { d.baslat() }, "", false, "logs rm", time.Minute},
		"koşuyor, düşüyor":           {func(d *dunya) { d.kod = 2; d.baslat() }, "2 koduyla bitti", false, "logs rm", time.Minute},
		"bitmiş":                     {func(d *dunya) { d.kap = docker.KapDurumu{Durum: "exited", Basladigi: d.simdi.Add(-time.Hour)} }, "", false, "logs rm", 0},
		"bitmiş, düşmüş":             {func(d *dunya) { d.kap = docker.KapDurumu{Durum: "exited", Basladigi: d.simdi, CikisKodu: 137} }, "137 koduyla", false, "logs rm", 0},
		"kap yok":                    {func(*dunya) {}, "nasıl bittiği bilinmiyor", true, "", 0},
		"hiç başlamamış":             {func(d *dunya) { d.kap.Durum = "created" }, "hiç başlamamış", true, "rm", 0},
		// Süre kabın başladığı andan sayılır, ajanın açıldığı andan değil.
		"süresi doluyor": {func(d *dunya) { d.sure = time.Hour; d.baslat(); d.kap.Basladigi = d.simdi.Add(-14 * time.Minute) }, "süresinde bitmedi", false, "logs rm", 2 * time.Minute},
	} {
		t.Run(ad, func(t *testing.T) {
			d := yeni(t)
			if err := errors.Join(os.Mkdir(d.k.Dizin, 0o700), os.WriteFile(d.k.ortamDosyasi("skynotify-backend"), []byte(yeniGizli), 0o600)); err != nil {
				t.Fatal(err)
			}
			d.ortam = "DATABASE_MIGRATIONS_URL=postgresql://skynotify_owner:" + yeniGizli + "@" + sunucuAdi + ":5432/skynotify"
			tc.boz(d)
			bas := d.simdi
			err := d.k.Topla(t.Context(), urun())
			bekHata(t, err, tc.metin, tc.belirsiz)
			if d.altlar() != tc.altlar || d.simdi.Sub(bas) > tc.enCok {
				t.Errorf("komutlar %q, beklenen %q; %s beklendi", d.altlar(), tc.altlar, d.simdi.Sub(bas))
			}
			d.temiz(err)
		})
	}
	// Ajan yeniden duruyor: kaba dokunulmaz.
	d := yeni(t)
	d.sure = 5 * time.Minute
	d.baslat()
	ctx, iptal := context.WithCancel(t.Context())
	d.bakinca = iptal
	if err := d.k.Topla(ctx, urun()); !errors.Is(err, context.Canceled) || len(d.komut) != 0 || !d.kap.Kosuyor() {
		t.Errorf("%v %q", err, d.altlar())
	}
}

func TestHazirla(t *testing.T) {
	d := yeni(t)
	if err := d.k.Hazirla(t.Context(), urun(), ozet); err != nil || len(d.komut) != 1 ||
		!slices.Equal(d.komut[0], []string{"docker", "pull", "-q", "ghcr.io/skylab-kulubu/skynotify-backend@" + ozet}) {
		t.Errorf("%v %q", err, d.komut)
	}
	d.runHata = errors.New("yok")
	bekHata(t, d.k.Hazirla(t.Context(), urun(), ozet), "imaj çekilemedi", true)
	d.temiz(nil)
}

// Uymayan adres imaj çekilmeden, giriş açılmadan söylenir; hata adresi taşımaz.
func TestAdres(t *testing.T) {
	const asil = "postgres://skynotify_a:" + eskiGizli + "@" + sunucuAdi + "/skynotify"
	for adres, metin := range map[string]string{
		asil:                                     "",
		asil + "?sslmode=require&pool_max=5":     "",
		asil + "?sslrootcert=system":             "",
		asil + "?sslrootcert=/imajda/ca.crt":     "",
		"":                                       "beklenen biçimde değil",
		"mysql" + asil[8:]:                       "beklenen biçimde değil",
		"postgres://x:%zz" + eskiGizli + "@h/db": "beklenen biçimde değil",
		"host=" + sunucuAdi + " password=" + eskiGizli: "beklenen biçimde değil",
		asil + "_baska":                      "beklenen biçimde değil",
		"postgres:///skynotify":              "beklenen biçimde değil",
		asil + "#x":                          "beklenen biçimde değil",
		asil + "?a=%zz":                      "beklenen biçimde değil",
		asil + "?host=baska":                 "seçenek var (host)",
		asil + "?User=postgres":              "seçenek var (user)",
		asil + "?options=-c%20role=x":        "seçenek var (options)",
		asil + "?role=skynotify":             "seçenek var (role)",
		asil + "?sslcert=/x":                 "seçenek var (sslcert)",
		asil + "?sslrootcert=ca.crt":         "sertifika yolu",
		asil + "?sslrootcert=/etc/../ca.crt": "sertifika yolu",
		asil + "?sslrootcert=/birim/ca.crt":  "sertifikası göç kabına bağlanamıyor",
		asil + "?sslrootcert=/virgul/ca.crt": "sertifikası göç kabına bağlanamıyor",
	} {
		d := yeni(t)
		d.gorev = docker.GorevKabi{ID: "k1", Deger: adres, Baglar: []docker.Bag{{Tur: "volume", Kaynak: "v", Hedef: "/birim"}, {Tur: "bind", Kaynak: "/a,readonly=false", Hedef: "/virgul"}}}
		err := d.k.Hazirla(t.Context(), urun(), ozet)
		bekHata(t, err, metin, false)
		if (len(d.komut) == 0) != (metin != "") {
			t.Errorf("%s: %q", metin, d.komut)
		}
		d.temiz(err)
	}
}

// Dizin başkalarına açıksa adres yazılmaz.
func TestOrtamDizini(t *testing.T) {
	d := yeni(t)
	if err := errors.Join(os.Mkdir(d.k.Dizin, 0o755), os.Chmod(d.k.Dizin, 0o755)); err != nil {
		t.Fatal(err)
	}
	bekHata(t, d.k.Kos(t.Context(), urun(), ozet, giris()), "ortam dosyası yazılamadı", true)
	if len(d.komut) != 0 {
		t.Error(d.altlar())
	}
	// Yerinde bir bağ varsa izlenmez, yerine yeni dosya açılır.
	d = yeni(t)
	hedef := filepath.Join(t.TempDir(), "hedef")
	if err := errors.Join(os.Mkdir(d.k.Dizin, 0o700), os.WriteFile(hedef, nil, 0o644), os.Symlink(hedef, d.k.ortamDosyasi("skynotify-backend"))); err != nil {
		t.Fatal(err)
	}
	if err := d.k.Kos(t.Context(), urun(), ozet, giris()); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(hedef); len(b) != 0 {
		t.Error("adres bağın gösterdiği dosyaya yazıldı")
	}
}

func TestKuyruk(t *testing.T) {
	k := &kuyruk{}
	fmt.Fprintf(k, "gizli%s\nson satır\n", strings.Repeat("x", kuyrukBoyu))
	if k.metin() != "son satır\n" {
		t.Errorf("%.80q", k.metin())
	}
	k = &kuyruk{}
	fmt.Fprint(k, "kısa\n")
	if k.metin() != "kısa\n" {
		t.Errorf("%q", k.metin())
	}
}
