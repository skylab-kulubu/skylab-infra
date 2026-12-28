// Package gocisi göçü ayrı işte uygulanan ürünün (politika.GocAyriIs) göç komutunu, yayınlanacak imajın tek seferlik bir
// kabında, veritabanının sahibi rolüyle koşar. Ajanın Docker'da başlattığı tek kap budur.
//
// Kap ajandan bağımsızdır ("docker run -d"): ajan durdurulur ya da ölürse başlamış göç yarıda kesilmez; ajan açılınca aynı
// kabı bulur, bitmesini bekler ve sonucunu okur (Topla). Bu yüzden "--rm" yoktur: kendini silen kabın çıkış kodu, ajan o an
// bakmıyorsa kaybolurdu. Kabı, sonucunu okuyan siler.
//
// Kap koşan uygulama görevinin ağ alanına girer: veritabanının ağı dışarıdan kap kabul etmese de çalışır, sandbox ve
// production aynı yoldan gider. Adres kaba yalnız kök kullanıcıya açık bir ortam dosyasıyla verilir ve dosya kap açılınca
// silinir; kaba başka ortam değişkeni verilmez.
//
// Girişi açıp kapatmak bu paketin işi değildir (veritabani.Istemci.SahipGirisiyle).
package gocisi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/docker"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

const (
	// VarsayilanDizin ortam dosyasının yeridir. /run bellektedir: sunucu yeniden başlayınca dosya kalmaz.
	VarsayilanDizin = "/run/skylab-deployer"

	uygulamaAdresi = "DATABASE_URL"            // koşan uygulamanın veritabanı adresi
	gocAdresi      = "DATABASE_MIGRATIONS_URL" // göç komutunun okuduğu tek değişken

	cekmeSuresi  = 5 * time.Minute
	acmaSuresi   = time.Minute
	okumaSuresi  = 20 * time.Second
	satirSayisi  = "200" // okunan son çıktı satırı
	gunlukSiniri = "max-size=1m"
)

// Hata göç işinin neden başarılı sayılmadığıdır. Neden rapora girebilir: adres, parola ve göç komutunun kendi metni içinde
// olmaz, onlar yalnız sunucudaki günlüktedir.
type Hata struct {
	Neden string
	// Belirsiz: iş başlamadı ya da nasıl bittiği bilinmiyor. Değilse iş koştu ve başarısız oldu ya da ürünün ayarı uygun değil.
	Belirsiz bool
}

func (h *Hata) Error() string { return h.Neden }

func dustu(f string, a ...any) error    { return &Hata{Neden: fmt.Sprintf(f, a...)} }
func belirsiz(f string, a ...any) error { return &Hata{Neden: fmt.Sprintf(f, a...), Belirsiz: true} }

// Docker okunanlardır (docker.Istemci; testte sahte).
type Docker interface {
	GorevKabi(ctx context.Context, servis, ad string) (docker.GorevKabi, error)
	KapDurumu(ctx context.Context, ad string) (docker.KapDurumu, error)
}

// Kosucu göç kabını açar, bitmesini bekler ve siler.
type Kosucu struct {
	Docker Docker
	// Komut docker komutunu koşar (testte sahte).
	Komut veritabani.Komut
	// Dizin ortam dosyasının dizinidir; boşsa VarsayilanDizin.
	Dizin string
	// Ayrinti yalnız sunucuda kalan günlüktür. Adres ve parola oraya da yazılmaz.
	Ayrinti func(format string, a ...any)
	// Aralik koşan kaba iki bakış arasıdır; 0 ise iki saniye.
	Aralik time.Duration
	// Saat testte sahtedir.
	Saat func() time.Time
}

// Uygun koşan uygulamanın veritabanı adresinin ve sertifikasının göç işine uyduğuna bakar; imaj çekmez, bir şey yazmaz.
func (k *Kosucu) Uygun(ctx context.Context, u politika.Urun) error {
	x, gorev, err := k.adres(ctx, u, veritabani.SahipGirisi{Rol: u.Veritabani.SahipRolu})
	if err != nil {
		return err
	}
	_, err = sertifika(x, gorev.Baglar)
	return err
}

// Hazirla yeni imajı kayıt defteri girişi olmadan çeker ve uygulamanın hâlâ uygun olduğuna bakar. Sahip girişi açılmadan
// önce çağrılır: imajın inmesi girişin açık kaldığı süreye girmesin.
func (k *Kosucu) Hazirla(ctx context.Context, u politika.Urun, ozet string) error {
	if err := k.Uygun(ctx, u); err != nil {
		return err
	}
	if _, hata, err := k.docker(ctx, cekmeSuresi, "pull", "-q", u.Imaj+"@"+ozet); err != nil {
		k.ayrinti("yeni imaj çekilemedi: %v: %s", err, hata)
		return belirsiz("yeni imaj çekilemedi")
	}
	return nil
}

// Kos göç komutunu koşar ve kabın bitmesini bekler. nil: komut 0 ile çıktı ve son satırında göçlerin tamam olduğunu söyledi;
// veritabanının gerçekten o halde olduğuna çağıran bakar.
//
// ctx'in süresi dolarsa kap silinir. ctx iptal edilirse (ajan duruyor) yeni kap açılmaz ama açılmış kap beklenir: Kos dönünce
// giriş kapanır ve süren göç kesilirdi. Süreç o sırada öldürülürse kap koşmaya devam eder, sonraki açılışta Topla bulur.
func (k *Kosucu) Kos(ctx context.Context, u politika.Urun, ozet string, g veritabani.SahipGirisi) error {
	ad := politika.GocKabi(u.Ad)
	switch d, err := k.Docker.KapDurumu(ctx, ad); {
	case err != nil:
		k.ayrinti("göç kabı: %v", err)
		return belirsiz("göç kabının koşup koşmadığı okunamadı")
	case d.Kosuyor():
		return belirsiz("aynı adlı göç kabı hâlâ koşuyor")
	case d.Var():
		if err := k.sil(ctx, ad); err != nil {
			return err
		}
	}
	if g.Parola.Ver() == "" {
		return belirsiz("sahip girişinin parolası yok")
	}
	adres, gorev, err := k.adres(ctx, u, g)
	if err != nil {
		return err
	}
	bag, err := sertifika(adres, gorev.Baglar)
	if err != nil {
		return err
	}
	son := k.simdi().Add(veritabani.EnUzunGoc)
	if x, var_ := ctx.Deadline(); var_ && x.Before(son) {
		son = x
	}
	dosya, err := k.ortamYaz(u.Ad, adres.String())
	defer k.ortamSil(u.Ad)
	if err != nil {
		k.ayrinti("göç işinin ortam dosyası: %v", err)
		return belirsiz("göç işinin ortam dosyası yazılamadı")
	}
	if ctx.Err() != nil {
		return belirsiz("ajan göç işinden önce durduruldu")
	}
	ctx = context.WithoutCancel(ctx)
	argv := []string{"-d", "--pull", "never", "--name", ad, "--network", "container:" + gorev.ID, "--env-file", dosya, "--read-only",
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--log-driver", "json-file", "--log-opt", gunlukSiniri}
	argv = append(append(argv, bag...), u.Imaj+"@"+ozet)
	gizle := gizleyen(adres.Host, adres.Hostname(), g.Parola.Ver())
	_, hata, err := k.docker(ctx, acmaSuresi, "run", append(argv, u.Veritabani.GocKomutu...)...)
	k.ortamSil(u.Ad) // kap adresini aldı
	if err != nil {
		k.ayrinti("göç kabı açılırken: %v: %s", err, gizle(hata))
		// Kap açılmış, yalnız komutun kendisi kesilmiş olabilir (ör. birim durdurulurken): o zaman iş sürüyordur, beklenir.
		if d, err := k.Docker.KapDurumu(ctx, ad); err == nil && !d.Basladi() {
			if d.Var() {
				_ = k.sil(ctx, ad)
			}
			return belirsiz("göç kabı açılamadı")
		}
	}
	return k.bekle(ctx, ad, son, gizle)
}

// Topla ajan iş sürerken durduktan sonra çağrılır. Kap koşuyorsa aynı kabın bitmesini, başladığı andan en çok
// veritabani.EnUzunGoc sonrasına kadar bekler; sonucu Kos gibi söyler. İkinci bir kap hiç başlatmaz. ctx iptal edilirse kaba
// dokunmadan döner.
func (k *Kosucu) Topla(ctx context.Context, u politika.Urun) error {
	k.ortamSil(u.Ad)
	var sunucu []string
	if x, _, err := k.adres(ctx, u, veritabani.SahipGirisi{Rol: u.Veritabani.SahipRolu}); err == nil {
		sunucu = []string{x.Host, x.Hostname()}
	}
	return k.bekle(ctx, politika.GocKabi(u.Ad), k.simdi().Add(veritabani.EnUzunGoc), gizleyen(sunucu...))
}

// bekle kabın bitmesini en geç son'a kadar bekler, çıktısını günlüğe yazar, kabı siler ve sonucu verir. Hata "silinemedi" ya
// da ctx'in hatası değilse, dönüldüğünde koşan kap yoktur.
func (k *Kosucu) bekle(ctx context.Context, ad string, son time.Time, gizle func(string) string) error {
	aralik := k.Aralik
	if aralik == 0 {
		aralik = 2 * time.Second
	}
	var d docker.KapDurumu
	for {
		x, err := k.Docker.KapDurumu(ctx, ad)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil { // okunamayan kap koşuyor sayılır
			k.ayrinti("göç kabı: %v", err)
		} else if d = x; !d.Kosuyor() {
			break
		}
		if x := d.Basladigi.Add(veritabani.EnUzunGoc); d.Basladi() && x.Before(son) {
			son = x
		}
		if !k.simdi().Before(son) {
			_, _ = k.ciktisi(ctx, ad, gizle)
			if err := k.sil(ctx, ad); err != nil {
				return err
			}
			return dustu("göç işi süresinde bitmedi, durduruldu")
		}
		select {
		case <-ctx.Done():
		case <-time.After(aralik):
		}
	}
	if !d.Var() {
		return belirsiz("göç kabı yok, işin nasıl bittiği bilinmiyor")
	}
	var cikti string
	var okunmadi error
	if d.Basladi() {
		cikti, okunmadi = k.ciktisi(ctx, ad, gizle)
	}
	if err := k.sil(ctx, ad); err != nil {
		k.ayrinti("bitmiş göç kabı: %v", err) // sonucu değiştirmez; sonraki iş adı boşaltır
	}
	switch {
	case !d.Basladi():
		return belirsiz("göç kabı hiç başlamamış")
	case d.CikisKodu != 0:
		return dustu("göç komutu %d koduyla bitti", d.CikisKodu)
	case okunmadi != nil:
		return belirsiz("göç komutunun çıktısı okunamadı")
	case !tamam(cikti):
		return dustu("göç komutu başarılı bittiğini son satırında söylemedi")
	}
	return nil
}

// ciktisi kabın son satırlarını günlüğe yazar ve standart çıktısını verir.
func (k *Kosucu) ciktisi(ctx context.Context, ad string, gizle func(string) string) (string, error) {
	cikti, hata, err := k.docker(ctx, okumaSuresi, "logs", "--tail", satirSayisi, ad)
	k.ayrinti("göç kabının çıktısı (%v)\n%s\n%s", err, gizle(cikti), gizle(hata))
	return cikti, err
}

// sil kabı koşuyor olsa da siler ve silindiğine bakar.
func (k *Kosucu) sil(ctx context.Context, ad string) error {
	_, hata, err := k.docker(ctx, okumaSuresi, "rm", "-f", "-v", ad)
	if d, err2 := k.Docker.KapDurumu(ctx, ad); err2 != nil || d.Var() {
		k.ayrinti("göç kabı silinemedi: %v %v: %s", err, err2, hata)
		return belirsiz("göç kabı silinemedi")
	}
	return nil
}

// docker docker komutunun bir alt komutunu koşar. Alt komutlar sabit listedir (veritabani paketi, TestYazmaSiniri).
func (k *Kosucu) docker(ctx context.Context, sure time.Duration, alt string, argv ...string) (cikti, hata string, err error) {
	c, iptal := context.WithTimeout(ctx, sure)
	defer iptal()
	x, y := &kuyruk{}, &kuyruk{}
	err = k.komut()(c, append([]string{"docker", alt}, argv...), nil, x, y)
	return x.metin(), y.metin(), err
}

var gizliler = []struct {
	bul *regexp.Regexp
	yaz string
}{
	{regexp.MustCompile(`postgres(?:ql)?://\S+`), "[adres]"},
	{regexp.MustCompile(`\b[0-9a-f]{64}\b`), "[gizli]"}, // sahip girişinin parolasının biçimi
}

// gizleyen göç komutunun çıktısından veritabanı adresini, parolayı ve verilen metinleri çıkarır.
func gizleyen(l ...string) func(string) string {
	return func(m string) string {
		for _, g := range gizliler {
			m = g.bul.ReplaceAllString(m, g.yaz)
		}
		for _, x := range l {
			if x != "" {
				m = strings.ReplaceAll(m, x, "[gizli]")
			}
		}
		return m
	}
}

// tamam göç komutunun son satırındaki rapordur: {"event":"migrations","ok":true,…}.
func tamam(cikti string) bool {
	l := strings.Split(strings.TrimSpace(cikti), "\n")
	var r struct {
		Olay  string `json:"event"`
		Tamam bool   `json:"ok"`
	}
	return json.Unmarshal([]byte(l[len(l)-1]), &r) == nil && r.Olay == "migrations" && r.Tamam
}

// adres koşan uygulamanın veritabanı adresinin sahip girişiyle yazılmış halidir: sunucu, veritabanı ve seçenekler aynı kalır.
func (k *Kosucu) adres(ctx context.Context, u politika.Urun, g veritabani.SahipGirisi) (*url.URL, docker.GorevKabi, error) {
	gorev, err := k.Docker.GorevKabi(ctx, u.Uygulama, uygulamaAdresi)
	if err != nil {
		k.ayrinti("uygulamanın kabı: %v", err)
		return nil, gorev, belirsiz("uygulamanın koşan kabı ya da veritabanı adresi okunamadı")
	}
	// Ayrıştırma hatası adresi taşır; yazılmaz.
	x, err := url.Parse(gorev.Deger)
	if err != nil || x.Scheme != "postgres" && x.Scheme != "postgresql" || x.Host == "" || x.Path != "/"+u.Veritabani.Ad || x.Fragment != "" {
		return nil, gorev, dustu("uygulamanın veritabanı adresi beklenen biçimde değil")
	}
	q, err := url.ParseQuery(x.RawQuery)
	if err != nil {
		return nil, gorev, dustu("uygulamanın veritabanı adresi beklenen biçimde değil")
	}
	for ad := range q {
		if ad = strings.ToLower(ad); slices.Contains(ezen, ad) {
			return nil, gorev, dustu("uygulamanın veritabanı adresinde göç işine uymayan bir seçenek var (%s)", ad)
		}
	}
	x.User = url.UserPassword(g.Rol, g.Parola.Ver())
	return x, gorev, nil
}

// ezen adresin kendisini, girişi ya da rolü değiştiren seçeneklerdir. İstemci sertifikası uygulamanın girişine aittir.
var ezen = []string{"user", "password", "passfile", "host", "hostaddr", "port", "dbname", "database", "service", "servicefile",
	"options", "role", "session_authorization", "sslcert", "sslkey", "sslpassword"}

// sertifika adres bir kök sertifika dosyası istiyorsa onu uygulamanın kabındaki gibi, salt okur bağlar. Uygulamaya dışarıdan
// bağlanmamışsa dosya imajın içindedir.
func sertifika(adres *url.URL, baglar []docker.Bag) ([]string, error) {
	yol := adres.Query().Get("sslrootcert")
	if yol == "" || yol == "system" {
		return nil, nil
	}
	if !path.IsAbs(yol) || path.Clean(yol) != yol {
		return nil, dustu("veritabanı adresindeki sertifika yolu beklenen biçimde değil")
	}
	for _, b := range baglar {
		if b.Hedef != yol && !strings.HasPrefix(yol, strings.TrimSuffix(b.Hedef, "/")+"/") {
			continue
		}
		if b.Tur != "bind" || strings.ContainsAny(b.Kaynak+b.Hedef, ",\"\n") {
			return nil, dustu("veritabanının sertifikası göç kabına bağlanamıyor")
		}
		return []string{"--mount", "type=bind,source=" + b.Kaynak + ",target=" + b.Hedef + ",readonly"}, nil
	}
	return nil, nil
}

func (k *Kosucu) ortamDosyasi(urun string) string {
	d := k.Dizin
	if d == "" {
		d = VarsayilanDizin
	}
	return filepath.Join(d, "goc-"+urun+".env")
}

func (k *Kosucu) ortamSil(urun string) {
	if err := os.Remove(k.ortamDosyasi(urun)); err != nil && !errors.Is(err, os.ErrNotExist) {
		k.ayrinti("göç işinin ortam dosyası silinemedi: %v", err)
	}
}

// ortamYaz adresi yalnız kök kullanıcının okuyabildiği yeni bir dosyaya yazar.
func (k *Kosucu) ortamYaz(urun, adres string) (string, error) {
	yol := k.ortamDosyasi(urun)
	dizin := filepath.Dir(yol)
	if err := os.MkdirAll(dizin, 0o700); err != nil {
		return "", err
	}
	if fi, err := os.Lstat(dizin); err != nil || !fi.IsDir() || fi.Mode().Perm()&0o077 != 0 {
		return "", errors.New("dizin başkalarına açık ya da dizin değil")
	}
	if err := os.Remove(yol); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	f, err := os.OpenFile(yol, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(gocAdresi + "=" + adres + "\n")
	return yol, errors.Join(err, f.Close())
}

func (k *Kosucu) simdi() time.Time {
	if k.Saat != nil {
		return k.Saat()
	}
	return time.Now()
}

func (k *Kosucu) ayrinti(f string, a ...any) {
	if k.Ayrinti != nil {
		k.Ayrinti(f, a...)
	}
}

func (k *Kosucu) komut() veritabani.Komut {
	if k.Komut != nil {
		return k.Komut
	}
	return kos
}

// kos docker'ı yalnız PATH'le koşar; ayar dizini boş bir yere bakar ki kayıt defteri girişi kullanılmasın.
func kos(ctx context.Context, argv []string, girdi io.Reader, cikti, hata io.Writer) error {
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	c.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "DOCKER_CONFIG=/nonexistent", "LC_ALL=C"}
	c.Stdin, c.Stdout, c.Stderr = girdi, cikti, hata
	c.WaitDelay = 5 * time.Second
	return c.Run()
}

// kuyruk yazılanın yalnız son kısmını tutar: rapor son satırdadır.
type kuyruk struct {
	b       bytes.Buffer
	kesildi bool
}

const kuyrukBoyu = 64 << 10

func (k *kuyruk) Write(p []byte) (int, error) {
	k.b.Write(p)
	if n := k.b.Len() - kuyrukBoyu; n > 0 {
		k.b.Next(n)
		k.kesildi = true
	}
	return len(p), nil
}

// metin baştan kesilmişse yarım kalan ilk satırı atar: yarım bir adres ya da parola gizlenemez, içinde kalırdı.
func (k *kuyruk) metin() string {
	m := k.b.String()
	if k.kesildi {
		_, m, _ = strings.Cut(m, "\n")
	}
	return m
}
