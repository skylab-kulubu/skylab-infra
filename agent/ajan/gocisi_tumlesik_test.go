//go:build tumlesik

package ajan

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/docker"
	"github.com/skylab-kulubu/skylab-infra/agent/gocisi"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

// Göç işi gerçek Docker, gerçek PostgreSQL ve gerçek göç kabıyla. Uygulama, dışarıdan kap kabul etmeyen bir Swarm ağındadır:
// göç kabı veritabanına ancak koşan görevin ağ alanından ulaşır.
//
//	docker swarm init && GOC_DENEME=1 go test -tags tumlesik -run TumlesikGoc ./agent/ajan/
const (
	pgImaj = "postgres"
	pgOzet = "sha256:6ffe8a1f493d046f17c6ba72238347d9b9c63bf90d1dd385ecee394942eaf8bc"
	// urunOzet skynotify-backend v1.12.0: göç komutu olan bir yayın.
	urunOzet = "sha256:53bb89a2402d8be05b371e675f9984ee8e72a3dc7e3307ee2bdc4025ec6e231e"

	denemeAgi, denemeVt, denemeUygulama = "skylab-goc-deneme", "skylab-deneme-vt", "skylab-deneme-uygulama"
	denemeParolasi                      = "gecici-deneme-a"

	uzunGoc = `psql -X -q -v ON_ERROR_STOP=1 "$DATABASE_MIGRATIONS_URL" -c "UPDATE schema_migrations SET version = 20261228100000, dirty = true" \
 -c "CREATE TABLE yeni_tablo (kim name)" -c "INSERT INTO yeni_tablo SELECT session_user" -c "SELECT pg_advisory_lock(7)" \
 -c "UPDATE schema_migrations SET dirty = false" && echo '{"event":"migrations","ok":true}'`
)

func dockerKos(t *testing.T, girdi string, argv ...string) string {
	t.Helper()
	c := exec.Command("docker", argv...)
	c.Stdin = strings.NewReader(girdi)
	b, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", argv[0], err, b)
	}
	return strings.TrimSpace(string(b))
}

// gercekDunya rolleri ayrılmış bir veritabanı ve onu kullanan koşan bir görevdir.
type gercekDunya struct {
	t      *testing.T
	dk     *docker.Istemci
	vt     *veritabani.Istemci
	dizin  string
	gunluk bytes.Buffer // göç işinin sunucuda kalan ayrıntısı
}

func (g *gercekDunya) sql(sql string) string {
	g.t.Helper()
	kap, err := g.vt.Kap(context.WithoutCancel(g.t.Context()))
	if err != nil {
		g.t.Fatal(err)
	}
	return dockerKos(g.t, sql, "exec", "-i", kap, "psql", "-X", "-qAt", "-U", "postgres", "-d", "skynotify", "-v", "ON_ERROR_STOP=1", "-f", "-")
}

// kosucu ürünün imajı yerine verilen imajı koşar.
func (g *gercekDunya) kosucu(d gocisi.Docker, imaj, ozet string) GocKosucu {
	return baskaImaj{&gocisi.Kosucu{Docker: d, Dizin: g.dizin, Aralik: 500 * time.Millisecond,
		Ayrinti: func(f string, a ...any) { fmt.Fprintf(&g.gunluk, f+"\n", a...) }}, imaj, ozet}
}

type baskaImaj struct {
	GocKosucu
	imaj, ozet string
}

func (b baskaImaj) Hazirla(ctx context.Context, u politika.Urun, _ string) error {
	u.Imaj = b.imaj
	return b.GocKosucu.Hazirla(ctx, u, b.ozet)
}

func (b baskaImaj) Kos(ctx context.Context, u politika.Urun, _ string, g veritabani.SahipGirisi) error {
	u.Imaj = b.imaj
	return b.GocKosucu.Kos(ctx, u, b.ozet, g)
}

// katalog tek ürünü göçü ayrı işte uygulanan skynotify-backend olan derlemedir.
func katalog(t *testing.T, komut ...string) politika.Urun {
	t.Helper()
	if os.Getenv("GOC_DENEME") == "" {
		t.Fatal("GOC_DENEME yok: test Swarm kipinde bir Docker ister")
	}
	u, _ := politika.UrunBul(ayriAd)
	u.Uygulama, u.Veritabani.Duzen = denemeUygulama, politika.GocAyriIs
	if komut != nil {
		u.Veritabani.GocKomutu = komut
	}
	t.Cleanup(politika.DenemeKatalogu(u))
	return u
}

func istemciler() (*docker.Istemci, *veritabani.Istemci) {
	dk := &docker.Istemci{}
	return dk, &veritabani.Istemci{Kap: func(ctx context.Context) (string, error) { return dk.KosanKap(ctx, denemeVt) }}
}

// yeniGercek ağı, veritabanını ve koşan görevi kurar, rolleri geçişte koşacak akışla ayırır.
func yeniGercek(t *testing.T, kayit string) *gercekDunya {
	t.Helper()
	g := &gercekDunya{t: t, dizin: filepath.Join(t.TempDir(), "calisma")}
	g.dk, g.vt = istemciler()
	// Swarm silinen bir ağı ve görevleri ardından kaldırır: her test kendi ağını kurar, sonraki test bunun kaplarını görmez.
	ag := denemeAgi + "-" + strings.ToLower(t.Name())
	t.Cleanup(func() {
		_ = exec.Command("docker", "service", "rm", denemeUygulama, denemeVt).Run()
		_ = exec.Command("docker", "rm", "-f", "-v", politika.GocKabi(ayriAd)).Run()
		for range 60 {
			if b, err := exec.Command("docker", "ps", "-aq", "--filter", "name=^/skylab-deneme-").Output(); err == nil && len(b) == 0 {
				_ = exec.Command("docker", "network", "rm", ag).Run()
				return
			}
			time.Sleep(time.Second)
		}
		t.Error("deneme görevleri kapanmadı")
	})
	dockerKos(t, "", "network", "create", "-d", "overlay", ag)
	servis := func(ad string, argv ...string) {
		dockerKos(t, "", append([]string{"service", "create", "-q", "--no-resolve-image", "--name", ad, "--network", ag}, argv...)...)
	}
	servis(denemeVt, "--env", "POSTGRES_PASSWORD=gecici-deneme", "--env", "POSTGRES_DB=skynotify", pgImaj+"@"+pgOzet)
	servis(denemeUygulama, "--env", "DATABASE_URL=postgres://skynotify_a:"+denemeParolasi+"@"+denemeVt+":5432/skynotify?sslmode=disable",
		pgImaj+"@"+pgOzet, "sleep", "infinity")
	for n := 0; ; n++ { // ilk açılışta sunucu bir kez yeniden başlar; yalnız ağdan bağlanılınca hazırdır
		if kap, err := g.vt.Kap(t.Context()); err == nil && exec.Command("docker", "exec", kap, "pg_isready", "-q", "-h", "127.0.0.1", "-U", "postgres", "-d", "skynotify").Run() == nil {
			break
		}
		if n == 90 {
			t.Fatal("PostgreSQL açılmadı")
		}
		time.Sleep(time.Second)
	}
	g.sql(`CREATE ROLE skynotify NOLOGIN;
CREATE ROLE skynotify_a LOGIN IN ROLE skynotify PASSWORD '` + denemeParolasi + `';
CREATE ROLE skynotify_b LOGIN IN ROLE skynotify PASSWORD 'gecici-deneme-b';
ALTER ROLE skynotify_a SET role = 'skynotify';
ALTER ROLE skynotify_b SET role = 'skynotify';
ALTER DATABASE skynotify OWNER TO skynotify;
ALTER SCHEMA public OWNER TO skynotify;
CREATE TABLE schema_migrations (version bigint NOT NULL PRIMARY KEY, dirty boolean NOT NULL);
ALTER TABLE schema_migrations OWNER TO skynotify;
` + kayit)
	sql, err := exec.Command("bash", "-c", `. ../veritabani/rol/db-rol.sh && db_rol_akis ayir skynotify schema_migrations`).Output()
	if err != nil {
		t.Fatal(err)
	}
	if m := g.sql(string(sql)); !strings.HasSuffix(m, "DB_ROL_TAMAM ayir") {
		t.Fatal(m)
	}
	return g
}

// kapali sahip girişinin kapalı, rollerin yerinde, göç kabının ve ortam dosyasının silinmiş olduğunu; ayrıntı günlüğünde adres
// ya da parola olmadığını denetler.
func (g *gercekDunya) kapali(u politika.Urun) {
	g.t.Helper()
	if d, err := g.vt.SahipDurumu(g.t.Context(), u.Ad); err != nil || d.Acik() {
		g.t.Errorf("sahip girişi %+v %v", d, err)
	}
	if err := g.vt.RolDenetimi(g.t.Context(), u.Veritabani); err != nil {
		g.t.Errorf("rol denetimi: %v", err)
	}
	if h := g.sql("SELECT rolcanlogin::text || (rolpassword IS NULL)::text FROM pg_authid WHERE rolname = 'skynotify_owner'"); h != "falsetrue" {
		g.t.Errorf("sahip rolü %s", h)
	}
	if k, err := g.dk.KapDurumu(g.t.Context(), politika.GocKabi(u.Ad)); err != nil || k.Var() {
		g.t.Errorf("göç kabı duruyor: %+v %v", k, err)
	}
	if l, _ := os.ReadDir(g.dizin); len(l) != 0 {
		g.t.Errorf("ortam dosyası kaldı: %v", l)
	}
	for _, x := range []string{denemeParolasi, "postgres://", denemeVt} {
		if strings.Contains(g.gunluk.String(), x) {
			g.t.Errorf("günlükte %q var:\n%s", x, g.gunluk.String())
		}
	}
}

// Yayınlanmış bir ürün imajı bütün göçlerini sahip girişiyle uygular; nesneler sahibin olur, giriş sonra kapalıdır.
func TestTumlesikGocUrunImaji(t *testing.T) {
	u := katalog(t)
	g := yeniGercek(t, "")
	w := yeniCanli(t)
	w.a.Sahip, w.a.GocKabi, w.a.Canli.Urunler = g.vt, g.dk.YasayanKap, []string{u.Ad}
	is := gocIsi{w.a, g.kosucu(g.dk, u.Imaj, urunOzet)}
	if err := is.Hazirla(t.Context(), u, ""); err != nil {
		t.Fatalf("%v\n%s", err, g.gunluk.String())
	}
	if d, err := g.vt.SahipDurumu(t.Context(), u.Ad); err != nil || d.Acik() {
		t.Fatalf("imaj çekilince giriş açık: %+v %v", d, err)
	}
	if err := is.Kos(t.Context(), u, ""); err != nil {
		t.Fatalf("%v\n%s", err, g.gunluk.String())
	}
	g.kapali(u)
	if k, err := g.vt.GocKaydi(t.Context(), u.Veritabani.Ad, u.Veritabani.AracKilidi); err != nil || !k.Temiz() || k.Surum != "20261226040000" {
		t.Errorf("göç kaydı %+v %v", k, err)
	}
	if n := g.sql("SELECT count(*) > 5 AND bool_and(pg_get_userbyid(relowner) = 'skynotify_owner') FROM pg_class WHERE relkind = 'r' AND relnamespace = 'public'::regnamespace"); n != "t" {
		t.Errorf("tabloların hepsi sahibin değil: %s", n)
	}
	// İkinci koşu uygulanacak göç bulmaz ve yine tutar.
	if err := is.Kos(t.Context(), u, ""); err != nil {
		t.Error(err)
	}
	g.kapali(u)
}

// olenSahip göç işini gerçek bir ajan sürecine koşturur ve kap göçün ortasındayken o süreci öldürür (SIGKILL).
type olenSahip struct {
	*veritabani.Istemci
	g *gercekDunya
}

func (o olenSahip) SahipGirisiyle(context.Context, string, func(context.Context, veritabani.SahipGirisi) error) error {
	t := o.g.t
	c := exec.Command(os.Args[0], "-test.run", "^TestTumlesikGocAjanOlurse$")
	c.Env = append(os.Environ(), "GOC_COCUK="+o.g.dizin)
	var cikti bytes.Buffer
	c.Stdout, c.Stderr = &cikti, &cikti
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	bitti := make(chan error, 1)
	go func() { bitti <- c.Wait() }()
	for n := 0; o.g.sql("SELECT dirty FROM schema_migrations") != "t"; n++ {
		select {
		case err := <-bitti:
			t.Fatalf("ajan süreci göç kabını açmadan bitti: %v\n%s", err, cikti.String())
		case <-time.After(500 * time.Millisecond):
		}
		if n == 120 {
			_ = c.Process.Kill()
			t.Fatal("göç başlamadı")
		}
	}
	if err := c.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-bitti
	panic(surecOldu{})
}

// bakan kabın koşarken kaç kez okunduğunu sayar.
type bakan struct {
	*docker.Istemci
	kosarken func()
}

func (b bakan) KapDurumu(ctx context.Context, ad string) (docker.KapDurumu, error) {
	k, err := b.Istemci.KapDurumu(ctx, ad)
	if k.Kosuyor() {
		b.kosarken()
	}
	return k, err
}

// Ajan süreci göçün ortasında öldürülür. Göç kabı ajandan bağımsız koşmayı sürdürür. Yeniden başlayan ajan girişi kabın
// elinden almaz, ikinci iş başlatmaz: aynı kabın bitmesini bekler, girişi kapatır, sonra yayını baştan ve göçsüz sürdürür.
func TestTumlesikGocAjanOlurse(t *testing.T) {
	u := katalog(t, "sh", "-c", uzunGoc)
	if dizin := os.Getenv("GOC_COCUK"); dizin != "" {
		c := &gercekDunya{t: t, dizin: dizin}
		c.dk, c.vt = istemciler()
		w := yeniCanli(t)
		w.a.Sahip, w.a.Canli.Urunler = c.vt, []string{u.Ad}
		t.Fatalf("göç bitti: %v\n%s", gocIsi{w.a, c.kosucu(c.dk, pgImaj, pgOzet)}.Kos(t.Context(), u, ""), c.gunluk.String())
	}
	g := yeniGercek(t, `INSERT INTO schema_migrations VALUES (`+eskiGoc+`, false);
CREATE TABLE mail_queue (id bigint PRIMARY KEY);
ALTER TABLE mail_queue OWNER TO skynotify;`)

	// Göç, test kilidi bırakana dek ortasında bekler.
	kap, err := g.vt.Kap(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	engel := exec.Command("docker", "exec", "-i", kap, "psql", "-X", "-qAt", "-U", "postgres", "-d", "skynotify", "-f", "-")
	birak, err := engel.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := engel.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = birak.Close(); _ = engel.Wait() })
	if _, err := io.WriteString(birak, "SELECT pg_advisory_lock(7);\n"); err != nil {
		t.Fatal(err)
	}
	for n := 0; g.sql("SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND objid = 7 AND granted") != "1"; n++ {
		if n == 60 {
			t.Fatal("engel kurulmadı")
		}
		time.Sleep(500 * time.Millisecond)
	}

	w := yeniGoclu(t, yeniGoc)
	topluPlan(t, w.gh, func(x map[string]any) {
		x["ad"] = u.Ad
		x["gocler"] = map[string]any{"production_son": eskiGoc, "onceki_acilir": true, "yeni": []any{map[string]any{"surum": yeniGoc,
			"sha256": strings.Repeat("7", 64), "kilit": []string{"mail_queue"}, "dogrulama": "SELECT CASE WHEN to_regclass('public.yeni_tablo') IS NOT NULL THEN 1 ELSE 0 END"}}}
	})
	w.a.Denetci.Goc.Veritabani = g.vt
	w.a.Sahip, w.a.GocKabi = olenSahip{g.vt, g}, g.dk.YasayanKap
	baktigi := 0
	w.a.Canli.GocIsi = g.kosucu(bakan{g.dk, func() {
		if baktigi++; baktigi == 3 { // yeni ajan koşan kabı bekliyor: göç şimdi sürsün
			_ = birak.Close()
		}
	}}, pgImaj, pgOzet)

	w.tur()
	w.bek(gunluk.DurumSuruyor, gocluImaj+":production", onceki, hazirDurumu)
	w.terfi()
	if !w.tur() {
		t.Fatalf("ajan süreci ölmedi\n%s", w.cikti)
	}
	k1, err := g.dk.KapDurumu(t.Context(), politika.GocKabi(u.Ad))
	d, derr := g.vt.SahipDurumu(t.Context(), u.Ad)
	if err := errors.Join(err, derr); err != nil || !k1.Kosuyor() || !d.Giris || w.alan != gocluImaj+"@"+onceki || w.dagitIstekleri != 0 {
		t.Fatalf("ajan ölünce kap %+v, giriş %+v, alan %s, %d dağıtım, %v", k1, d, w.alan, w.dagitIstekleri, err)
	}

	w.yenidenBaslat()
	w.a.Sahip = g.vt
	w.a.SahipDenetle(t.Context())
	if d, err := g.vt.SahipDurumu(t.Context(), u.Ad); err != nil || !d.Acik() {
		t.Fatalf("göç kabı koşarken giriş kapatıldı: %+v %v\n%s", d, err, w.cikti)
	}
	w.tur()
	if baktigi < 3 {
		t.Errorf("koşan kap beklenmedi (%d)\n%s", baktigi, g.gunluk.String())
	}
	g.kapali(u)
	w.bek(gunluk.DurumSuruyor, gocluImaj+"@"+onceki, onceki, terfiDurumu)
	if s := g.sql("SELECT count(*) || min(kim) FROM yeni_tablo"); s != "1skynotify_owner" {
		t.Errorf("göç %q", s)
	}
	for n := 0; w.durumDizisi() == terfiDurumu && n < 5; n++ {
		w.tur()
	}
	w.bek(gunluk.DurumBitti, gocluImaj+"@"+hedef, hedef, terfiDurumu+" | "+basarili)
	if w.dagitIstekleri != 1 || len(w.postalar) != 0 {
		t.Errorf("%d dağıtım, posta %v", w.dagitIstekleri, w.postalar)
	}
	g.kapali(u)
}
