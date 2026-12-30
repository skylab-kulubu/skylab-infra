package veritabani

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

// sahteSahip sahip rolü olan bir Postgres'tir: hangi metnin hangi sırayla koştuğunu tutar.
type sahteSahip struct {
	t       *testing.T
	acik    bool
	olaylar []string
	girdi   []string
	// Sıradaki yanıtlar; boşsa komut başarılıdır.
	denetim, ac, kapat []yanit
	durum              string
	kap                error
	// kilit açmanın ilk parçasından sonra koşar; hata dönerse kilit alınamamıştır.
	kilit func() error
}

type yanit struct {
	hata string
	// kosar: hata dönse de deyim koşmuştur (yanıt yolda kaybolmuş).
	kosar bool
	// isaret: komut 0 ile biter, deyim koşmaz ve son satırdaki işaretin yerine bu gelir.
	isaret *string
}

func (s *sahteSahip) istemci() *Istemci {
	return &Istemci{Kap: func(context.Context, string) (string, error) { return "kap-1", s.kap }, Komut: s.kos}
}

func (s *sahteSahip) kos(ctx context.Context, argv []string, girdi io.Reader, cikti, hata io.Writer) error {
	var b strings.Builder
	for p := make([]byte, 100); ; {
		n, err := girdi.Read(p)
		if b.Write(p[:n]); n > 0 && strings.HasSuffix(b.String(), sahipKilidiSQL) {
			if s.kilit != nil {
				if err := s.kilit(); err != nil {
					fmt.Fprint(hata, err)
					return errors.New("exit status 2")
				}
			}
			fmt.Fprint(cikti, kilitAlindi)
		}
		if err != nil {
			break
		}
	}
	g := b.String()
	s.girdi = append(s.girdi, g)
	salt := strings.HasPrefix(g, "BEGIN TRANSACTION READ ONLY;\n") && slices.Contains(argv, "PGOPTIONS="+oturum)
	yazar := slices.Contains(argv, "PGOPTIONS="+yazanOturum)
	acan := slices.Contains(argv, "PGOPTIONS="+yazanOturum+bosDurma)
	sira := func(ad string, l *[]yanit, is func()) error {
		s.olaylar = append(s.olaylar, ad)
		if len(*l) == 0 {
			is()
			return nil
		}
		y := (*l)[0]
		*l = (*l)[1:]
		if y.isaret != nil {
			fmt.Fprint(cikti, *y.isaret)
			return nil
		}
		if y.hata == "" || y.kosar {
			is()
		}
		if y.hata == "" {
			return nil
		}
		fmt.Fprint(hata, y.hata)
		return errors.New("exit status 3")
	}
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case salt && strings.Contains(g, rolDenetimi):
		return sira("denetim", &s.denetim, func() { fmt.Fprintln(cikti, "evet") })
	case salt:
		s.olaylar = append(s.olaylar, "durum")
		fmt.Fprintln(cikti, s.durum)
		return nil
	case acan && strings.HasSuffix(g, sahipKilidiSQL): // açma metni gelmedi
		return nil
	case acan && strings.HasSuffix(g, sahipKilidiSQL+sahipAcSQL):
		return sira("ac", &s.ac, func() { s.acik = true; fmt.Fprintln(cikti, "acildi") })
	case yazar && strings.HasSuffix(g, sahipKapatSQL):
		return sira("kapat", &s.kapat, func() { s.acik = false; fmt.Fprintln(cikti, "kapandi") })
	}
	s.t.Errorf("beklenmeyen komut %q\n%s", argv, g)
	return errors.New("exit status 1")
}

func (s *sahteSahip) bek(acik bool, olaylar string) {
	s.t.Helper()
	if s.acik != acik || strings.Join(s.olaylar, " ") != olaylar {
		s.t.Errorf("açık %v, olaylar %q; beklenen %v %q", s.acik, s.olaylar, acik, olaylar)
	}
}

const dur = "psql:<stdin>:24: ERROR:  P0001: "

// urunler testin ürün listesini kurar.
func urunler(t *testing.T, l ...politika.Urun) {
	t.Helper()
	bul := urunBul
	t.Cleanup(func() { urunBul = bul })
	urunBul = func(ad string) (politika.Urun, bool) {
		for _, u := range l {
			if u.Ad == ad {
				return u, true
			}
		}
		return politika.Urun{}, false
	}
}

func kisaKapatma(t *testing.T) {
	butce, aralik := kapatmaButcesi, kapatmaAraligi
	t.Cleanup(func() { kapatmaButcesi, kapatmaAraligi = butce, aralik })
	kapatmaButcesi, kapatmaAraligi = 200*time.Millisecond, time.Millisecond
}

func ayriUrun() politika.Urun {
	return politika.Urun{Ad: "skynotify-backend", Goc: true, Veritabani: ayrilmis}
}

func TestSahipGirisiyle(t *testing.T) {
	urunler(t, ayriUrun())
	s := &sahteSahip{t: t}
	var g SahipGirisi
	err := s.istemci().SahipGirisiyle(t.Context(), "skynotify-backend", func(ctx context.Context, x SahipGirisi) error {
		g = x
		if son, var_ := ctx.Deadline(); !var_ || time.Until(son) > EnUzunGoc {
			t.Error("göç işinin süresi sınırsız")
		}
		if !s.acik || g.Rol != "skynotify_owner" || g.Veritabani != "skynotify" || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(g.Parola.Ver()) {
			t.Errorf("giriş %+v", g)
		}
		for _, x := range s.girdi {
			if strings.Contains(x, g.Parola.Ver()) {
				t.Error("parola veritabanı sunucusuna gitti")
			}
		}
		if !regexp.MustCompile(`SET ajan\.sure = '1200 seconds';\nSET ajan\.dogrulayici = 'SCRAM-SHA-256\$4096:[^$]{24}\$[^:]{44}:[^']{44}';\n`).MatchString(s.girdi[1]) {
			t.Errorf("açma\n%.400s", s.girdi[1])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s.bek(false, "denetim ac kapat denetim")
	if g.Parola.Ver() != "" {
		t.Error("parola giriş kapandıktan sonra duruyor")
	}
	if sahipSuresi != 20*time.Minute {
		t.Error(sahipSuresi)
	}
}

// Ad listede yoksa ya da kurala uymuyorsa veritabanına hiç gidilmez. Süper kullanıcı sahibi salt okur denetim yakalar: yazan
// komut gönderilmez.
func TestSahipYazmadanDurur(t *testing.T) {
	boz := func(ad string, is func(v *politika.Veritabani)) politika.Urun {
		u := ayriUrun()
		u.Ad = ad
		is(&u.Veritabani)
		return u
	}
	urunler(t, ayriUrun(),
		boz("sonsuz", func(v *politika.Veritabani) { v.SahipRolu = "skynotify_admin" }),
		boz("uygulama", func(v *politika.Veritabani) { v.SahipRolu = "skynotify" }),
		boz("giris", func(v *politika.Veritabani) { v.SahipRolu = "skynotify_a" }),
		boz("yonetici", func(v *politika.Veritabani) { v.SahipRolu = "postgres" }),
		boz("baska", func(v *politika.Veritabani) { v.SahipRolu = "core_owner" }),
		boz("acilista", func(v *politika.Veritabani) { v.Duzen = politika.GocAcilista }),
	)
	kosmaz := func(context.Context, SahipGirisi) error { t.Error("göç işi koştu"); return nil }
	for _, ad := range []string{"", "yok", "skynotify_owner", "sonsuz", "uygulama", "giris", "yonetici", "baska", "acilista"} {
		s := &sahteSahip{t: t}
		i := s.istemci()
		_, durum := i.SahipDurumu(t.Context(), ad)
		for islev, err := range map[string]error{"durum": durum, "aç": i.SahipGirisiyle(t.Context(), ad, kosmaz), "kapat": i.SahipGirisiniKapat(t.Context(), ad)} {
			if err == nil {
				t.Errorf("%q %s: hata yok", ad, islev)
			}
		}
		s.bek(false, "")
	}
	s := &sahteSahip{t: t, denetim: []yanit{{hata: dur + "DUR_DENETIM: sahip-niteligi=1"}}, durum: "1|1|1|0"}
	var x *RolSapmasi
	if err := s.istemci().SahipGirisiyle(t.Context(), "skynotify-backend", kosmaz); !errors.As(err, &x) {
		t.Error(err)
	}
	if err := s.istemci().SahipGirisiniKapat(t.Context(), "skynotify-backend"); err == nil || !strings.Contains(err.Error(), "süper kullanıcı") {
		t.Error(err)
	}
	s.bek(false, "denetim durum")
	// Gerçek ürün listesinde göçü açılışta uygulanan ya da göçü olmayan ürünün girişi açılamaz.
	urunBul = politika.UrunBul
	for _, ad := range []string{"skynotify-backend", "skymail-frontend"} {
		if err := s.istemci().SahipGirisiyle(t.Context(), ad, kosmaz); err == nil {
			t.Error(ad)
		}
	}
	s.bek(false, "denetim durum")
}

// Kapatma her çıkışta koşar; açık başka bir girişe dokunulmaz.
func TestSahipHerCikistaKapanir(t *testing.T) {
	urunler(t, ayriUrun())
	kisaKapatma(t)
	kotu := errors.New("göç düştü")
	const kopma = "psql: error: connection to server failed: gizli"
	bos, yanlis := "", "acildi\nkapandi\n"
	for ad, d := range map[string]struct {
		s       sahteSahip
		kilitte func(iptal func()) error
		is      func(ctx context.Context, iptal func()) error
		olaylar string
		metin   string
		acik    bool // kapatılamadı
		sonda   bool // giriş açık kalır
	}{
		"göç düştü":               {is: func(context.Context, func()) error { return kotu }, olaylar: "denetim ac is kapat", metin: "göç düştü"},
		"ajan duruyor":            {is: func(ctx context.Context, iptal func()) error { iptal(); return ctx.Err() }, olaylar: "denetim ac is kapat", metin: "canceled"},
		"açmadan önce durduruldu": {kilitte: func(iptal func()) error { iptal(); return nil }, olaylar: "denetim", metin: "canceled"},
		"kilit başkasında": {kilitte: func(func()) error {
			return errors.New("psql:<stdin>:5: ERROR:  55P03: canceling statement due to lock timeout")
		}, olaylar: "denetim", metin: "55P03"},
		"açmadan önce koptu":         {kilitte: func(func()) error { return errors.New(kopma) }, olaylar: "denetim", metin: "bağlanılamadı"},
		"açma ile göç arasında":      {s: sahteSahip{ac: []yanit{{hata: kopma, kosar: true}}}, olaylar: "denetim ac kapat", metin: "bağlanılamadı"},
		"açma koşmadı":               {s: sahteSahip{ac: []yanit{{hata: kopma}}}, olaylar: "denetim ac kapat", metin: "bağlanılamadı"},
		"açmanın işareti yok":        {s: sahteSahip{ac: []yanit{{isaret: &bos}}}, olaylar: "denetim ac kapat", metin: "yazıldığı doğrulanamadı"},
		"açmanın işareti yanlış":     {s: sahteSahip{ac: []yanit{{isaret: &yanlis}}}, olaylar: "denetim ac kapat", metin: "yazıldığı doğrulanamadı"},
		"kapatmanın işareti yok":     {s: sahteSahip{kapat: []yanit{{isaret: &bos}, {isaret: &yanlis}}}, olaylar: "denetim ac is kapat kapat kapat denetim"},
		"giriş başkasının":           {s: sahteSahip{acik: true, ac: []yanit{{hata: dur + "DUR_SAHIP_ACIK:"}}}, olaylar: "denetim ac", metin: "zaten açık", sonda: true},
		"rol denetimden sonra bozuk": {s: sahteSahip{ac: []yanit{{hata: dur + "DUR_SAHIP_UYGUNSUZ:"}}}, olaylar: "denetim ac", metin: "süper kullanıcı"},
		"kapatma iki kez düştü":      {s: sahteSahip{kapat: []yanit{{hata: kopma}, {hata: dur + "DUR_SAHIP_OTURUMU: acik=1"}}}, olaylar: "denetim ac is kapat kapat kapat denetim"},
		"kapatmanın yanıtı kayıp":    {s: sahteSahip{kapat: []yanit{{hata: kopma, kosar: true}}}, olaylar: "denetim ac is kapat kapat denetim"},
		"rol arada silindi":          {s: sahteSahip{kapat: []yanit{{hata: dur + "DUR_SAHIP_YOK:"}}}, olaylar: "denetim ac is kapat denetim", sonda: true},
		"kapatma reddedildi":         {s: sahteSahip{kapat: []yanit{{hata: dur + "DUR_SAHIP_UYGUNSUZ:"}}}, olaylar: "denetim ac is kapat", metin: "kapatılamadı", acik: true, sonda: true},
		"göçten sonra roller bozuk":  {s: sahteSahip{denetim: []yanit{{}, {hata: dur + "DUR_DENETIM: tur-sahibi=1"}}}, olaylar: "denetim ac is kapat denetim", metin: "tur-sahibi 1"},
	} {
		t.Run(ad, func(t *testing.T) {
			s := d.s
			s.t = t
			ctx, iptal := context.WithCancel(t.Context())
			defer iptal()
			if d.kilitte != nil {
				s.kilit = func() error { return d.kilitte(iptal) }
			}
			err := s.istemci().SahipGirisiyle(ctx, "skynotify-backend", func(ctx context.Context, _ SahipGirisi) error {
				s.olaylar = append(s.olaylar, "is")
				if d.is == nil {
					return nil
				}
				return d.is(ctx, iptal)
			})
			s.bek(d.sonda, d.olaylar)
			var a *AcikKaldi
			if (err == nil) != (d.metin == "") || err != nil && !strings.Contains(err.Error(), d.metin) || errors.As(err, &a) != d.acik {
				t.Fatalf("hata %v", err)
			}
			if err != nil && strings.Contains(err.Error(), "gizli") {
				t.Fatal("psql'in metni hataya girdi")
			}
		})
	}
}

func TestSahipPanikteKapanir(t *testing.T) {
	urunler(t, ayriUrun())
	s := &sahteSahip{t: t}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("panik yutuldu")
			}
		}()
		_ = s.istemci().SahipGirisiyle(t.Context(), "skynotify-backend", func(context.Context, SahipGirisi) error { panic("göç") })
	}()
	if s.acik || !slices.Contains(s.olaylar, "kapat") {
		t.Fatalf("%v %q", s.acik, s.olaylar)
	}
}

// Veritabanına bütçe boyunca ulaşılamazsa hata bunu ve göç işinin kendi hatasını birlikte söyler.
func TestSahipKapanamazsa(t *testing.T) {
	urunler(t, ayriUrun())
	kisaKapatma(t)
	s := &sahteSahip{t: t, kapat: slices.Repeat([]yanit{{hata: "bağlantı yok"}}, 1000)}
	kotu := errors.New("göç düştü")
	err := s.istemci().SahipGirisiyle(t.Context(), "skynotify-backend", func(context.Context, SahipGirisi) error { return kotu })
	var a *AcikKaldi
	if !errors.As(err, &a) || !errors.Is(err, kotu) || !s.acik || len(s.olaylar) < 5 {
		t.Fatalf("%v %v %d deneme", err, s.acik, len(s.olaylar))
	}
	// Komut hep başarıyla bitse de işaret hiç gelmiyorsa giriş kapanmış sayılmaz.
	bos := ""
	s = &sahteSahip{t: t, kapat: slices.Repeat([]yanit{{isaret: &bos}}, 1000)}
	if err := s.istemci().SahipGirisiyle(t.Context(), "skynotify-backend", func(context.Context, SahipGirisi) error { return nil }); !errors.As(err, &a) || !s.acik {
		t.Fatalf("%v %v", err, s.acik)
	}
	// Kap bulunamıyorsa açma gönderilmemiştir: kapatılacak bir şey yok, denenmez.
	y := &sahteSahip{t: t}
	i := y.istemci()
	if err := i.sahipAc(t.Context(), ayrilmis, yeniParola()); err != nil {
		t.Fatal(err)
	}
	y.kap, y.acik, y.olaylar = errors.New("docker: beklenen kap bulunamadı"), false, nil
	var x *yazilmadi
	if err := i.sahipAc(t.Context(), ayrilmis, yeniParola()); !errors.As(err, &x) {
		t.Fatal(err)
	}
	y.bek(false, "")
}

// Durdurulan ajan yeni bir giriş açmaz. Gönderilmiş açma ise yarıda bırakılmaz ve kapatma, bağlam kapalıyken de koşar.
func TestSahipBaglamdanBagimsiz(t *testing.T) {
	urunler(t, ayriUrun())
	s := &sahteSahip{t: t}
	ctx, iptal := context.WithCancel(t.Context())
	i := s.istemci()
	i.Komut = func(c context.Context, argv []string, girdi io.Reader, cikti, hata io.Writer) error {
		err := s.kos(c, argv, girdi, cikti, hata)
		iptal() // deyim koşarken durduruldu
		return errors.Join(err, c.Err())
	}
	if err := i.sahipAc(ctx, ayrilmis, yeniParola()); err != nil || !s.acik {
		t.Fatal(err, s.acik)
	}
	var y *yazilmadi
	if err := (&sahteSahip{t: t}).istemci().sahipAc(ctx, ayrilmis, yeniParola()); !errors.As(err, &y) || !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := s.istemci().sahipKapat(ctx, ayrilmis); err != nil || s.acik {
		t.Fatal(err, s.acik)
	}
}

func TestSahipDurumu(t *testing.T) {
	urunler(t, ayriUrun())
	for durum, bek := range map[string]SahipDurumu{"1|0|0|0": {}, "0|0|0|0": {RolYok: true}, "1|1|0|2": {Giris: true, Oturum: 2}, "1|0|0|1": {Oturum: 1}, "1|1|1|0": {Giris: true, Uygunsuz: true}} {
		d, err := (&sahteSahip{t: t, durum: durum}).istemci().SahipDurumu(t.Context(), "skynotify-backend")
		if err != nil || d != bek || d.Acik() != (d.Giris || d.Oturum > 0) {
			t.Errorf("%s: %+v %v", durum, d, err)
		}
	}
	// Tanınmayan yanıt "kapalı" sayılmaz.
	for _, durum := range []string{"", "0|0|0", "1|2|0|0", "2|0|0|0", "t|f|f|0", "1|0|0|0\n1|0|0|0"} {
		if d, err := (&sahteSahip{t: t, durum: durum}).istemci().SahipDurumu(t.Context(), "skynotify-backend"); err == nil {
			t.Errorf("%q kabul edildi: %+v", durum, d)
		}
	}
}

func TestParolaBasilmaz(t *testing.T) {
	p := yeniParola()
	g := SahipGirisi{Rol: "r", Parola: p}
	sarili := struct{ gizli Parola }{p}
	for _, bicim := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		for _, x := range []any{p, &p, g, &g, sarili, fmt.Errorf("x %v", g)} {
			if m := fmt.Sprintf(bicim, x); strings.Contains(m, p.Ver()) || strings.Contains(m, fmt.Sprintf("%x", p.Ver())) {
				t.Errorf("%s ile basıldı: %T", bicim, x)
			}
		}
	}
	if b, err := json.Marshal(g); err != nil || strings.Contains(string(b), p.Ver()) {
		t.Errorf("%s %v", b, err)
	}
	if reflect.DeepEqual(yeniParola().Ver(), p.Ver()) {
		t.Error("parola yinelendi")
	}
	if a, _ := p.dogrulayici(); strings.Contains(a, p.Ver()) {
		t.Error("doğrulayıcı parolayı taşıyor")
	}
}

// Açma metni ancak kilit satırı gelince ve ajan durmuyorsa gönderilir; kapat gönderilip gönderilmediğini söyler.
func TestIkiParca(t *testing.T) {
	for ad, tc := range map[string]struct {
		cikti   []string // psql'in yazdıkları
		durdu   bool
		verilir bool
	}{
		"kilit alındı":             {[]string{kilitAlindi}, false, true},
		"satır parça parça":        {[]string{"ha", "zir", "\n"}, false, true},
		"satır tamamlanmadı":       {[]string{"hazir"}, false, false},
		"başka bir satır":          {[]string{"SET\n", kilitAlindi}, false, false},
		"psql bir şey yazmadı":     {nil, false, false},
		"kilit alındı, ajan durdu": {[]string{kilitAlindi}, true, false},
	} {
		t.Run(ad, func(t *testing.T) {
			p := &ikiParca{ilk: strings.NewReader("ilk;"), ikinci: strings.NewReader("ac;"), cikti: &sinirli{kalan: 1 << 10},
				hazir: make(chan struct{}), bitti: make(chan struct{}), izin: func() error {
					if tc.durdu {
						return context.Canceled
					}
					return nil
				}}
			okundu := make(chan string, 1)
			go func() {
				b, _ := io.ReadAll(p)
				okundu <- string(b)
			}()
			for _, x := range tc.cikti {
				if _, err := io.WriteString(p, x); err != nil {
					t.Fatal(err)
				}
			}
			var g string
			select {
			case g = <-okundu:
				if !tc.verilir && !tc.durdu {
					t.Errorf("girdi komut bitmeden kapandı: %q", g)
				}
			case <-time.After(50 * time.Millisecond):
				if tc.verilir {
					g = <-okundu
				}
			}
			verildi := p.kapat()
			if g == "" {
				g = <-okundu
			}
			if bek := map[bool]string{true: "ilk;ac;", false: "ilk;"}[tc.verilir]; g != bek || verildi != tc.verilir {
				t.Errorf("gönderilen %q (verildi %v), beklenen %q", g, verildi, bek)
			}
		})
	}
	// Komut bitmiş, kapat daha kilidi almamış: metin yine gönderilmez.
	p := &ikiParca{ilk: strings.NewReader(""), ikinci: strings.NewReader("ac;"), cikti: &sinirli{}, hazir: make(chan struct{}), bitti: make(chan struct{}),
		izin: func() error { return nil }}
	close(p.bitti)
	if b, err := io.ReadAll(p); len(b) != 0 || err != nil {
		t.Errorf("%q %v", b, err)
	}
}
