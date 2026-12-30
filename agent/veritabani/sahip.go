package veritabani

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

// Ajanın veritabanına yazdığı tek şey sahip rolünün girişini açıp kapatmaktır. Genel bir "SQL yaz" işlevi yoktur: iki sabit
// metin vardır, ikisi de yalnız sahipYaz'dan geçer. Rol adı çağırandan değil, ajanın gömülü ürün listesinden gelir.

const (
	// EnUzunGoc göç işine tanınan süredir; dolunca işin bağlamı kapanır.
	EnUzunGoc = 15 * time.Minute
	// sahipSuresi parolanın ömrüdür: göç işi ve beş dakika pay. Ajan ölür ve giriş kapatılamazsa parola bununla biter.
	sahipSuresi = EnUzunGoc + 5*time.Minute

	// yazanOturum: bu oturumun deyimleri sunucunun günlüğüne ve etkinlik görünümüne düşmez. Hatanın bağlamı (terse) da
	// deyimin metnini taşır.
	yazanOturum = "-c log_statement=none -c log_min_error_statement=panic -c log_min_duration_statement=-1 -c log_min_duration_sample=-1" +
		" -c log_transaction_sample_rate=0 -c log_duration=off -c log_error_verbosity=terse -c track_activities=off" +
		" -c search_path=pg_catalog -c lc_messages=C -c statement_timeout=20s -c lock_timeout=10s"
	// acmaSuresi sunucudaki sınırların toplamından uzundur: ajan beklemeyi, deyim sunucuda hâlâ koşabilecekken bırakmaz.
	acmaSuresi = 60 * time.Second
	// bosDurma: girişin kilidini alıp da açma metnini almayan oturumu sunucu bu kadar sonra düşürür.
	bosDurma = " -c idle_session_timeout=30s"
)

// kapatmaButcesi kapatmanın bütün denemelerine, kapatmaAraligi iki deneme arasına tanınan süredir (testte kısalır). Bütçe,
// systemd'nin duran birime tanıdığı 90 saniyenin altındadır.
var kapatmaButcesi, kapatmaAraligi = 45 * time.Second, time.Second

// sahipKosulu iki metnin de ilk işidir: iki ajan süreci sıraya girer ve rol, yazmadan önce veritabanının kendi kaydından bir
// daha denetlenir. Süper kullanıcıya, rol yönetebilen role ve uygulamanın rollerine dokunulmaz.
const sahipKosulu = `DO $ajan$
DECLARE
  o text := current_setting('ajan.sahip');
  u text := current_setting('ajan.uygulama');
  r record;
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('skylab-deployer sahip girisi ' || o, 0));
  SELECT rolcanlogin, rolsuper, rolcreaterole INTO r FROM pg_roles WHERE rolname = o;
  IF NOT FOUND THEN RAISE EXCEPTION 'DUR_SAHIP_YOK:'; END IF;
  IF o NOT LIKE '%\_owner' OR o IN (u, u || '_a', u || '_b') OR r.rolsuper OR r.rolcreaterole THEN
    RAISE EXCEPTION 'DUR_SAHIP_UYGUNSUZ:';
  END IF;
`

// sahipKilidiSQL açmanın ilk parçasıdır: kilit, oturum bitene dek açan oturumda kalır. Kapatma aynı kilidi beklediği için
// yarıda kalan bir açma ondan sonra koşamaz.
const sahipKilidiSQL = `SELECT 'hazir' FROM (SELECT pg_advisory_lock(hashtextextended('skylab-deployer sahip girisi ' || current_setting('ajan.sahip'), 0))) k;
`

// sahipAcSQL girişi açar. Zaten açıksa dokunmaz: başka bir sürecin girişi olabilir. Süre sunucunun saatindendir.
const sahipAcSQL = sahipKosulu + `  IF r.rolcanlogin THEN RAISE EXCEPTION 'DUR_SAHIP_ACIK:'; END IF;
  EXECUTE format('ALTER ROLE %I LOGIN PASSWORD %L VALID UNTIL %L', o, current_setting('ajan.dogrulayici'),
    clock_timestamp() + current_setting('ajan.sure')::interval);
END
$ajan$;
SELECT 'acildi';
`

// sahipKapatSQL girişi kapatır, parolayı siler ve rolün oturumlarını sonlandırır. Oturumlar girişin kapandığı işlem
// kaydedildikten sonra sayılır; o sırada bağlanmakta olan bir oturum listeye biraz geç düşebilir, bu yüzden art arda iki kez
// sıfır görülmelidir.
const sahipKapatSQL = sahipKosulu + `  EXECUTE format('ALTER ROLE %I NOLOGIN PASSWORD NULL', o);
END
$ajan$;
DO $ajan$
DECLARE
  n bigint;
  bos int := 0;
BEGIN
  FOR k IN 1..40 LOOP
    PERFORM pg_stat_clear_snapshot();
    SELECT count(pg_terminate_backend(pid)) INTO n FROM pg_stat_activity WHERE usename = current_setting('ajan.sahip');
    bos := CASE WHEN n = 0 THEN bos + 1 ELSE 0 END;
    EXIT WHEN bos = 2;
    PERFORM pg_sleep(0.25);
  END LOOP;
  IF bos < 2 THEN RAISE EXCEPTION 'DUR_SAHIP_OTURUMU: acik=%', n; END IF;
END
$ajan$;
SELECT 'kapandi';
`

// yazilmadi: deyim gönderilmedi (kod boş) ya da veritabanındaki koşul tutmadı; iki durumda da hiçbir şey yazılmadı.
type yazilmadi struct {
	kod   string
	neden error
}

const (
	rolYok      = "DUR_SAHIP_YOK"
	rolUygunsuz = "DUR_SAHIP_UYGUNSUZ"
	girisAcik   = "DUR_SAHIP_ACIK"
)

func (y *yazilmadi) Unwrap() error { return y.neden }
func (y *yazilmadi) Error() string {
	switch y.kod {
	case rolYok:
		return "Postgres: sahip rolü yok"
	case rolUygunsuz:
		return "Postgres: sahip rolüne yazılmadı: süper kullanıcı, rol yönetebiliyor ya da uygulamanın rolü"
	case girisAcik:
		return "Postgres: sahip girişi zaten açık; açılmadı"
	}
	return "sahip rolüne yazılmadı: " + y.neden.Error()
}

var reYazilmadi = regexp.MustCompile("^(" + rolYok + "|" + rolUygunsuz + "|" + girisAcik + "):")

// sahipYaz ajanın veritabanına yazan tek yeridir. metin iki sabitten biridir; değerler ayar olarak girer, metne eklenmez.
// Bütün girdi, doğrulayıcı dahil, psql'in standart girdisindedir. *yazilmadi dışındaki her hatada deyimin koşup koşmadığı
// bilinmez.
//
// izin verilmişse metin iki parçada gider: önce girişin kilidi alınır; metin ancak psql kilidi aldığını söyleyince ve izin o
// anda hata vermezse gönderilir.
func (i *Istemci) sahipYaz(ctx context.Context, v politika.Veritabani, metin, isaret, dogrulayici string, izin func() error) error {
	if err := v.RolHatasi(); err != nil {
		return &yazilmadi{neden: err}
	}
	kap, err := i.Kap(ctx, v.Ad)
	if err != nil {
		return &yazilmadi{neden: err}
	}
	ayarlar := "SET ajan.sahip = " + dize(v.SahipRolu) + ";\nSET ajan.uygulama = " + dize(v.UygulamaRolu) + ";\nSET ajan.sure = " +
		dize(fmt.Sprintf("%d seconds", int(sahipSuresi.Seconds()))) + ";\nSET ajan.dogrulayici = " + dize(dogrulayici) + ";\n"
	cikti, hata := &sinirli{kalan: 1 << 10}, &sinirli{kalan: 1 << 16}
	var girdi io.Reader = strings.NewReader(ayarlar + metin)
	var yazilan io.Writer = cikti
	secenek := yazanOturum
	var iki *ikiParca
	if izin != nil {
		iki = &ikiParca{ilk: strings.NewReader(ayarlar + sahipKilidiSQL), ikinci: strings.NewReader(metin), izin: izin, cikti: cikti,
			hazir: make(chan struct{}), bitti: make(chan struct{})}
		girdi, yazilan, secenek, isaret = iki, iki, secenek+bosDurma, kilitAlindi+isaret
	}
	err = i.komut()(ctx, []string{"docker", "exec", "-i", "-e", "PGOPTIONS=" + secenek, "-e", "PGCONNECT_TIMEOUT=10", kap, "sh", "-c", psql, "sh", v.Ad},
		girdi, yazilan, hata)
	if iki != nil && !iki.kapat() {
		// Metin gönderilmedi: ajan duruyor, kilit alınamadı ya da bağlanılamadı.
		if red := izin(); red != nil {
			err = red
		} else if err != nil {
			err = fmt.Errorf("Postgres: %w", postgresHatasi(ctx, err, hata.metin()))
		} else {
			err = errors.New("Postgres: sahip girişinin kilidi alınamadı")
		}
		return &yazilmadi{neden: err}
	}
	if err != nil {
		err = postgresHatasi(ctx, err, hata.metin())
		var h pgHatasi
		if errors.As(err, &h) && h.kod == durKodu {
			if m := reYazilmadi.FindStringSubmatch(h.metin); m != nil {
				return &yazilmadi{kod: m[1]}
			}
		}
		return fmt.Errorf("Postgres: %w", err)
	}
	if strings.TrimSpace(cikti.metin()) != isaret {
		return errors.New("Postgres: sahip girişinin yazıldığı doğrulanamadı")
	}
	return nil
}

const kilitAlindi = "hazir\n"

// ikiParca psql'in standart girdisi ve çıktısıdır. İkinci parça verilmezse psql girdinin bittiğini görür ve yazmadan çıkar.
type ikiParca struct {
	ilk, ikinci  io.Reader
	izin         func() error
	cikti        *sinirli
	hazir, bitti chan struct{}

	mu               sync.Mutex
	verildi, kapandi bool
}

func (p *ikiParca) Write(b []byte) (int, error) {
	once := strings.HasPrefix(p.cikti.metin(), kilitAlindi)
	n, err := p.cikti.Write(b)
	if !once && strings.HasPrefix(p.cikti.metin(), kilitAlindi) {
		close(p.hazir)
	}
	return n, err
}

func (p *ikiParca) Read(b []byte) (int, error) {
	if n, err := p.ilk.Read(b); err != io.EOF {
		return n, err
	}
	select {
	case <-p.hazir:
	case <-p.bitti:
		return 0, io.EOF
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.verildi && (p.kapandi || p.izin() != nil) {
		p.kapandi = true
		return 0, io.EOF
	}
	p.verildi = true
	return p.ikinci.Read(b)
}

// kapat komut bittikten sonra çağrılır: bekleyen okumayı bırakır ve ikinci parçanın gönderilip gönderilmediğini söyler.
func (p *ikiParca) kapat() bool {
	close(p.bitti)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.kapandi = true
	return p.verildi
}

// sahipAc girişi açar. Ajan duruyorsa (ctx kapandıysa) açma metni gönderilmez. Gönderildikten sonra ajan dursa da deyimin
// bitmesini bekler; docker komutu o anda öldürülürse açan oturum kilidi tuttuğu için kapatma ondan sonra koşar.
func (i *Istemci) sahipAc(ctx context.Context, v politika.Veritabani, p Parola) error {
	d, err := p.dogrulayici()
	if err != nil {
		return &yazilmadi{neden: err}
	}
	duran := ctx
	ctx, iptal := context.WithTimeout(context.WithoutCancel(ctx), acmaSuresi)
	defer iptal()
	return i.sahipYaz(ctx, v, sahipAcSQL, "acildi", d, duran.Err)
}

// sahipKapat girişi kapanana dek, bütçesi dolmadıkça yeniden dener. Çağıranın bağlamı kapanmış olsa da koşar. Rol yoksa
// kapatılacak giriş de yoktur.
func (i *Istemci) sahipKapat(ctx context.Context, v politika.Veritabani) error {
	ctx, iptal := context.WithTimeout(context.WithoutCancel(ctx), kapatmaButcesi)
	defer iptal()
	var son error
	for bekle := kapatmaAraligi; ; bekle *= 2 {
		err := i.sahipYaz(ctx, v, sahipKapatSQL, "kapandi", "", nil)
		var y *yazilmadi
		if errors.As(err, &y) && y.kod == rolYok {
			return nil
		}
		if err == nil || y != nil && y.kod != "" {
			return err
		}
		// Bütçe bir denemenin ortasında dolarsa nedeni bir önceki deneme söyler.
		if son == nil || ctx.Err() == nil {
			son = err
		}
		select {
		case <-ctx.Done():
			return son
		case <-time.After(bekle):
		}
	}
}

// AcikKaldi: göç işi bitti ama sahip girişinin kapandığı doğrulanamadı. Çağıran bunu sessiz bırakmaz: ajan bildirir ve
// sonraki turlarda yeniden kapatmayı dener.
type AcikKaldi struct{ Neden error }

func (a *AcikKaldi) Error() string { return "sahip girişi kapatılamadı: " + a.Neden.Error() }
func (a *AcikKaldi) Unwrap() error { return a.Neden }

// SahipGirisi göç işine verilen giriştir.
type SahipGirisi struct {
	Rol, Veritabani string
	Parola          Parola
}

// urunBul testte değişir; ajanda her zaman gömülü ürün listesidir.
var urunBul = politika.UrunBul

func katalogdan(urun string) (politika.Veritabani, error) {
	u, var_ := urunBul(urun)
	if !var_ {
		return politika.Veritabani{}, errors.New("sahip girişi: ürün listede yok")
	}
	if err := u.Veritabani.RolHatasi(); err != nil {
		return politika.Veritabani{}, fmt.Errorf("sahip girişi: %w", err)
	}
	return u.Veritabani, nil
}

// SahipGirisiyle is'i, ürünün sahip rolünün yirmi dakikalık girişi açıkken koşar: roller denetlenir, giriş açılır, is koşar,
// giriş kapatılır, roller yeniden denetlenir. Girişi açmanın tek yolu budur; kapatma is hata verse, paniklese ya da ctx
// kapansa da koşar. Ajan bu sırada öldürülürse girişi sonraki açılışında kapatır (SahipDurumu, SahipGirisiniKapat).
//
// Çağıran ortak yayın kilidini tutar ve bekleyen göç yoksa çağırmaz. Kapatma başarısızsa hata zincirinde *AcikKaldi vardır.
func (i *Istemci) SahipGirisiyle(ctx context.Context, urun string, is func(ctx context.Context, g SahipGirisi) error) (err error) {
	v, err := katalogdan(urun)
	if err != nil {
		return err
	}
	if err := i.RolDenetimi(ctx, v); err != nil {
		return fmt.Errorf("sahip girişi açılmadı: %w", err)
	}
	p := yeniParola()
	err = i.sahipAc(ctx, v, p)
	var y *yazilmadi
	if errors.As(err, &y) {
		return err // açık bir giriş varsa bu işin değildir: kapatılmaz
	}
	defer func() {
		p.sil()
		if k := i.sahipKapat(ctx, v); k != nil {
			err = errors.Join(err, &AcikKaldi{k})
		} else if err == nil {
			err = i.RolDenetimi(ctx, v)
		}
	}()
	if err != nil {
		return err // açılmış olabilir: kapatılır
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c, iptal := context.WithTimeout(ctx, EnUzunGoc)
	defer iptal()
	return is(c, SahipGirisi{Rol: v.SahipRolu, Veritabani: v.Ad, Parola: p})
}

// SahipDurumu sahip rolünün girişinin o anki halidir.
type SahipDurumu struct {
	// Giris: rol giriş yapabiliyor. Parolasının süresi dolmuş olsa da açık sayılır.
	Giris  bool
	Oturum int
	// RolYok: veritabanının rolleri ayrılmamış, sahip rolü daha kurulmamış.
	RolYok bool
	// Uygunsuz: rol süper kullanıcı ya da rol yönetebiliyor; ajan ona yazmaz.
	Uygunsuz bool
}

// Acik kapatılacak bir şey olduğunu söyler. Rol yoksa kapatılacak bir şey de yoktur.
func (d SahipDurumu) Acik() bool { return d.Giris || d.Oturum > 0 }

var reSahipDurumu = regexp.MustCompile(`^(0|1)\|(0|1)\|(0|1)\|([0-9]{1,6})$`)

// SahipDurumu ürünün sahip girişine bakar; yalnız okur.
func (i *Istemci) SahipDurumu(ctx context.Context, urun string) (SahipDurumu, error) {
	v, err := katalogdan(urun)
	if err != nil {
		return SahipDurumu{}, err
	}
	s, err := tek(i.oku(ctx, v.Ad, `SET LOCAL search_path = pg_catalog;
SET LOCAL ajan.sahip = `+dize(v.SahipRolu)+`;
SELECT count(*) || '|' || count(*) FILTER (WHERE rolcanlogin) || '|' || count(*) FILTER (WHERE rolsuper OR rolcreaterole) || '|' ||
  (SELECT count(*) FROM pg_stat_activity WHERE usename = current_setting('ajan.sahip'))
FROM pg_roles WHERE rolname = current_setting('ajan.sahip')`))
	if err != nil {
		return SahipDurumu{}, err
	}
	if !reSahipDurumu.MatchString(s) {
		return SahipDurumu{}, errors.New("Postgres: sahip girişinin durumu beklenen biçimde değil")
	}
	n, err := sayilar(s, 4)
	if err != nil {
		return SahipDurumu{}, err
	}
	return SahipDurumu{RolYok: n[0] == 0, Giris: n[1] == 1, Uygunsuz: n[2] == 1, Oturum: int(n[3])}, nil
}

// SahipGirisiniKapat açık kalmış girişi kapatır. Çağıran ortak yayın kilidini tutar ve o ürünün göç işinin koşmadığını bilir.
func (i *Istemci) SahipGirisiniKapat(ctx context.Context, urun string) error {
	v, err := katalogdan(urun)
	if err != nil {
		return err
	}
	if d, err := i.SahipDurumu(ctx, urun); err == nil && d.Uygunsuz {
		return &yazilmadi{kod: rolUygunsuz}
	}
	return i.sahipKapat(ctx, v)
}
