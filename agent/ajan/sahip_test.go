package ajan

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/kilit"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

const ayriAd = "skynotify-backend"

// sahipDunya göçü ayrı işte uygulanan bir ürünün veritabanıdır; ajan canlı kiptedir ve ürün açıktır.
type sahipDunya struct {
	*canliDunya
	durum               veritabani.SahipDurumu
	durumHata, kapatHat error
	kap                 bool
	durumlar            map[string]veritabani.SahipDurumu // öteki ürünler
	hatalar             map[string]error
	bakislar            map[string]int
	kapHata, postaHata  error
	kapatinca           func()
	bakis, kapatma      int
}

func (s *sahipDunya) SahipDurumu(ctx context.Context, urun string) (veritabani.SahipDurumu, error) {
	s.bakis++
	if s.bakislar == nil {
		s.bakislar = map[string]int{}
	}
	s.bakislar[urun]++
	if d, baska := s.durumlar[urun]; baska {
		if _, sinirli := ctx.Deadline(); !sinirli {
			s.t.Errorf("%s: kapalı ürüne süresiz bakılıyor", urun)
		}
		return d, s.hatalar[urun]
	}
	if urun != ayriAd {
		s.t.Errorf("%s ürününe bakıldı", urun)
	}
	return s.durum, s.durumHata
}

func (s *sahipDunya) SahipGirisiniKapat(_ context.Context, urun string) error {
	if s.kapatma++; urun != ayriAd {
		s.t.Errorf("%s ürününün girişi kapatılıyor", urun)
	}
	if _, err := kilit.Dene(s.a.OrtakKilit); !errors.Is(err, kilit.ErrTutuluyor) {
		s.t.Errorf("kapatırken ortak kilit tutulmuyor: %v", err)
	}
	if s.kapatinca != nil {
		s.kapatinca()
	}
	if s.kapatHat == nil {
		s.durum = veritabani.SahipDurumu{}
	}
	return s.kapatHat
}

func (s *sahipDunya) SahipGirisiyle(ctx context.Context, _ string, is func(ctx context.Context, g veritabani.SahipGirisi) error) error {
	s.durum = veritabani.SahipDurumu{Giris: true}
	err := is(ctx, veritabani.SahipGirisi{Rol: "skynotify_owner"})
	return errors.Join(err, s.SahipGirisiniKapat(ctx, ayriAd))
}

func yeniSahip(t *testing.T) *sahipDunya {
	t.Helper()
	s := &sahipDunya{canliDunya: yeniCanli(t)}
	u, _ := politika.UrunBul(ayriAd)
	u.Veritabani.Duzen = politika.GocAyriIs
	acilista, _ := politika.UrunBul(ayriAd)
	acilista.Ad = "acilista"
	gocsuz, _ := politika.UrunBul("skymail-frontend")
	s.a.urunler = func() []politika.Urun { return []politika.Urun{gocsuz, acilista, u} }
	s.a.Sahip = s
	s.a.GocKabi = func(_ context.Context, ad string) (bool, error) {
		if _, baska := s.durumlar[strings.TrimPrefix(ad, "skylab-goc-")]; ad != "skylab-goc-"+ayriAd && !baska {
			t.Errorf("göç kabı %q", ad)
		}
		return s.kap, s.kapHata
	}
	s.a.Canli.Urunler = append(s.a.Canli.Urunler, ayriAd)
	asil := s.a.Canli.Uyari
	s.a.Canli.Uyari = uyariIsi(func(ctx context.Context, konu string, l []rapor.Satir) error {
		if s.postaHata != nil {
			return s.postaHata
		}
		return asil.Gonder(ctx, konu, l)
	})
	return s
}

type uyariIsi func(ctx context.Context, konu string, l []rapor.Satir) error

func (u uyariIsi) Gonder(ctx context.Context, konu string, l []rapor.Satir) error {
	return u(ctx, konu, l)
}

// tur ajanın döngüsünün bir turunun başıdır; saat yarım dakika ilerler.
func (s *sahipDunya) tur() {
	s.a.SahipDenetle(s.t.Context())
	s.simdi = s.simdi.Add(30 * time.Second)
}

func (s *sahipDunya) bek(ad string, kapatma, posta int, metinler ...string) {
	s.t.Helper()
	c := s.cikti.String()
	if s.kapatma != kapatma || len(s.postalar) != posta {
		s.t.Errorf("%s: %d kapatma, %d posta; beklenen %d, %d\n%s", ad, s.kapatma, len(s.postalar), kapatma, posta, c)
	}
	for _, m := range metinler {
		if !strings.Contains(c, m) {
			s.t.Errorf("%s: çıktıda %q yok\n%s", ad, m, c)
		}
	}
	if strings.Contains(c, rapor.GizliIleti) {
		s.t.Errorf("%s: izinsiz satır\n%s", ad, c)
	}
}

// Ajan açma ile kapama arasında öldürülmüş: sonraki açılışın ilk işi girişi kapatmak ve bildirmektir.
func TestSahipAcilistaKapanir(t *testing.T) {
	s := yeniSahip(t)
	func() {
		defer func() { _ = recover() }()
		_ = s.a.sahipGirisiyle(t.Context(), ayriAd, func(context.Context, veritabani.SahipGirisi) error { panic(surecOldu{}) })
	}()
	if !s.durum.Giris || s.kapatma != 0 {
		t.Fatalf("ölen ajan girişi kapattı: %+v", s.durum)
	}
	s.durum.Oturum = 1
	s.yenidenBaslat()
	ctx, iptal := context.WithCancel(t.Context())
	s.kapatinca = func() {
		if s.cikti.Len() != 0 {
			t.Errorf("kapatmadan önce başka iş yapıldı:\n%s", s.cikti)
		}
		iptal()
	}
	if err := s.a.Calis(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	s.bek("açılış", 1, 1, "göç işi koşmazken açık kalmış sahip girişi kapatıldı")
	if !strings.Contains(s.postalar[0], "--send-alert Veritabanı sahip girişi, "+ayriAd) {
		t.Fatal(s.postalar[0])
	}
	if b, err := os.ReadFile(s.a.Canli.SahipDosyasi); err != nil || !strings.HasPrefix(string(b), "ajan|sahip-girisi "+ayriAd+"|") {
		t.Fatalf("sahip satırı %q %v", b, err)
	}
	// Kapalıyken on dakikada bir bakılır; bir daha yazılmaz, bildirilmez.
	s.bakis = 0
	for range 40 {
		s.tur()
	}
	if s.bakis != 1 {
		t.Errorf("yirmi dakikada %d bakış", s.bakis)
	}
	s.bek("sonra", 1, 1)
}

// Önceki süreç girişi açarken ölmüş, gönderdiği deyim ilk bakıştan sonra koşmuş: giriş ikinci bakışta, iki dakika dolmadan
// kapatılır. Sonraki bakışlar on dakikada birdir.
func TestSahipIkinciBakis(t *testing.T) {
	s := yeniSahip(t)
	bas := s.simdi
	s.tur()
	s.bek("ilk bakış", 0, 0)
	s.durum.Giris = true
	for s.kapatma == 0 && s.simdi.Sub(bas) < time.Hour {
		s.tur()
	}
	if g := s.simdi.Sub(bas); g > 2*time.Minute || s.bakis != 2 {
		t.Errorf("%s sonra, %d bakışta kapatıldı", g, s.bakis)
	}
	s.bek("ikinci bakış", 1, 1, "açık kalmış sahip girişi kapatıldı")

	s = yeniSahip(t)
	for range 60 {
		s.tur()
	}
	if s.bakis != 4 { // 0, 1,5, 11,5 ve 21,5. dakikalar
		t.Errorf("yarım saatte %d bakış", s.bakis)
	}
}

// Göç işi koşuyorsa, ortak kilit başkasındaysa ya da durum bilinmiyorsa giriş kapatılmaz; engel kalkınca kapatılır. Uzarsa
// uyarı gider ve altı saatte bir yinelenir.
func TestSahipBeklerSonraKapatir(t *testing.T) {
	for ad, d := range map[string]struct {
		boz   func(s *sahipDunya) (duzelt func())
		neden string
	}{
		"göç işi koşuyor": {func(s *sahipDunya) func() { s.kap = true; return func() { s.kap = false } }, "göç işi koşuyor"},
		"kap okunamıyor":  {func(s *sahipDunya) func() { s.kapHata = errors.New("docker: yok"); return func() { s.kapHata = nil } }, "koşup koşmadığı okunamıyor"},
		"durum okunamıyor": {func(s *sahipDunya) func() {
			s.durumHata = errors.New("Postgres: bağlanılamadı")
			return func() { s.durumHata = nil }
		}, "durumu okunamıyor"},
		"ortak kilit başkasında": {func(s *sahipDunya) func() {
			k, err := kilit.Dene(s.a.OrtakKilit)
			if err != nil {
				s.t.Fatal(err)
			}
			return func() { _ = k.Birak() }
		}, "ortak kilit bekleniyor"},
		"gece rotasyonu": {func(s *sahipDunya) func() {
			s.a.Kapilar.Birimler = birimler{{Ad: kilit.BirimRotasyon}}
			return func() { s.a.Kapilar.Birimler = bosBirimler{} }
		}, "çakışan iş bekleniyor: " + kilit.NedenRotasyon},
	} {
		t.Run(ad, func(t *testing.T) {
			s := yeniSahip(t)
			s.durum.Giris = true
			duzelt := d.boz(s)
			for range 49 {
				s.tur()
			}
			s.bek("beklerken", 0, 0, "BEKLE — ", d.neden)
			if n := strings.Count(s.cikti.String(), d.neden); n != 1 {
				t.Errorf("neden %d kez yazıldı", n)
			}
			for range 10 {
				s.tur()
			}
			s.bek("uzayınca", 0, 1, "KALDI — ")
			s.simdi = s.simdi.Add(6 * time.Hour)
			s.tur()
			s.bek("altı saat sonra", 0, 2)
			duzelt()
			s.tur()
			s.bek("engel kalkınca", 1, 3, "açık kalmış sahip girişi kapatıldı")
		})
	}
}

type birimler []kilit.Birim

func (b birimler) Etkin(context.Context) ([]kilit.Birim, error) { return b, nil }

// Kapatılamayan giriş ilk denemede bildirilir, her turda yeniden denenir. Gönderilemeyen posta kaybolmaz.
func TestSahipKapatilamazsa(t *testing.T) {
	s := yeniSahip(t)
	s.durum.Oturum, s.kapatHat, s.postaHata = 1, errors.New("Postgres: gizli ayrıntı"), errors.New("posta yok")
	s.tur()
	s.bek("posta yok", 1, 0, "KALDI — açık kalmış sahip girişi kapatılamadı")
	s.postaHata = nil
	s.tur()
	s.tur()
	s.bek("yeniden", 3, 1)
	if strings.Contains(s.cikti.String()+s.postalar[0], "gizli ayrıntı") {
		t.Error("ayrıntı çıktıya ya da postaya girdi")
	}
	s.kapatHat = nil
	s.tur()
	s.bek("kapandı", 4, 2, "açık kalmış sahip girişi kapatıldı")

	// Göç işinin sonunda kapatılamayan giriş de hemen bildirilir ve sonraki turda kapatılır.
	s = yeniSahip(t)
	s.a.Sahip = kapanmayan{s}
	kl, err := kilit.Dene(s.a.OrtakKilit)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.a.sahipGirisiyle(t.Context(), ayriAd, nil); err == nil {
		t.Fatal("hata yutuldu")
	}
	_ = kl.Birak()
	s.bek("işin sonunda", 0, 1, "göç işi bitti ama sahip girişi kapatılamadı")
	s.tur()
	s.bek("sonraki tur", 1, 2)
}

type kapanmayan struct{ *sahipDunya }

func (k kapanmayan) SahipGirisiyle(context.Context, string, func(context.Context, veritabani.SahipGirisi) error) error {
	k.durum.Giris = true
	return fmt.Errorf("x: %w", &veritabani.AcikKaldi{Neden: errors.New("Postgres: bağlanılamadı")})
}

// Gölge kipte ve anahtarı kapalı üründe ajan girişe dokunmaz, yalnız bildirir; girişi açmaz da.
func TestSahipYazmayaKapali(t *testing.T) {
	for ad, d := range map[string]struct {
		kapat func(a *Ajan)
		posta int
	}{
		"gölge kip":              {func(a *Ajan) { a.Canli = nil }, 0},
		"ürünün anahtarı kapalı": {func(a *Ajan) { a.Canli.Urunler = []string{"skymail-frontend"} }, 1},
	} {
		t.Run(ad, func(t *testing.T) {
			s := yeniSahip(t)
			s.durum.Giris = true
			d.kapat(s.a)
			s.tur()
			s.tur()
			s.bek("açık", 0, d.posta, "elle kapatılmalı")
			if err := s.a.sahipGirisiyle(t.Context(), ayriAd, func(context.Context, veritabani.SahipGirisi) error {
				t.Error("göç işi koştu")
				return nil
			}); err == nil {
				t.Error("giriş açıldı")
			}
			s.durum = veritabani.SahipDurumu{}
			s.tur()
			s.bek("elle kapatılınca", 0, d.posta, "sahip girişi kapalı")
			if _, err := os.Stat(s.a.OrtakKilit); err == nil {
				t.Error("ortak kilit alındı")
			}
		})
	}
}

// Giriş, başka bir ajan sürecinin koşan göç işininse gölge kip ve "bir-kez" kimseye "elle kapat" demez. Bir anlığına bile
// kilidi almaz.
func TestSahipGolgeGocKosarken(t *testing.T) {
	for ad, d := range map[string]struct {
		boz   func(s *sahipDunya) (duzelt func())
		neden string
	}{
		"göç kabı koşuyor": {func(s *sahipDunya) func() { s.kap = true; return func() { s.kap = false } }, "göç işi koşuyor"},
		"kap okunamıyor":   {func(s *sahipDunya) func() { s.kapHata = errors.New("docker: yok"); return func() { s.kapHata = nil } }, "koşup koşmadığı okunamıyor"},
		"ortak kilit başkasında": {func(s *sahipDunya) func() {
			if err := errors.Join(os.WriteFile(s.a.OrtakKilit, nil, 0o644), os.WriteFile(s.a.ProcLocks, []byte(kilitSatiri(s.t, s.a.OrtakKilit)), 0o600)); err != nil {
				s.t.Fatal(err)
			}
			return func() { _ = os.WriteFile(s.a.ProcLocks, nil, 0o600) }
		}, "ortak kilit başka bir işte"},
	} {
		t.Run(ad, func(t *testing.T) {
			s := yeniSahip(t)
			s.a.Canli, s.durum.Giris = nil, true
			duzelt := d.boz(s)
			for range 20 {
				s.tur()
			}
			s.bek("koşarken", 0, 0, "BEKLE — ", d.neden)
			if strings.Contains(s.cikti.String(), "elle kapatılmalı") {
				t.Errorf("koşan göç işinin girişi için uyarı\n%s", s.cikti)
			}
			duzelt()
			s.tur()
			s.bek("iş bitince hâlâ açık", 0, 0, "elle kapatılmalı")
		})
	}
}

// Altı saatlik susma nedene göredir: "göç işi koşuyor" uyarısından sonra gelen "elle kapatılmalı" beklemez. Gidip gelen
// nedenler yine de her turda posta atmaz.
func TestSahipUyariNedeni(t *testing.T) {
	s := yeniSahip(t)
	s.a.Canli.Urunler, s.durum.Giris, s.kap = []string{"skymail-frontend"}, true, true
	for range 60 {
		s.tur()
	}
	s.bek("göç işi uzadı", 0, 1, "KALDI — sahip girişi açık; göç işi koşuyor")
	s.kap = false
	s.tur()
	s.bek("neden değişti", 0, 2, "elle kapatılmalı")
	for range 40 {
		s.kap = !s.kap
		s.tur()
	}
	s.bek("gidip gelen nedenler", 0, 2)
	s.kap, s.simdi = false, s.simdi.Add(6*time.Hour)
	s.tur()
	s.bek("altı saat sonra", 0, 3)
}

// kilitSatiri dosyanın tutulduğunu söyleyen /proc/locks satırıdır.
func kilitSatiri(t *testing.T, yol string) string {
	t.Helper()
	fi, err := os.Stat(yol)
	if err != nil {
		t.Fatal(err)
	}
	st := fi.Sys().(*syscall.Stat_t)
	dev := uint64(st.Dev)
	return fmt.Sprintf("1: FLOCK  ADVISORY  WRITE 1234 %02x:%02x:%d 0 EOF\n", ((dev>>8)&0xfff)|((dev>>32)&^0xfff), (dev&0xff)|((dev>>12)&0xffffff00), st.Ino)
}

// Bugünkü ürün listesinde yalnız account-center'ın sahip girişine bakılır; ürün yayına kapalıdır, rolleri ayrılmamıştır.
func TestSahipBugunkuUrunlerde(t *testing.T) {
	s := yeniSahip(t)
	s.a.urunler, s.durumlar = nil, map[string]veritabani.SahipDurumu{"account-center": {RolYok: true}}
	s.a.Canli.Urunler = []string{"skymail-frontend", ayriAd}
	for range 3 {
		s.tur()
		s.simdi = s.simdi.Add(time.Hour)
	}
	if n := strings.Count(s.cikti.String(), "\n"); s.bakis != 3 || n != 1 {
		t.Errorf("%d bakış, %d satır", s.bakis, n)
	}
	s.bek("rolü yok", 0, 0, "BİLGİ — sahip rolü yok; ürün yayına kapalı")
}

// Kataloğa kapalı giren ürünün rolü, veritabanı ya da bağlantısı yokken bir satır yazılır; uyarı gitmez ve öteki ürünün açık
// girişi aynı turda kapatılır. Rol kurulunca bakış olağan haline döner.
func TestSahipRolleriAyrilmamisKapaliUrun(t *testing.T) {
	hesap, _ := politika.UrunBul("account-center")
	core, _ := politika.UrunBul("core-backend")
	core.Veritabani.Duzen = politika.GocAyriIs
	for _, u := range []politika.Urun{hesap, core} {
		for ad, d := range map[string]struct {
			hata  error
			golge bool
			metin string
		}{
			"rol yok":              {nil, false, "sahip rolü yok"},
			"rol yok, gölge kip":   {nil, true, "sahip rolü yok"},
			"veritabanı yok":       {errors.New(`Postgres: FATAL: database "x" does not exist`), false, "sahip rolü okunamıyor"},
			"bağlantı yok":         {errors.New("docker: kap yok"), false, "sahip rolü okunamıyor"},
			"bağlantı zaman aşımı": {context.DeadlineExceeded, false, "sahip rolü okunamıyor"},
		} {
			t.Run(u.Ad+"/"+ad, func(t *testing.T) {
				s := yeniSahip(t)
				acik, _ := politika.UrunBul(ayriAd)
				acik.Veritabani.Duzen = politika.GocAyriIs
				s.a.urunler = func() []politika.Urun { return []politika.Urun{u, acik} }
				s.durumlar, s.hatalar = map[string]veritabani.SahipDurumu{u.Ad: {RolYok: true}}, map[string]error{u.Ad: d.hata}
				kapatma, posta := 1, 1
				if d.golge {
					s.a.Canli, kapatma, posta = nil, 0, 0
				} else {
					s.durum.Giris = true
				}
				for range 2 * 60 * 14 { // on dört saat
					s.tur()
				}
				s.bek("kapalı ürün", kapatma, posta, "BİLGİ — "+d.metin)
				c := s.cikti.String()
				if n := strings.Count(c, "sahip-girisi "+u.Ad+":"); n != 1 || strings.Contains(strings.Join(s.postalar, ""), u.Ad) || strings.Contains(c, "FATAL") {
					t.Errorf("%d satır\n%s\n%q", n, c, s.postalar)
				}
				if s.bakislar[u.Ad] > 85 || s.bakislar[ayriAd] < 80 {
					t.Errorf("bakışlar %v", s.bakislar)
				}
				// Rol kurulur ve girişi açık kalır: artık bildirilir. Sonra okunamaması da olağan uyarıdır.
				s.durumlar[u.Ad], s.hatalar[u.Ad] = veritabani.SahipDurumu{Giris: true}, nil
				for range 21 {
					s.tur()
				}
				if !strings.Contains(s.cikti.String(), "sahip-girisi "+u.Ad+": KALDI — sahip girişi açık; ajan bu ürüne yazmıyor") {
					t.Errorf("açık giriş bildirilmedi\n%s", s.cikti)
				}
				s.durumlar[u.Ad] = veritabani.SahipDurumu{}
				s.tur()
				s.hatalar[u.Ad] = errors.New("Postgres: bağlanılamadı")
				for range 2 * 60 {
					s.tur()
				}
				if !strings.Contains(s.cikti.String(), "sahip-girisi "+u.Ad+": KALDI — sahip girişinin durumu okunamıyor") {
					t.Errorf("rolü olan ürünün okunamaması bildirilmedi\n%s", s.cikti)
				}
			})
		}
	}
}

// Yazmaya açık ürünün rolü ayrılmamışsa bakış sessizdir; okunamaması uyarıdır.
func TestSahipRolleriAyrilmamisAcikUrun(t *testing.T) {
	s := yeniSahip(t)
	s.durum.RolYok = true
	for range 60 {
		s.tur()
	}
	if s.cikti.Len() != 0 {
		t.Errorf("%s", s.cikti)
	}
	s.durumHata = errors.New("Postgres: bağlanılamadı")
	for range 80 {
		s.tur()
	}
	s.bek("okunamıyor", 0, 1, "KALDI — sahip girişinin durumu okunamıyor")
}
