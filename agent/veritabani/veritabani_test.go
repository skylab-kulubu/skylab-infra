package veritabani

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

// sahte psql: verilen yanıtı basar, sorguyu ve komut satırını saklar.
type sahte struct {
	cikti, hata string
	kod         error
	kap         error
	argv        []string
	girdi       string
}

func (s *sahte) istemci() *Istemci {
	return &Istemci{
		Kap: func(context.Context, string) (string, error) { return "kap-1", s.kap },
		Komut: func(_ context.Context, argv []string, girdi io.Reader, cikti, hata io.Writer) error {
			b, _ := io.ReadAll(girdi)
			s.argv, s.girdi = argv, string(b)
			fmt.Fprint(cikti, s.cikti)
			fmt.Fprint(hata, s.hata)
			return s.kod
		},
	}
}

func TestSorguSaltOkurVeParolasiz(t *testing.T) {
	s := &sahte{cikti: "1\n"}
	if v, err := s.istemci().Dogrula(t.Context(), "skynotify", "SELECT CASE WHEN 'a' = 'a' THEN 1 ELSE 0 END; -- son"); err != nil || !v {
		t.Fatal(v, err)
	}
	if !slices.Equal(s.argv[:4], []string{"docker", "exec", "-i", "-e"}) || s.argv[len(s.argv)-1] != "skynotify" ||
		!slices.Contains(s.argv, "PGOPTIONS=-c default_transaction_read_only=on -c statement_timeout=60s -c lock_timeout=5s") {
		t.Fatalf("komut %q", s.argv)
	}
	// Parola yalnız kabın kabuğunda açılır, sorgu komut satırına girmez.
	if komut := strings.Join(s.argv, " "); !strings.Contains(komut, `PGPASSWORD="$POSTGRES_PASSWORD"`) || strings.Contains(komut, "SELECT") {
		t.Fatalf("komut satırı %q", komut)
	}
	// Doğrulama sorgusu SQL olarak değil, dize değeri olarak girer.
	if !strings.HasPrefix(s.girdi, "BEGIN TRANSACTION READ ONLY;\n") || !strings.HasSuffix(s.girdi, ";\nROLLBACK;\n") ||
		!strings.Contains(s.girdi, "SET LOCAL ajan.sorgu = 'SELECT CASE WHEN ''a'' = ''a'' THEN 1 ELSE 0 END; -- son';\n") {
		t.Fatalf("sorgu %q", s.girdi)
	}
}

func TestGocKaydi(t *testing.T) {
	v := politika.Veritabani{Ad: "skynotify", Duzen: politika.GocAcilista, Kayit: politika.KayitGolangMigrate, AracKilidi: "aracın kilidi", GocTablosu: "schema_migrations"}
	s := &sahte{cikti: "20261226040000|true|1\n"}
	k, err := s.istemci().GocKaydi(t.Context(), v)
	if err != nil || !reflect.DeepEqual(k, GocKaydi{Surum: "20261226040000", Kirli: true, KilitTutan: 1}) {
		t.Fatalf("%+v %v", k, err)
	}
	if !strings.Contains(s.girdi, "hashtextextended('aracın kilidi', 0)") {
		t.Fatal(s.girdi)
	}
	// Kayıt tek satırdır; boş, çok satırlı ya da bozuk yanıt "temiz" sayılmaz.
	for _, yanit := range []string{"", "1|false|0\n2|false|0\n", "20261226040000|f|0\n", "|false|0\n", "20261226040000|false|\n"} {
		if k, err := (&sahte{cikti: yanit}).istemci().GocKaydi(t.Context(), v); err == nil {
			t.Errorf("%q kabul edildi: %+v", yanit, k)
		}
	}
}

// Göç başına satır tutan kayıt küme olarak okunur. Anlaşılmayan tek satır bütün kaydı okunamaz yapar: atlanırsa eksik göç tam
// görünürdü.
func TestSatirKaydi(t *testing.T) {
	core := politika.Veritabani{Ad: "core", Duzen: politika.GocAcilista, Kayit: politika.KayitSurumSatiri, AracKilidi: "aracın kilidi", GocTablosu: "schema_migrations"}
	hesap := politika.Veritabani{Ad: "hesap", Duzen: politika.GocAyriIs, Kayit: politika.KayitDosyaAdi, AracKilidiSayisi: 781904214, GocTablosu: "hesap_schema_migrations"}
	for _, d := range []struct {
		v          politika.Veritabani
		yanit      string
		bek        GocKaydi
		sorguda    []string
		sorgudaYok string
	}{
		{core, "1\n20260101000000\n20261226330000\n", GocKaydi{Surum: "20261226330000", Uygulanan: []string{"20260101000000", "20261226330000"}, KilitTutan: 1},
			[]string{"version::text", "FROM schema_migrations LIMIT", "hashtextextended('aracın kilidi', 0)"}, "dirty"},
		{hesap, "0\n0001_bff_web_sessions.sql\n0010_account_session_rotation_salt.sql\n", GocKaydi{Surum: "0010", Uygulanan: []string{"0001", "0010"}},
			[]string{"SELECT name", "FROM hesap_schema_migrations LIMIT", "= 781904214)"}, "hashtextextended"},
		{core, "0\n", GocKaydi{Uygulanan: []string{}}, nil, "dirty"},
	} {
		s := &sahte{cikti: d.yanit}
		k, err := s.istemci().GocKaydi(t.Context(), d.v)
		if err != nil || !reflect.DeepEqual(k, d.bek) {
			t.Errorf("%q: %+v %v", d.yanit, k, err)
		}
		for _, x := range d.sorguda {
			if !strings.Contains(s.girdi, x) {
				t.Errorf("sorguda %q yok: %s", x, s.girdi)
			}
		}
		if strings.Contains(s.girdi, d.sorgudaYok) {
			t.Errorf("sorguda %q var: %s", d.sorgudaYok, s.girdi)
		}
	}
	var cokGoc strings.Builder
	for n := range enCokGoc + 1 {
		fmt.Fprintf(&cokGoc, "%d\n", 20261226000000+n)
	}
	for _, d := range []struct {
		v     politika.Veritabani
		yanit string
	}{
		{core, ""}, {core, "\n"}, {core, "x\n20261226330000\n"}, {core, "0\n0010\n"}, {core, "0\n-2026122633000\n"}, {core, "0\n20261226330000\n20261226330000\n"},
		{core, "0\n0010_account.sql\n"}, {hesap, "0\n0010_bir.sql\n0010_iki.sql\n"}, {hesap, "0\n20261226330000\n"}, {hesap, "0\n0011.verify.sql\n"},
		{hesap, "0\nverify/0011.verify.sql\n"}, {hesap, "0\n0010\n"}, {core, "0\n" + cokGoc.String()},
	} {
		if k, err := (&sahte{cikti: d.yanit}).istemci().GocKaydi(t.Context(), d.v); err == nil {
			t.Errorf("%.60q kabul edildi: %+v", d.yanit, k)
		}
	}
	// Kaydı tarif edilmemiş ürün için veritabanına gidilmez.
	s := &sahte{cikti: "0\n"}
	core.GocTablosu = "a; DROP TABLE b"
	if _, err := s.istemci().GocKaydi(t.Context(), core); err == nil || s.argv != nil {
		t.Errorf("%v %q", err, s.argv)
	}
}

func TestGocKaydiAnlami(t *testing.T) {
	if iki := (GocKaydi{Surum: "3", Uygulanan: []string{"2", "3"}}); iki.Iz() == (GocKaydi{Surum: "3", Uygulanan: []string{"1", "3"}}).Iz() || (GocKaydi{Surum: "3", Kirli: true}).Iz() != "3" {
		t.Error(iki.Iz())
	}
	tek, cok := GocKaydi{Surum: "3"}, GocKaydi{Surum: "3", Uygulanan: []string{"1", "3"}}
	for s, bek := range map[string][4]bool{"1": {true, true, false, true}, "2": {true, false, false, false}, "3": {true, true, true, true}, "4": {}} {
		if g := [4]bool{tek.Uygulandi(s), cok.Uygulandi(s), tek.Yazili(s), cok.Yazili(s)}; g != bek {
			t.Errorf("%s: %v", s, g)
		}
	}
	kilitli := cok
	kilitli.KilitTutan = 1
	if !cok.AyniKayit(kilitli) || cok.AyniKayit(tek) || cok.AyniKayit(GocKaydi{Surum: "3", Uygulanan: []string{"2", "3"}}) || !cok.Temiz() || kilitli.Temiz() || (GocKaydi{Uygulanan: []string{}}).Temiz() {
		t.Error("kayıtların karşılaştırması")
	}
}

func TestDogrulaYanitlari(t *testing.T) {
	if v, err := (&sahte{cikti: "0\n"}).istemci().Dogrula(t.Context(), "d", "s"); v || err != nil {
		t.Fatal(v, err)
	}
	if _, err := (&sahte{cikti: "1\n"}).istemci().Dogrula(t.Context(), "d", "s\x00"); err == nil {
		t.Error("boş karakter kabul edildi")
	}
	if _, err := (&sahte{cikti: "2\n"}).istemci().Dogrula(t.Context(), "d", "s"); !errors.Is(err, ErrSorgu) {
		t.Errorf("0 ya da 1 dışındaki yanıt sorgunun hatasıdır: %v", err)
	}
	for _, yanit := range []string{"", "\n", "t\n", "1\n1\n", "2\n"} {
		if v, err := (&sahte{cikti: yanit}).istemci().Dogrula(t.Context(), "d", "s"); v || err == nil {
			t.Errorf("%q kabul edildi", yanit)
		}
	}
}

func TestTeshis(t *testing.T) {
	rol := "rol\n"
	var girisler, girdiler []string
	i := &Istemci{Kap: func(context.Context, string) (string, error) { return "kap-1", nil },
		Komut: func(_ context.Context, argv []string, girdi io.Reader, cikti, _ io.Writer) error {
			b, _ := io.ReadAll(girdi)
			girisler, girdiler = append(girisler, argv[8]), append(girdiler, string(b))
			_, err := io.WriteString(cikti, map[bool]string{true: rol, false: "silinen 3\ndurum temiz\n"}[len(girisler) == 1])
			return err
		}}
	l, err := i.Teshis(t.Context(), "skynotify", "SELECT 'silinen', 3")
	if err != nil || !slices.Equal(l, []string{"silinen 3", "durum temiz"}) {
		t.Fatalf("%q %v", l, err)
	}
	// Önce rol denetlenir, sonra sorgu o rolün kendi oturumunda, parolasız koşar. Sorgu SQL olarak değil, dize değeri olarak
	// girer.
	if !slices.Equal(girisler, []string{psql, psqlTeshis}) || !strings.Contains(psqlTeshis, "-U skylab_teshis ") || strings.Contains(psqlTeshis, "PASSWORD") {
		t.Fatalf("girişler %q", girisler)
	}
	if !strings.HasPrefix(girdiler[1], "BEGIN TRANSACTION READ ONLY;\nSET LOCAL ajan.sorgu = 'SELECT ''silinen'', 3';\nDO $$") {
		t.Fatalf("sorgu %q", girdiler[1])
	}
	for _, rol = range []string{"", "rol nitelik\n", "rol uyelik yazma\n"} {
		girisler, girdiler = nil, nil
		if _, err := i.Teshis(t.Context(), "skynotify", "SELECT 'silinen', 3"); !errors.Is(err, ErrTeshisRolu) || len(girisler) != 1 {
			t.Errorf("rol %q: %v, %d giriş", rol, err, len(girisler))
		}
	}
	if _, err := i.Teshis(t.Context(), "d", "s\x00"); err == nil {
		t.Error("boş karakter kabul edildi")
	}
}

func TestMesgulVeBoylar(t *testing.T) {
	s := &sahte{cikti: "2|1\n"}
	if m, err := s.istemci().Mesgul(t.Context(), "skynotify", []string{"mail_queue", "arsiv.eski"}); err != nil || m != (Mesguliyet{2, 1}) {
		t.Fatalf("%+v %v", m, err)
	}
	for _, parca := range []string{"interval '300 seconds'", "interval '5 seconds'", "ARRAY['mail_queue', 'arsiv.eski']::text[]"} {
		if !strings.Contains(s.girdi, parca) {
			t.Errorf("sorguda %q yok", parca)
		}
	}
	// Kilit başlığı olmayan göçte veritabanının bütün tablolarına bakılır.
	if _, err := s.istemci().Mesgul(t.Context(), "skynotify", nil); err != nil || !strings.Contains(s.girdi, kullaniciTablolari) {
		t.Fatal(err, s.girdi)
	}
	if b, err := (&sahte{cikti: "3000|2000|1\n"}).istemci().TabloBoylari(t.Context(), "d", []string{"x"}); err != nil || b != (Boylar{3000, 2000, 1}) {
		t.Fatalf("%+v %v", b, err)
	}
	for _, yanit := range []string{"", "1\n", "x|1\n", "1|1|1|1\n"} {
		i := (&sahte{cikti: yanit}).istemci()
		if _, err := i.Mesgul(t.Context(), "d", nil); err == nil {
			t.Errorf("%q kabul edildi", yanit)
		}
		if _, err := i.TabloBoylari(t.Context(), "d", nil); err == nil {
			t.Errorf("%q kabul edildi", yanit)
		}
	}
}

func TestIndeksler(t *testing.T) {
	x, err := (&sahte{cikti: "1\nidx_a\nidx_b\n"}).istemci().Indeksler(t.Context(), "d")
	if err != nil || x.Kurulan != 1 || !slices.Equal(x.Gecersiz, []string{"idx_a", "idx_b"}) {
		t.Fatalf("%+v %v", x, err)
	}
	for _, yanit := range []string{"", "idx_a\n", "0\nidx a; DROP\n"} {
		if _, err := (&sahte{cikti: yanit}).istemci().Indeksler(t.Context(), "d"); err == nil {
			t.Errorf("%q kabul edildi", yanit)
		}
	}
}

// Günlüğe giden hata satırdaki veriyi ya da sorgunun parçasını taşımaz.
func TestHataMetni(t *testing.T) {
	kod := errors.New("exit status 3")
	for ad, d := range map[string]struct {
		hata, icerir, icermez string
		sorgunun              bool
	}{
		"kilit beklemesi":   {"NOTICE:  x\npsql:<stdin>:2: ERROR:  55P03: canceling statement due to lock timeout\nLOCATION: y", "55P03 canceling statement due to lock timeout", "LOCATION", false},
		"tablo yok":         {"ERROR:  42P01: relation \"yok\" does not exist", "42P01 relation", "", true},
		"salt okurda yazma": {"ERROR:  25006: cannot execute INSERT in a read-only transaction", "25006 cannot execute", "", true},
		"süre":              {"ERROR:  57014: canceling statement due to statement timeout", "57014", "", false},
		"veri taşıyan":      {"ERROR:  23505: duplicate key (kisi) = (gizli)", "23505", "gizli", true},
		"sözdizimi":         {"ERROR:  42601: syntax error at or near \"gizli\"", "42601", "gizli", true},
		"bağlantı kurulum":  {"Error response from daemon: gizli", "bağlanılamadı", "gizli", false},
	} {
		_, err := (&sahte{hata: d.hata, kod: kod}).istemci().Dogrula(t.Context(), "d", "s")
		if err == nil || !strings.Contains(err.Error(), d.icerir) || d.icermez != "" && strings.Contains(err.Error(), d.icermez) {
			t.Errorf("%s: %v", ad, err)
		}
		if errors.Is(err, ErrSorgu) != d.sorgunun {
			t.Errorf("%s: sorgunun hatası mı: %v", ad, err)
		}
	}
	s := &sahte{kap: errors.New("docker: beklenen kap bulunamadı (0 eşleşme)")}
	if _, err := s.istemci().Dogrula(t.Context(), "d", "s"); err == nil || s.argv != nil {
		t.Fatalf("kap yokken sorgu: %v %v", err, s.argv)
	}
}

// Gerçek bir süreçle: çıktı sınırda kesilir, süreç kesilmez, çıkış kodu gelir.
func TestKos(t *testing.T) {
	cikti, hata := &sinirli{kalan: 3}, &sinirli{kalan: 100}
	err := kos(t.Context(), []string{"sh", "-c", `cat; echo "$DOCKER_CONFIG" >&2; exit 3`}, strings.NewReader("abcdef"), cikti, hata)
	if err == nil || err.Error() != "exit status 3" || cikti.metin() != "abc" || hata.metin() != "/nonexistent\n" {
		t.Fatalf("%v %q %q", err, cikti.metin(), hata.metin())
	}
}
