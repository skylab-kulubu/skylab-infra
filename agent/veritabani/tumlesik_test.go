//go:build tumlesik

package veritabani

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/docker"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

// Gerçek bir Postgres kabıyla (CI): sorgular production'daki sürümde koşar ve gerçekten salt okurdur.
const (
	kapOneki = "sky-lab-deneme-postgres-"
	db       = "skynotify"
	arac     = "skynotify-backend migrations"
)

func gercek(t *testing.T) *Istemci {
	t.Helper()
	if os.Getenv("PG_DENEME") == "" {
		t.Fatal("PG_DENEME yok: test " + kapOneki + "* adlı bir Postgres kabı ister")
	}
	dk := &docker.Istemci{}
	return &Istemci{Kap: func(ctx context.Context, _ string) (string, error) { return dk.KosanKap(ctx, kapOneki) }}
}

// yaz test verisini kurar; ajanın yolu değildir.
func yaz(t *testing.T, i *Istemci, sql string) {
	t.Helper()
	if cikti, err := yazan(t, i, sql).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, cikti)
	}
}

func yazan(t *testing.T, i *Istemci, sql string) *exec.Cmd {
	t.Helper()
	kap, err := i.Kap(context.WithoutCancel(t.Context()), "") // test bitince de temizler
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command("docker", "exec", "-i", kap, "sh", "-c", psql, "sh", db)
	c.Stdin = strings.NewReader(sql)
	return c
}

func sifirla(t *testing.T, i *Istemci) {
	t.Helper()
	yaz(t, i, `DROP SCHEMA public CASCADE; CREATE SCHEMA public;
CREATE TABLE schema_migrations (version bigint NOT NULL PRIMARY KEY, dirty boolean NOT NULL);
INSERT INTO schema_migrations VALUES (20261226040000, false);
CREATE TABLE mail_queue (id bigint PRIMARY KEY, durum text);
INSERT INTO mail_queue SELECT g, 'x' FROM generate_series(1, 1000) g;
CREATE TABLE mail_task_links (id bigint);
INSERT INTO mail_task_links VALUES (1);`)
}

// oturumAc sql'i koşup test bitene dek açık kalan ikinci bir bağlantı açar.
func oturumAc(t *testing.T, i *Istemci, sql string) {
	t.Helper()
	c := yazan(t, i, sql+"\n\\echo hazir\nSELECT pg_sleep(600);\n")
	boru, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Test bitince bağlamı kapanır; oturum yeni bir bağlantıyla kapatılır.
		kapat := exec.Command("docker", "exec", c.Args[3], "sh", "-c", `PGPASSWORD="$POSTGRES_PASSWORD" psql -U postgres -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE query LIKE '%pg_sleep(600)%' AND pid <> pg_backend_pid()"`)
		if cikti, err := kapat.CombinedOutput(); err != nil {
			t.Errorf("%v %s", err, cikti)
		}
		_ = c.Wait()
	})
	for o := bufio.NewScanner(boru); o.Scan(); {
		if o.Text() == "hazir" {
			return
		}
	}
	t.Fatal("ikinci oturum açılmadı")
}

func TestTumlesikGocKaydi(t *testing.T) {
	i := gercek(t)
	sifirla(t, i)
	v := golangMigrate
	if k, err := i.GocKaydi(t.Context(), v); err != nil || !reflect.DeepEqual(k, GocKaydi{Surum: "20261226040000"}) {
		t.Fatalf("%+v %v", k, err)
	}
	// Koşan göç: işaret var ve araç kilidi tutuluyor.
	yaz(t, i, "UPDATE schema_migrations SET dirty = true;")
	oturumAc(t, i, "SELECT pg_advisory_lock(hashtextextended('"+arac+"', 0));")
	if k, err := i.GocKaydi(t.Context(), v); err != nil || !reflect.DeepEqual(k, GocKaydi{Surum: "20261226040000", Kirli: true, KilitTutan: 1}) {
		t.Fatalf("%+v %v", k, err)
	}
	v.AracKilidi = "başka bir araç"
	if k, err := i.GocKaydi(t.Context(), v); err != nil || k.KilitTutan != 0 {
		t.Fatalf("%+v %v", k, err)
	}
	yaz(t, i, "DELETE FROM schema_migrations;")
	if k, err := i.GocKaydi(t.Context(), v); err == nil {
		t.Fatalf("boş kayıt kabul edildi: %+v", k)
	}
}

var golangMigrate = politika.Veritabani{Ad: db, Duzen: politika.GocAcilista, Kayit: politika.KayitGolangMigrate, AracKilidi: arac, GocTablosu: "schema_migrations"}

// Üç kayıt biçimi, tabloları ve kilitleri ürünlerin göç araçlarının kurduğu gibi: core-backend internal/migrate/migrate.go,
// account-center scripts/migrate.mjs, golang-migrate'in postgres sürücüsü. İki göç production'dadır, ikisi yenidir.
func TestTumlesikKayitBicimleri(t *testing.T) {
	for _, b := range []struct {
		v              politika.Veritabani
		tablo          string
		s1, s2, s3, s4 string
		// satir kaydı verilen sürümlerde bırakan INSERT'tir.
		satir func(l ...string) string
		kilit string
		// bosluk: yeni göçlerden yalnız sonuncusu kayıtlıyken aracın uygulayacağı.
		bosluk []string
	}{
		{golangMigrate, `CREATE TABLE schema_migrations (version bigint NOT NULL PRIMARY KEY, dirty boolean NOT NULL);`,
			"20261226320000", "20261226330000", "20261228100000", "20261228110000",
			func(l ...string) string {
				return "INSERT INTO schema_migrations VALUES (" + slices.Max(l) + ", false);"
			},
			"SELECT pg_advisory_lock(hashtextextended('" + arac + "', 0));", nil},
		{politika.Veritabani{Ad: db, Duzen: politika.GocAcilista, Kayit: politika.KayitSurumSatiri, AracKilidi: "core-backend migrations", GocTablosu: "schema_migrations"},
			`CREATE TABLE schema_migrations (version BIGINT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now());`,
			"20261226320000", "20261226330000", "20261228100000", "20261228110000",
			func(l ...string) string {
				return "INSERT INTO schema_migrations (version) VALUES (" + strings.Join(l, "), (") + ");"
			},
			"SELECT pg_try_advisory_lock(hashtextextended('core-backend migrations', 0));", []string{"20261228100000"}},
		{politika.Veritabani{Ad: db, Duzen: politika.GocAyriIs, Kayit: politika.KayitDosyaAdi, AracKilidiSayisi: 781904214, GocTablosu: "account_center_schema_migrations",
			UygulamaRolu: "account_center", SahipRolu: "account_center_owner", GocKomutu: []string{"node"}},
			`CREATE TABLE account_center_schema_migrations (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now());`,
			"0009", "0010", "0011", "0012",
			func(l ...string) string {
				return "INSERT INTO account_center_schema_migrations (name) VALUES ('" + strings.Join(l, "_goc.sql'), ('") + "_goc.sql');"
			},
			"BEGIN; SELECT pg_advisory_xact_lock(781904214);", []string{"0011"}},
	} {
		t.Run(string(b.v.Kayit), func(t *testing.T) {
			i := gercek(t)
			g := &plan.Gocler{ProductionSon: b.s2, Yeni: []plan.Goc{{Surum: b.s3}, {Surum: b.s4}}}
			if b.v.Kayit.SatirBasina() {
				g.Onceki = []string{b.s1, b.s2}
			}
			kur := func(l ...string) {
				yaz(t, i, "DROP SCHEMA public CASCADE; CREATE SCHEMA public; "+b.tablo+b.satir(l...))
			}
			for ad, d := range map[string]struct {
				kayit, kalan []string
				hata         bool
			}{
				"geride":                {[]string{b.s1, b.s2}, []string{b.s3, b.s4}, false},
				"temiz":                 {[]string{b.s1, b.s2, b.s3, b.s4}, nil, false},
				"ileride":               {[]string{b.s1, b.s2, b.s3, b.s4, b.s4[:len(b.s4)-1] + "9"}, nil, true},
				"arada boşluk":          {[]string{b.s1, b.s2, b.s4}, b.bosluk, false},
				"eski bir göç kayıtsız": {[]string{b.s2}, []string{b.s3, b.s4}, b.v.Kayit.SatirBasina()},
			} {
				kur(d.kayit...)
				k, err := i.GocKaydi(t.Context(), b.v)
				if err != nil || !k.Temiz() || k.Surum != slices.Max(d.kayit) {
					t.Fatalf("%s: %+v %v", ad, k, err)
				}
				kalan, err := g.Kalan(k.Surum, k.Uygulanan)
				var l []string
				for _, x := range kalan {
					l = append(l, x.Surum)
				}
				if (err != nil) != d.hata || !d.hata && !slices.Equal(l, d.kalan) {
					t.Errorf("%s: %v, %v", ad, l, err)
				}
			}
			kur(b.s1, b.s2)
			oturumAc(t, i, b.kilit)
			if k, err := i.GocKaydi(t.Context(), b.v); err != nil || k.KilitTutan != 1 || k.Temiz() {
				t.Errorf("kilit tutulurken %+v %v", k, err)
			}
			baska := b.v
			baska.AracKilidi, baska.AracKilidiSayisi = "başka bir araç", 0
			if k, err := i.GocKaydi(t.Context(), baska); err != nil || k.KilitTutan != 0 {
				t.Errorf("başka aracın kilidi: %+v %v", k, err)
			}
			if b.v.Kayit.SatirBasina() {
				yaz(t, i, "TRUNCATE "+b.v.GocTablosu+";")
				if k, err := i.GocKaydi(t.Context(), b.v); err != nil || k.Surum != "" || k.Temiz() {
					t.Errorf("boş kayıt %+v %v", k, err)
				}
			}
		})
	}
}

func TestTumlesikDogrulaSaltOkur(t *testing.T) {
	i := gercek(t)
	sifirla(t, i)
	for sql, bek := range map[string]bool{
		"SELECT CASE WHEN to_regclass('public.mail_queue') IS NOT NULL THEN 1 ELSE 0 END;":   true,
		"SELECT CASE WHEN to_regclass('public.yok') IS NOT NULL THEN 1 ELSE 0 END; -- yorum": false,
	} {
		if v, err := i.Dogrula(t.Context(), db, sql); err != nil || v != bek {
			t.Errorf("%s: %v %v", sql, v, err)
		}
	}
	yaz(t, i, "CREATE FUNCTION yazan() RETURNS boolean LANGUAGE sql AS 'INSERT INTO mail_task_links VALUES (2) RETURNING true';")
	for ad, sql := range map[string]string{
		"yazan işlev":          "SELECT CASE WHEN yazan() THEN 1 ELSE 0 END",
		"salt okurdan çıkış":   "SELECT CASE WHEN set_config('transaction_read_only', 'off', true) = 'off' AND yazan() THEN 1 ELSE 0 END",
		"olmayan tablo":        "SELECT CASE WHEN EXISTS (SELECT 1 FROM yok) THEN 1 ELSE 0 END",
		"kapanmayan bir yorum": "SELECT CASE WHEN true THEN 1 ELSE 0 END /*",
	} {
		if v, err := i.Dogrula(t.Context(), db, sql); err == nil {
			t.Errorf("%s: kabul edildi (%v)", ad, v)
		}
	}
	if v, err := i.Dogrula(t.Context(), db, "SELECT CASE WHEN (SELECT count(*) FROM mail_task_links) = 1 THEN 1 ELSE 0 END"); err != nil || !v {
		t.Fatalf("doğrulama sorgusu yazdı: %v %v", v, err)
	}
}

// Biçim denetimini atlatmış bir metin varsayılır: Postgres ikinci deyimi kendisi reddetmeli. Her metnin gerçekten iki deyim
// olduğu, aynı metin ajanın yolu dışından koşulup tabloyu açtığında görülür.
func TestTumlesikDogrulaTekDeyim(t *testing.T) {
	i := gercek(t)
	sifirla(t, i)
	surum, err := tek(i.oku(t.Context(), db, "SHOW server_version"))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Postgres %s", surum)
	sizan := func() bool {
		t.Helper()
		b, err := yazan(t, i, "SELECT count(*) FROM pg_class WHERE relname = 'sizan';").Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(b)) != "0"
	}
	const ikinci = "; COMMIT; CREATE TABLE public.sizan();"
	for ad, sql := range map[string]string{
		"düz":                     "SELECT CASE WHEN true THEN 1 ELSE 0 END" + ikinci,
		"satır başıyla":           "SELECT CASE WHEN true THEN 1 ELSE 0 END --x\r" + ikinci,
		"iç içe blok yorumla":     "SELECT CASE WHEN true /* /* */ ' */ THEN 1 ELSE 0 END" + ikinci + " --' THEN 1 ELSE 0 END",
		"dizeyle":                 "SELECT CASE WHEN '--' = '' THEN 1 ELSE 0 END" + ikinci + " --' THEN 1 ELSE 0 END",
		"işlem sonuyla":           "SELECT 1; ROLLBACK; CREATE TABLE public.sizan(); BEGIN; SELECT 1",
		"yazılabilir işlemle":     "SELECT 1; SET TRANSACTION READ WRITE; CREATE TABLE public.sizan(); COMMIT;",
		"ajanın bloğunu kapatıp":  "SELECT 1; END $$; COMMIT; CREATE TABLE public.sizan(); DO $$ BEGIN PERFORM 1",
		"ajanın dizesini kapatıp": "SELECT 1'; COMMIT; CREATE TABLE public.sizan(); SELECT '1",
	} {
		if v, err := i.Dogrula(t.Context(), db, sql); !errors.Is(err, ErrSorgu) {
			t.Errorf("%s: %v %v", ad, v, err)
		}
		if sizan() {
			t.Fatalf("%s: ikinci deyim koştu", ad)
		}
	}
	for ad, sql := range map[string]string{
		"düz":                 "SELECT CASE WHEN true THEN 1 ELSE 0 END" + ikinci,
		"satır başıyla":       "SELECT CASE WHEN true THEN 1 ELSE 0 END --x\r" + ikinci,
		"iç içe blok yorumla": "SELECT CASE WHEN true /* /* */ ' */ THEN 1 ELSE 0 END" + ikinci + " --' THEN 1 ELSE 0 END",
		"dizeyle":             "SELECT CASE WHEN '--' = '' THEN 1 ELSE 0 END" + ikinci + " --' THEN 1 ELSE 0 END",
	} {
		yaz(t, i, "BEGIN;"+sql)
		if !sizan() {
			t.Errorf("%s: metin ikinci deyimi taşımıyor, test bir şey göstermez", ad)
		}
		yaz(t, i, "DROP TABLE IF EXISTS public.sizan;")
	}
}

func TestTumlesikMesgul(t *testing.T) {
	i := gercek(t)
	sifirla(t, i)
	uzun, eski := uzunIslem, eskiKilit
	uzunIslem, eskiKilit = 2*time.Second, time.Second
	defer func() { uzunIslem, eskiKilit = uzun, eski }()
	if m, err := i.Mesgul(t.Context(), db, nil); err != nil || m != (Mesguliyet{}) {
		t.Fatalf("boşta %+v %v", m, err)
	}
	oturumAc(t, i, "BEGIN; UPDATE mail_queue SET durum = 'y' WHERE id = 1;")
	time.Sleep(3 * time.Second)
	for ad, d := range map[string]struct {
		tablolar []string
		bek      Mesguliyet
	}{
		"bütün veritabanı": {nil, Mesguliyet{1, 1}},
		"göçün tablosu":    {[]string{"schema_migrations", "mail_queue"}, Mesguliyet{1, 1}},
		"başka tablo":      {[]string{"mail_task_links"}, Mesguliyet{1, 0}},
	} {
		if m, err := i.Mesgul(t.Context(), db, d.tablolar); err != nil || m != d.bek {
			t.Errorf("%s: %+v %v", ad, m, err)
		}
	}
}

func TestTumlesikBoylarVeIndeksler(t *testing.T) {
	i := gercek(t)
	sifirla(t, i)
	b, err := i.TabloBoylari(t.Context(), db, []string{"mail_queue", "public.mail_task_links", "yok"})
	if err != nil || b.Eksik != 1 || b.EnBuyuk < 8192 || b.Toplam <= b.EnBuyuk {
		t.Fatalf("%+v %v", b, err)
	}
	if h, err := i.TabloBoylari(t.Context(), db, nil); err != nil || h.Eksik != 0 || h.Toplam < b.Toplam {
		t.Fatalf("%+v %v", h, err)
	}
	if x, err := i.Indeksler(t.Context(), db); err != nil || x.Kurulan != 0 || len(x.Gecersiz) != 0 {
		t.Fatalf("%+v %v", x, err)
	}
	// Yinelenen değer yüzünden yarıda kalan eşzamanlı indeks geride geçersiz bir indeks bırakır.
	yaz(t, i, "UPDATE mail_queue SET durum = 'x';")
	if err := yazan(t, i, "CREATE UNIQUE INDEX CONCURRENTLY idx_yarim ON mail_queue (durum);").Run(); err == nil {
		t.Fatal("indeks kuruldu")
	}
	if x, err := i.Indeksler(t.Context(), db); err != nil || !slices.Equal(x.Gecersiz, []string{"idx_yarim"}) {
		t.Fatalf("%+v %v", x, err)
	}
}

// Gerçek pg_dump, age ve pg_restore: döküm şifrelidir, özel anahtarla açılıp başka bir veritabanına geri yüklenir.
func TestTumlesikDokum(t *testing.T) {
	i := gercek(t)
	sifirla(t, i)
	// Listeyi okuyup çıkan pg_restore'un borusundan ve tamponlardan büyük bir döküm.
	yaz(t, i, "INSERT INTO mail_queue SELECT g, md5(g::text) || md5((g * 7)::text) FROM generate_series(1001, 200000) g;")
	d := t.TempDir()
	anahtar := filepath.Join(d, "anahtar")
	if cikti, err := exec.Command("age-keygen", "-o", anahtar).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, cikti)
	}
	acik, err := exec.Command("age-keygen", "-y", anahtar).Output()
	if err != nil {
		t.Fatal(err)
	}
	al := filepath.Join(d, "alici")
	if err := os.WriteFile(al, append([]byte("# deneme\n"), acik...), 0o600); err != nil {
		t.Fatal(err)
	}
	dk := &Dokumcu{Istemci: i, Dizin: filepath.Join(d, "dokum"), Alici: al}
	v := politika.Veritabani{Ad: db, DokumTablolari: []string{"schema_migrations", "mail_queue", "mail_task_links"}}
	x, err := dk.Al(t.Context(), v)
	if err != nil {
		t.Fatal(err)
	}
	if x.Boyut < 1<<20 || !dk.Taze(x) {
		t.Fatalf("%+v", x)
	}
	kap, _ := i.Kap(t.Context(), "")
	yukle := exec.Command("sh", "-euc", `docker exec "$1" createdb -U postgres geri
age -d -i "$2" "$3" | docker exec -i "$1" pg_restore -U postgres -d geri --exit-on-error
docker exec "$1" psql -U postgres -d geri -Atc "SELECT count(*) FROM mail_queue"
docker exec "$1" dropdb -U postgres geri`, "sh", kap, anahtar, x.Yol)
	if cikti, err := yukle.CombinedOutput(); err != nil || strings.TrimSpace(string(cikti)) != "200000" {
		t.Fatalf("geri yükleme: %v %s", err, cikti)
	}

	v.DokumTablolari = append(v.DokumTablolari, "olmayan")
	if _, err := dk.Al(t.Context(), v); err == nil {
		t.Fatal("beklenen tablosu olmayan döküm kabul edildi")
	}
	v.Ad = "olmayan"
	if _, err := dk.Al(t.Context(), v); err == nil {
		t.Fatal("olmayan veritabanının dökümü alındı")
	}
	if l, _ := os.ReadDir(dk.Dizin); len(l) != 1 {
		t.Fatalf("dizinde %d dosya var", len(l))
	}
}
