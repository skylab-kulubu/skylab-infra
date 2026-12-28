package veritabani

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// GocKaydi golang-migrate'in tuttuğu kayıttır: tek satır, son sürüm.
type GocKaydi struct {
	Surum string
	// Kirli: aracın "dirty" işareti. Koşan göçte de vardır; yalnız araç kilidi boşken yarıda kalmış göçü gösterir.
	Kirli bool
	// KilitTutan göç aracının oturum kilidini o an tutan oturumların sayısı.
	KilitTutan int
}

// Temiz yarıda kalmış ya da o an koşan göç olmadığını söyler.
func (k GocKaydi) Temiz() bool { return k.Surum != "" && !k.Kirli && k.KilitTutan == 0 }

var reKayit = regexp.MustCompile(`^([0-9]{1,18})\|(true|false)\|([0-9]{1,6})$`)

// GocKaydi kaydı ve göç aracının kilidini tek sorguda okur.
func (i *Istemci) GocKaydi(ctx context.Context, veritabani, aracKilidi string) (GocKaydi, error) {
	s, err := tek(i.oku(ctx, veritabani, `SELECT s.version::text || '|' || s.dirty::text || '|' || (
  SELECT count(*) FROM pg_locks l
  WHERE l.locktype = 'advisory' AND l.granted AND l.objsubid = 1
    AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())
    AND ((l.classid::bigint << 32) | l.objid::bigint) = hashtextextended(`+dize(aracKilidi)+`, 0))::text
FROM schema_migrations s`))
	if err != nil {
		return GocKaydi{}, err
	}
	m := reKayit.FindStringSubmatch(s)
	if m == nil {
		return GocKaydi{}, errors.New("Postgres: göç kaydı beklenen biçimde değil")
	}
	n, _ := strconv.Atoi(m[3])
	return GocKaydi{Surum: m[1], Kirli: m[2] == "true", KilitTutan: n}, nil
}

// Dogrula bir göçün doğrulama sorgusunu koşar: 1 ise göçün nesneleri yerinde, 0 ise yok. Başka her yanıt hatadır
// (ErrSorgu).
//
// Sorgu ürün deposundan gelen metindir; psql'e SQL olarak değil, bir dize değeri olarak verilir. Postgres onu bir imleç
// olarak açar ve imleç tek bir okuma deyimidir: metnin içine saklanmış ikinci bir deyim (COMMIT, DROP) koşmadan reddedilir.
// Böylece metin, içinde koştuğu salt okur işlemden çıkamaz.
func (i *Istemci) Dogrula(ctx context.Context, veritabani, sorgu string) (bool, error) {
	if strings.ContainsRune(sorgu, 0) {
		return false, errors.New("Postgres: doğrulama sorgusunda boş karakter")
	}
	s, err := tek(i.oku(ctx, veritabani, `SET LOCAL statement_timeout = '15s';
SET LOCAL ajan.sorgu = `+dize(sorgu)+`;
DO $$
DECLARE
  c refcursor;
  sonuc text;
  fazla text;
BEGIN
  OPEN c FOR EXECUTE current_setting('ajan.sorgu');
  FETCH c INTO sonuc;
  FETCH c INTO fazla;
  IF FOUND THEN
    sonuc := NULL;
  END IF;
  PERFORM set_config('ajan.sonuc', COALESCE(sonuc, ''), true);
END
$$;
SELECT current_setting('ajan.sonuc')`))
	switch {
	case sorgununHatasi(err):
		return false, fmt.Errorf("%w: %w", ErrSorgu, err)
	case err != nil:
		return false, err
	case s != "0" && s != "1":
		return false, fmt.Errorf("%w: 0 ya da 1 vermedi", ErrSorgu)
	}
	return s == "1", nil
}

// Teshis onaylı bir teşhis sorgusunu koşar, her satırı "<ilk sütun> <ikinci sütun>" olarak verir. Metin Dogrula'daki gibi tek
// bir okuma imlecidir ve süper kullanıcıyla değil, yalnız okuma yetkisi olan pg_read_all_data rolüyle koşar: dosya okuyamaz,
// oturum kapatamaz. Bozuk sorgu ErrSorgu'dur.
func (i *Istemci) Teshis(ctx context.Context, veritabani, sorgu string) ([]string, error) {
	if strings.ContainsRune(sorgu, 0) {
		return nil, errors.New("Postgres: teşhis sorgusunda boş karakter")
	}
	l, err := i.oku(ctx, veritabani, `SET LOCAL ajan.sorgu = `+dize(sorgu)+`;
SET LOCAL ROLE pg_read_all_data;
DO $$
DECLARE
  c refcursor;
  ad text;
  deger text;
  satirlar text[] := '{}';
BEGIN
  OPEN c FOR EXECUTE current_setting('ajan.sorgu');
  FOR n IN 1..50 LOOP
    FETCH c INTO ad, deger;
    EXIT WHEN NOT FOUND;
    satirlar := array_append(satirlar, concat(ad, ' ', deger));
  END LOOP;
  PERFORM set_config('ajan.sonuc', array_to_string(satirlar, chr(10)), true);
END
$$;
SELECT current_setting('ajan.sonuc')`)
	if sorgununHatasi(err) {
		return nil, fmt.Errorf("%w: %w", ErrSorgu, err)
	}
	return l, err
}

// kullaniciTablolari sistem tabloları dışındaki tablolardır (alt sorgu; oid).
const kullaniciTablolari = `SELECT c.oid FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
  WHERE c.relkind IN ('r', 'p', 'm') AND n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast')`

// tablolarSorgusu verilen tabloların, liste boşsa bütün kullanıcı tablolarının oid'leridir. Şeması yazılmamış ad public'tedir.
func tablolarSorgusu(tablolar []string) string {
	if len(tablolar) == 0 {
		return kullaniciTablolari
	}
	return "SELECT to_regclass(CASE WHEN strpos(t, '.') > 0 THEN t ELSE 'public.' || t END)::oid FROM unnest(" + dizeler(tablolar) + ") AS y(t)"
}

// Mesguliyet göçü bekletecek işlerdir.
type Mesguliyet struct {
	// UzunIslem beş dakikadan uzun süredir açık işlemlerin sayısı.
	UzunIslem int
	// EskiKilit göçün tablolarında kilit tutan, beş saniyeden eski işlemlerin sayısı.
	EskiKilit int
}

// Mesgul uzun açık işlemlere ve tablolardaki eski kilitlere bakar. tablolar boşsa bütün tablolara bakılır.
func (i *Istemci) Mesgul(ctx context.Context, veritabani string, tablolar []string) (Mesguliyet, error) {
	s, err := tek(i.oku(ctx, veritabani, `SELECT (
  SELECT count(*) FROM pg_stat_activity
  WHERE datname = current_database() AND pid <> pg_backend_pid() AND now() - xact_start > `+saniye(uzunIslem)+`
)::text || '|' || (
  SELECT count(DISTINCT l.pid) FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
  WHERE l.granted AND l.pid <> pg_backend_pid() AND now() - a.xact_start > `+saniye(eskiKilit)+`
    AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())
    AND l.relation IN (`+tablolarSorgusu(tablolar)+`)
)::text`))
	if err != nil {
		return Mesguliyet{}, err
	}
	n, err := sayilar(s, 2)
	if err != nil {
		return Mesguliyet{}, err
	}
	return Mesguliyet{UzunIslem: int(n[0]), EskiKilit: int(n[1])}, nil
}

// Boylar tabloların toplam ve en büyük boyudur (indeksleriyle, bayt).
type Boylar struct {
	Toplam, EnBuyuk int64
	// Eksik veritabanında bulunmayan tabloların sayısı.
	Eksik int
}

// TabloBoylari tablolar boşsa bütün kullanıcı tablolarını ölçer.
func (i *Istemci) TabloBoylari(ctx context.Context, veritabani string, tablolar []string) (Boylar, error) {
	s, err := tek(i.oku(ctx, veritabani, `SELECT COALESCE(sum(b), 0)::bigint::text || '|' || COALESCE(max(b), 0)::text || '|' || (count(*) - count(b))::text
FROM (SELECT pg_total_relation_size(t.oid) AS b FROM (`+tablolarSorgusu(tablolar)+`) AS t(oid)) AS x`))
	if err != nil {
		return Boylar{}, err
	}
	n, err := sayilar(s, 3)
	if err != nil {
		return Boylar{}, err
	}
	return Boylar{Toplam: n[0], EnBuyuk: n[1], Eksik: int(n[2])}, nil
}

// Indeksler yarıda kalmış bir göçün geride bıraktıklarıdır.
type Indeksler struct {
	// Gecersiz tamamlanmamış indekslerin adları (yarıda kesilen CREATE INDEX CONCURRENTLY).
	Gecersiz []string
	// Kurulan o an kurulan indekslerin sayısı: bağlantısı kopan görevin başlattığı kurulum Postgres'te sürebilir.
	Kurulan int
}

var reIndeks = regexp.MustCompile(`^[a-z_][a-z0-9_.]{0,127}$`)

// Indeksler tamamlanmamış ve o an kurulan indeksleri okur.
func (i *Istemci) Indeksler(ctx context.Context, veritabani string) (Indeksler, error) {
	l, err := i.oku(ctx, veritabani, `SELECT v FROM (
  SELECT 0 AS sira, count(*)::text AS v FROM pg_stat_progress_create_index WHERE datname = current_database()
  UNION ALL
  SELECT 1, indexrelid::regclass::text FROM pg_index WHERE NOT indisvalid
) AS x ORDER BY sira, v`)
	if err != nil {
		return Indeksler{}, err
	}
	if len(l) == 0 {
		return Indeksler{}, errors.New("Postgres: beklenmeyen yanıt")
	}
	n, err := sayilar(l[0], 1)
	if err != nil {
		return Indeksler{}, err
	}
	for _, ad := range l[1:] {
		if !reIndeks.MatchString(ad) {
			return Indeksler{}, errors.New("Postgres: beklenmeyen indeks adı")
		}
	}
	return Indeksler{Gecersiz: l[1:], Kurulan: int(n[0])}, nil
}
