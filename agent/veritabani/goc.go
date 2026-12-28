package veritabani

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

// GocKaydi göç aracının kaydıdır. Biçimini ürünün kataloğu söyler (politika.KayitBicimi).
type GocKaydi struct {
	// Surum kayıttaki son (en yüksek) sürümdür; hiç göç kaydedilmemişse boştur.
	Surum string
	// Uygulanan: göç başına satır tutan araçta kayıttaki bütün sürümler, sıralı. golang-migrate'te nil'dir: o yalnız son sürümü
	// tutar.
	Uygulanan []string
	// Kirli: golang-migrate'in "dirty" işareti. Koşan göçte de vardır; yalnız araç kilidi boşken yarıda kalmış göçü gösterir.
	Kirli bool
	// KilitTutan göç aracının kilidini o an tutan oturumların sayısı.
	KilitTutan int
}

// Temiz yarıda kalmış ya da o an koşan göç olmadığını söyler. Göç başına satır tutan araç yarıda kalan göçü kaydına yazmaz:
// orada eksik göç kalıp kalmadığına da bakılmalı (plan.Gocler.Tamam).
func (k GocKaydi) Temiz() bool { return k.Surum != "" && !k.Kirli && k.KilitTutan == 0 }

// Uygulandi aracın bu sürümü uygulanmış saydığını söyler.
func (k GocKaydi) Uygulandi(surum string) bool {
	if k.Uygulanan == nil {
		return surum <= k.Surum
	}
	return slices.Contains(k.Uygulanan, surum)
}

// Yazili sürümün kayıtta adıyla geçtiğini söyler. golang-migrate'te yalnız son sürüm geçer.
func (k GocKaydi) Yazili(surum string) bool {
	return surum == k.Surum || slices.Contains(k.Uygulanan, surum)
}

// AyniKayit iki okumada aynı göçlerin kayıtlı olduğunu söyler. Kilit karşılaştırılmaz.
func (k GocKaydi) AyniKayit(o GocKaydi) bool {
	return k.Surum == o.Surum && k.Kirli == o.Kirli && slices.Equal(k.Uygulanan, o.Uygulanan)
}

// Iz kaydın bir metne sığan halidir: iki okumada aynıysa aynı göçler kayıtlıdır (yarıda kalan göçe bakmaz).
func (k GocKaydi) Iz() string {
	if k.Uygulanan == nil {
		return k.Surum
	}
	return strings.Join(k.Uygulanan, ",")
}

// enCokGoc: kayıttan okunan en çok göç.
const enCokGoc = 5000

var (
	reTekKayit = regexp.MustCompile(`^([0-9]{1,18})\|(true|false)\|([0-9]{1,6})$`)
	reSurum    = regexp.MustCompile(`^([0-9]{14})$`)
	reDosyaAdi = regexp.MustCompile(`^([0-9]{4})_[a-z0-9_]{1,200}\.sql$`)
)

// kilitTutan araç kilidini tutan oturumları sayan alt sorgudur. İki sayılı danışma kilitlerinde objsubid 2'dir, onlar sayılmaz.
func kilitTutan(v politika.Veritabani) string {
	anahtar := strconv.FormatInt(v.AracKilidiSayisi, 10)
	if v.AracKilidi != "" {
		anahtar = "hashtextextended(" + dize(v.AracKilidi) + ", 0)"
	}
	return `(
  SELECT count(*) FROM pg_locks l
  WHERE l.locktype = 'advisory' AND l.granted AND l.objsubid = 1
    AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())
    AND ((l.classid::bigint << 32) | l.objid::bigint) = ` + anahtar + `)::text`
}

// kayitSorgusu kaydı ve araç kilidini tek sorguda okur. Göç başına satır tutan kayıtta ilk satır kilittir, ardından göçler
// gelir. Tablonun adı sorguya olduğu gibi girer: katalogdan gelir ve KayitHatasi'ndan geçmiştir.
func kayitSorgusu(v politika.Veritabani) string {
	if !v.Kayit.SatirBasina() {
		return `SELECT s.version::text || '|' || s.dirty::text || '|' || ` + kilitTutan(v) + `
FROM ` + v.GocTablosu + ` s`
	}
	sutun := "version::text"
	if v.Kayit == politika.KayitDosyaAdi {
		sutun = "name"
	}
	return `SELECT v FROM (
  SELECT 0 AS sira, ` + kilitTutan(v) + ` AS v
  UNION ALL
  SELECT 1, s.v FROM (SELECT ` + sutun + ` AS v FROM ` + v.GocTablosu + ` LIMIT ` + strconv.Itoa(enCokGoc+1) + `) AS s
) AS x ORDER BY sira, v`
}

var errKayitBicimi = errors.New("Postgres: göç kaydı beklenen biçimde değil")

// GocKaydi kaydı ve göç aracının kilidini tek sorguda okur.
func (i *Istemci) GocKaydi(ctx context.Context, v politika.Veritabani) (GocKaydi, error) {
	if err := v.KayitHatasi(); err != nil {
		return GocKaydi{}, err
	}
	l, err := i.oku(ctx, v.Ad, kayitSorgusu(v))
	if v.Kayit.SatirBasina() && err == nil {
		return satirKaydi(v.Kayit, l)
	}
	s, err := tek(l, err)
	if err != nil {
		return GocKaydi{}, err
	}
	m := reTekKayit.FindStringSubmatch(s)
	if m == nil {
		return GocKaydi{}, errKayitBicimi
	}
	n, _ := strconv.Atoi(m[3])
	return GocKaydi{Surum: m[1], Kirli: m[2] == "true", KilitTutan: n}, nil
}

// satirKaydi göç başına bir satır tutan kaydın yanıtını çözer. Sürümü tanınmayan ya da bir başkasıyla aynı olan satır
// atlanmaz, hatadır: kaydın bir bölümünü görmeyen okuma eksik göçü tam sayabilirdi.
func satirKaydi(b politika.KayitBicimi, l []string) (GocKaydi, error) {
	bicim := reSurum
	if b == politika.KayitDosyaAdi {
		bicim = reDosyaAdi
	}
	if len(l) == 0 || len(l) > enCokGoc+1 {
		return GocKaydi{}, errKayitBicimi
	}
	n, err := sayilar(l[0], 1)
	if err != nil {
		return GocKaydi{}, err
	}
	k := GocKaydi{KilitTutan: int(n[0]), Uygulanan: []string{}}
	for _, s := range l[1:] {
		m := bicim.FindStringSubmatch(s)
		if m == nil {
			return GocKaydi{}, errKayitBicimi
		}
		k.Uygulanan = append(k.Uygulanan, m[1])
	}
	slices.Sort(k.Uygulanan)
	if len(slices.Compact(slices.Clone(k.Uygulanan))) != len(k.Uygulanan) {
		return GocKaydi{}, errKayitBicimi
	}
	if len(k.Uygulanan) > 0 {
		k.Surum = k.Uygulanan[len(k.Uygulanan)-1]
	}
	return k, nil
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
