package veritabani

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

// ayrilmis göçü ayrı işte uygulanan bir ürünün veritabanıdır; katalogda henüz böyle bir ürün yok.
var ayrilmis = politika.Veritabani{Ad: "skynotify", Duzen: politika.GocAyriIs, Kayit: politika.KayitGolangMigrate, AracKilidi: "skynotify-backend migrations",
	UygulamaRolu: "skynotify", SahipRolu: "skynotify_owner", GocTablosu: "schema_migrations",
	GocKomutu: []string{"./skynotify-backend", "migrate"}}

// Geçiş sihirbazı aynı dosyayı bu özetle kullanır: dosya değişirse oradaki özet de aynı değişiklikle güncellenir.
func TestRolDenetimiOzeti(t *testing.T) {
	const ozet = "f9acf512a07039da962b3585e22b934b0d03774e71ab0c8f2f262c2ea532a689"
	if g := fmt.Sprintf("%x", sha256.Sum256([]byte(rolDenetimi))); g != ozet {
		t.Fatalf("rol/denetim.sql değişti (%s); geçiş sihirbazındaki kopya ve özet de değişmeli", g)
	}
}

func TestRolDenetimi(t *testing.T) {
	s := &sahte{cikti: "evet\n"}
	if err := s.istemci().RolDenetimi(t.Context(), ayrilmis); err != nil {
		t.Fatal(err)
	}
	if s.argv[len(s.argv)-1] != "skynotify" || !strings.HasPrefix(s.girdi, "BEGIN TRANSACTION READ ONLY;\n") || !strings.HasSuffix(s.girdi, ";\nROLLBACK;\n") ||
		!strings.Contains(s.girdi, "SET LOCAL dbrol.r = 'skynotify';\nSET LOCAL dbrol.gt = 'schema_migrations';\n"+rolDenetimi) {
		t.Fatalf("%q\n%s", s.argv, s.girdi)
	}
	kod := errors.New("exit status 3")
	for ad, d := range map[string]struct {
		s     sahte
		sapma bool
		metin string
	}{
		"işaret yok":             {sahte{cikti: "eksik\n"}, true, "denetim sonuna dek koşmadı"},
		"işaret başka":           {sahte{cikti: "hayır\n"}, true, "denetim sonuna dek koşmadı"},
		"işaret var ama hata":    {sahte{cikti: "evet\n", hata: "psql:<stdin>:9: ERROR:  57014: canceling statement", kod: kod}, false, "57014"},
		"yanıt yok":              {sahte{}, false, "bir satır beklenirken"},
		"sapma":                  {sahte{hata: "psql:<stdin>:9: ERROR:  P0001: DUR_DENETIM: iliski-sahibi=2 tur-sahibi=1\nCONTEXT:  gizli", kod: kod}, true, "tutmayan kurallar, iliski-sahibi 2, tur-sahibi 1"},
		"rol yok":                {sahte{hata: "ERROR:  P0001: DUR_ROLLER: dört rolden biri yok", kod: kod}, true, "dört rolden biri yok"},
		"göç tablosu yok":        {sahte{hata: "ERROR:  P0001: DUR_GOC_TABLOSU: public.schema_migrations yok", kod: kod}, true, "göç kayıt tablosu yok"},
		"başka bir hata iletisi": {sahte{hata: "ERROR:  P0001: gizli", kod: kod}, true, "denetim sorgusu bozuk P0001"},
		"sorgu bozuk":            {sahte{hata: "ERROR:  42883: function yok() does not exist", kod: kod}, true, "denetim sorgusu bozuk 42883"},
		"bağlantı yok":           {sahte{hata: "gizli", kod: kod}, false, "bağlanılamadı"},
	} {
		err := d.s.istemci().RolDenetimi(t.Context(), ayrilmis)
		var x *RolSapmasi
		if err == nil || errors.As(err, &x) != d.sapma || !strings.Contains(err.Error(), d.metin) || strings.Contains(err.Error(), "gizli") {
			t.Errorf("%s: %v", ad, err)
		}
	}
	// Kurala uymayan adla veritabanına hiç gidilmez.
	v := ayrilmis
	v.SahipRolu = "postgres"
	b := &sahte{cikti: "evet\n"}
	if err := b.istemci().RolDenetimi(t.Context(), v); err == nil || b.argv != nil {
		t.Fatalf("%v %q", err, b.argv)
	}
}

func TestRolSapmasiKisa(t *testing.T) {
	s := sapma("DUR_DENETIM: a=1 b=2 c=3 d=4 e=5")
	if k := s.Kisa(); k != "tutmayan kurallar, a 1, b 2, c 3 ve 2 sapma daha" {
		t.Fatal(k)
	}
	if !strings.Contains(s.Error(), "d 4, e 5") {
		t.Fatal(s)
	}
}
