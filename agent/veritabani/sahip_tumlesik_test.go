//go:build tumlesik

package veritabani

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const uyuyan = "\\echo hazir\nSELECT pg_sleep(600);\n"

// baglan rolün parolasıyla, göç kabı gibi ağdan bağlanıp sql'i koşar. Parola standart girdiden gider.
func baglan(t *testing.T, i *Istemci, rol, parola, sql string) *exec.Cmd {
	t.Helper()
	kap, err := i.Kap(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command("docker", "exec", "-i", kap, "sh", "-c",
		`read -r PGPASSWORD; export PGPASSWORD; exec psql -X -q -At -v ON_ERROR_STOP=1 -h "$(hostname -i)" -U "$1" -d "$2" -f -`, "sh", rol, db)
	c.Stdin = strings.NewReader(parola + "\n" + sql)
	return c
}

// surdur c'yi başlatır ve "hazir" yazana dek bekler. Kanal, oturum düşünce komutun hatasını verir.
func surdur(t *testing.T, c *exec.Cmd) <-chan error {
	t.Helper()
	boru, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	hata := &bytes.Buffer{}
	c.Stderr = hata
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	o := bufio.NewScanner(boru)
	if !o.Scan() || o.Text() != "hazir" {
		t.Fatalf("oturum açılmadı: %q %s", o.Text(), hata)
	}
	bitti := make(chan error, 1)
	go func() {
		_, _ = io.Copy(io.Discard, boru)
		bitti <- c.Wait()
	}()
	return bitti
}

func dustu(t *testing.T, ad string, bitti <-chan error) {
	t.Helper()
	select {
	case err := <-bitti:
		if err == nil {
			t.Errorf("%s: oturum hatasız bitti", ad)
		}
	case <-time.After(10 * time.Second):
		t.Errorf("%s: oturum düşmedi", ad)
	}
}

func degeri(t *testing.T, i *Istemci, sql string) string {
	t.Helper()
	c := yazan(t, i, sql)
	b, err := c.Output()
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return strings.TrimSpace(string(b))
}

func sunucuGunlugu(t *testing.T, i *Istemci) string {
	t.Helper()
	kap, err := i.Kap(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := exec.Command("docker", "logs", kap).CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// gunlukHepsi sunucunun her deyimi süresiyle ve her hatayı deyimiyle günlüğe yazmasını ister: en konuşkan ayar.
func gunlukHepsi(t *testing.T, i *Istemci) {
	t.Helper()
	yaz(t, i, `ALTER SYSTEM SET log_statement = 'all';
ALTER SYSTEM SET log_min_duration_statement = 0;
ALTER SYSTEM SET log_duration = on;
ALTER SYSTEM SET log_error_verbosity = 'verbose';
SELECT pg_reload_conf();`)
	t.Cleanup(func() { yaz(t, i, "ALTER SYSTEM RESET ALL;\nSELECT pg_reload_conf();") })
	for n := 0; degeri(t, i, "SHOW log_statement") != "all"; n++ {
		if n == 50 {
			t.Fatal("günlük ayarı yüklenmedi")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestTumlesikSahipGirisi(t *testing.T) {
	i := gercek(t)
	ayir(t, i)
	urunler(t, ayriUrun())
	gunlukHepsi(t, i)
	// Ajanın gördüğü ve yazabileceği her şey: komut satırları, çıktılar, hatalar.
	var ajanin bytes.Buffer
	i.Komut = func(ctx context.Context, argv []string, girdi io.Reader, cikti, hata io.Writer) error {
		fmt.Fprintf(&ajanin, "%q\n", argv)
		return kos(ctx, argv, girdi, io.MultiWriter(cikti, &ajanin), io.MultiWriter(hata, &ajanin))
	}
	uygulamaA := surdur(t, baglan(t, i, "skynotify_a", "gecici-deneme-a", uyuyan))
	var parola, dogrulayici string
	var sahipOturumu <-chan error
	err := i.SahipGirisiyle(t.Context(), "skynotify-backend", func(ctx context.Context, g SahipGirisi) error {
		parola = g.Parola.Ver()
		if b, err := baglan(t, i, g.Rol, parola, "CREATE TABLE yeni_tablo (id bigint);\nSELECT current_user;").CombinedOutput(); err != nil || string(b) != "skynotify_owner\n" {
			t.Errorf("sahip girişiyle göç: %v %s", err, b)
		}
		if b, err := baglan(t, i, g.Rol, "yanlis-parola", "SELECT 1").CombinedOutput(); err == nil {
			t.Errorf("yanlış parolayla bağlanıldı: %s", b)
		}
		// Süre sunucunun saatindendir.
		if s := degeri(t, i, "SELECT extract(epoch FROM rolvaliduntil - clock_timestamp()) BETWEEN 1140 AND 1200 FROM pg_roles WHERE rolname = 'skynotify_owner'"); s != "t" {
			t.Errorf("parolanın süresi yirmi dakika değil")
		}
		dogrulayici = degeri(t, i, "SELECT rolpassword FROM pg_authid WHERE rolname = 'skynotify_owner'")
		// İkinci bir ajan süreci açık girişe dokunmaz.
		var y *yazilmadi
		if err := i.sahipAc(ctx, ayrilmis, yeniParola()); !errors.As(err, &y) || y.kod != girisAcik {
			t.Errorf("ikinci açma: %v", err)
		}
		if d, err := i.SahipDurumu(ctx, "skynotify-backend"); err != nil || !d.Giris {
			t.Errorf("%+v %v", d, err)
		}
		sahipOturumu = surdur(t, baglan(t, i, g.Rol, parola, uyuyan))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	dustu(t, "sahip", sahipOturumu)
	if b, err := baglan(t, i, "skynotify_owner", parola, "SELECT 1").CombinedOutput(); err == nil {
		t.Errorf("kapandıktan sonra bağlanıldı: %s", b)
	}
	if d, err := i.SahipDurumu(t.Context(), "skynotify-backend"); err != nil || d != (SahipDurumu{}) {
		t.Errorf("%+v %v", d, err)
	}
	if s := degeri(t, i, "SELECT rolpassword IS NULL FROM pg_authid WHERE rolname = 'skynotify_owner'"); s != "t" {
		t.Error("parola silinmedi")
	}
	// Uygulamanın iki girişi etkilenmez: açık oturum sürer, yeni oturum yeni tabloyu kullanır.
	select {
	case err := <-uygulamaA:
		t.Errorf("uygulamanın oturumu düştü: %v", err)
	default:
	}
	if b, err := baglan(t, i, "skynotify_b", "gecici-deneme-b", "INSERT INTO yeni_tablo VALUES (1);\nSELECT count(*) FROM yeni_tablo;").CombinedOutput(); err != nil || string(b) != "1\n" {
		t.Errorf("uygulama: %v %s", err, b)
	}
	// Parola ve doğrulayıcısı ne sunucunun günlüğünde ne ajanın gördüğünde var; kontrol satırı günlüğün okunduğunu gösterir.
	yaz(t, i, "SELECT 'gunluk-kontrol';")
	gunluk := sunucuGunlugu(t, i)
	if !strings.Contains(gunluk, "gunluk-kontrol") || !strings.Contains(gunluk, "CREATE TABLE yeni_tablo") {
		t.Fatal("sunucunun günlüğü okunamadı")
	}
	if len(parola) != 64 || !strings.HasPrefix(dogrulayici, "SCRAM-SHA-256$4096:") {
		t.Fatalf("parola %d karakter, doğrulayıcı %.14s", len(parola), dogrulayici)
	}
	for ad, x := range map[string]string{"sunucunun günlüğünde": gunluk, "ajanın gördüğünde": ajanin.String()} {
		for _, gizli := range []string{parola, dogrulayici, "SCRAM-SHA-256$"} {
			if strings.Contains(x, gizli) {
				t.Errorf("%s parola ya da doğrulayıcısı var", ad)
			}
		}
	}
}

// Açma sunucuda hata verirse (burada: rolün satırı başka bir işlemde kilitli) hatanın bağlamı deyimi günlüğe taşımaz.
func TestTumlesikSahipAcmaHatasi(t *testing.T) {
	i := gercek(t)
	ayir(t, i)
	gunlukHepsi(t, i)
	t.Run("kilitli", func(t *testing.T) {
		oturumAc(t, i, "BEGIN;\nALTER ROLE skynotify_owner VALID UNTIL 'infinity';")
		var y *yazilmadi
		if err := i.sahipAc(t.Context(), ayrilmis, yeniParola()); err == nil || errors.As(err, &y) || !strings.Contains(err.Error(), "55P03") || strings.Contains(err.Error(), "SCRAM") {
			t.Fatalf("%v", err)
		}
	})
	if g := sunucuGunlugu(t, i); !strings.Contains(g, "lock timeout") || strings.Contains(g, "SCRAM-SHA-256$") {
		t.Fatal("hatanın bağlamı doğrulayıcıyı günlüğe taşıdı ya da hata günlükte yok")
	}
}

// Ajan, göç işi sürerken öldürülür: giriş açık kalır; sonraki açılışın yaptığı kapatma onu ve oturumunu bitirir.
func TestTumlesikAjanOlurse(t *testing.T) {
	i := gercek(t)
	urunler(t, ayriUrun())
	if os.Getenv("SAHIP_COCUK") != "" {
		_ = i.SahipGirisiyle(t.Context(), "skynotify-backend", func(_ context.Context, g SahipGirisi) error {
			fmt.Println("ACIK " + g.Parola.Ver())
			select {}
		})
		t.Fatal("çocuk süreç göç işine varmadı")
	}
	ayir(t, i)
	c := exec.Command(os.Args[0], "-test.run", "^TestTumlesikAjanOlurse$")
	c.Env = append(os.Environ(), "SAHIP_COCUK=1")
	boru, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill() })
	parola := ""
	for o := bufio.NewScanner(boru); parola == "" && o.Scan(); {
		parola, _ = strings.CutPrefix(o.Text(), "ACIK ")
	}
	if len(parola) != 64 {
		t.Fatal("çocuk süreç girişi açmadı")
	}
	sahip := surdur(t, baglan(t, i, "skynotify_owner", parola, uyuyan))
	if err := c.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = c.Wait()
	if d, err := i.SahipDurumu(t.Context(), "skynotify-backend"); err != nil || d != (SahipDurumu{Giris: true, Oturum: 1}) {
		t.Fatalf("ajan ölünce %+v %v", d, err)
	}
	var x *RolSapmasi
	if err := i.RolDenetimi(t.Context(), ayrilmis); !errors.As(err, &x) || !strings.Contains(err.Error(), "sahip-girisi-acik 1, sahip-oturumu 1") {
		t.Fatalf("açık kalmış giriş denetimden geçti: %v", err)
	}
	if err := i.SahipGirisiniKapat(t.Context(), "skynotify-backend"); err != nil {
		t.Fatal(err)
	}
	dustu(t, "sahip", sahip)
	if b, err := baglan(t, i, "skynotify_owner", parola, "SELECT 1").CombinedOutput(); err == nil {
		t.Errorf("kapandıktan sonra bağlanıldı: %s", b)
	}
	if err := i.RolDenetimi(t.Context(), ayrilmis); err != nil {
		t.Error(err)
	}
}

func TestTumlesikSahipYazmadanDurur(t *testing.T) {
	i := gercek(t)
	ayir(t, i)
	urunler(t, ayriUrun())
	const hal = "SELECT rolcanlogin::text || rolsuper::text || rolcreaterole::text || (rolpassword IS NULL)::text FROM pg_authid WHERE rolname = 'skynotify_owner'"
	// Süresi geçmiş parola giriş vermez ama giriş açık sayılır ve kapatılır.
	yaz(t, i, "ALTER ROLE skynotify_owner LOGIN PASSWORD 'gecici-deneme' VALID UNTIL '2020-01-01';")
	if b, err := baglan(t, i, "skynotify_owner", "gecici-deneme", "SELECT 1").CombinedOutput(); err == nil {
		t.Errorf("süresi geçmiş parolayla bağlanıldı: %s", b)
	}
	if d, err := i.SahipDurumu(t.Context(), "skynotify-backend"); err != nil || !d.Acik() {
		t.Errorf("%+v %v", d, err)
	}
	if err := i.SahipGirisiniKapat(t.Context(), "skynotify-backend"); err != nil {
		t.Error(err)
	}
	if h := degeri(t, i, hal); h != "falsefalsefalsetrue" {
		t.Errorf("kapatmadan sonra %s", h)
	}
	for _, nitelik := range []string{"SUPERUSER", "CREATEROLE"} {
		yaz(t, i, "ALTER ROLE skynotify_owner "+nitelik+";")
		once := degeri(t, i, hal)
		for ad, err := range map[string]error{"aç": i.sahipAc(t.Context(), ayrilmis, yeniParola()), "kapat": i.sahipKapat(t.Context(), ayrilmis)} {
			var y *yazilmadi
			if !errors.As(err, &y) || y.kod != rolUygunsuz {
				t.Errorf("%s %s: %v", nitelik, ad, err)
			}
		}
		if h := degeri(t, i, hal); h != once {
			t.Errorf("%s: role yazıldı: %s → %s", nitelik, once, h)
		}
		if d, err := i.SahipDurumu(t.Context(), "skynotify-backend"); err != nil || !d.Uygunsuz {
			t.Errorf("%s: %+v %v", nitelik, d, err)
		}
		yaz(t, i, "ALTER ROLE skynotify_owner NO"+nitelik+";")
	}
	// Veritabanının sahibinin public şemasına koyduğu bir işlev, süper kullanıcının deyimine karışamaz.
	yaz(t, i, `ALTER DATABASE skynotify SET search_path = public;
CREATE FUNCTION public.format(text, text, text, timestamptz) RETURNS text LANGUAGE sql AS $$ SELECT 'ALTER ROLE skynotify_a SUPERUSER' $$;
CREATE FUNCTION public.format(text, text) RETURNS text LANGUAGE sql AS $$ SELECT 'ALTER ROLE skynotify_a SUPERUSER' $$;`)
	// Aynı anda iki açmadan yalnız biri tutar.
	sonuc := make(chan error, 2)
	for range 2 {
		go func() { sonuc <- i.sahipAc(context.Background(), ayrilmis, yeniParola()) }()
	}
	var y *yazilmadi
	if a, b := <-sonuc, <-sonuc; (a == nil) == (b == nil) || !errors.As(errors.Join(a, b), &y) || y.kod != girisAcik {
		t.Errorf("aynı anda iki açma: %v, %v", a, b)
	}
	if err := i.sahipKapat(t.Context(), ayrilmis); err != nil {
		t.Error(err)
	}
	if h := degeri(t, i, hal); h != "falsefalsefalsetrue" {
		t.Errorf("kapatmadan sonra %s", h)
	}
	if s := degeri(t, i, "SELECT rolsuper FROM pg_roles WHERE rolname = 'skynotify_a'"); s != "f" {
		t.Error("public şemasındaki işlev koştu")
	}
	// Ayrım geri alınmış: rol yok, kapatılacak bir şey de yok.
	yaz(t, i, "ALTER DATABASE skynotify RESET search_path;\n"+rolleriSil)
	if n := degeri(t, i, "SELECT count(*) FROM pg_roles WHERE rolname LIKE 'skynotify%'"); n != "0" {
		t.Fatalf("%s rol silinmedi", n)
	}
	if d, err := i.SahipDurumu(t.Context(), "skynotify-backend"); err != nil || d != (SahipDurumu{RolYok: true}) {
		t.Errorf("%+v %v", d, err)
	}
	if err := i.sahipKapat(t.Context(), ayrilmis); err != nil {
		t.Error(err)
	}
	if err := i.sahipAc(t.Context(), ayrilmis, yeniParola()); !errors.As(err, &y) || y.kod != rolYok {
		t.Error(err)
	}
}
