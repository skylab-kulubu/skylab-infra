package sunucu

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

func TestGeriAlmaKomutlari(t *testing.T) {
	u, _ := politika.UrunBul("skynotify-backend")
	yeni, eski := "sha256:"+strings.Repeat("d", 64), "sha256:"+strings.Repeat("e", 64)
	dokum := &veritabani.Dokum{Yol: "/var/lib/skylab-deployer/dokum/db-skynotify-oncesi-20261228T100000Z.dump.age", Boyut: 4096,
		SHA256: strings.Repeat("5", 64), Zaman: time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)}
	onar := func(hedef, v string) string {
		return "UPDATE schema_migrations SET version = " + hedef + ", dirty = false WHERE version = " + v + " AND dirty;"
	}
	for ad, tc := range map[string]struct {
		boz func(*sahteGoc, *plan.Gocler)
		var_,
		yok []string
	}{
		"göçler uygulanmış": {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Surum = goc2 }, []string{"Kayıt " + goc2 + " ve temiz", "uygulanmamış göçü: 0. Onarım gerekmez", "kaynağından doğrulandı"}, []string{"UPDATE", "DROP INDEX"}},
		"göç başlamamış":    {func(*sahteGoc, *plan.Gocler) {}, []string{"uygulanmamış göçü: 2. Onarım gerekmez"}, []string{"UPDATE"}},
		"ilk göç yarıda":    {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0] = veritabani.GocKaydi{Surum: goc1, Kirli: true} }, []string{onar(son0, goc1), "UPDATE 1"}, []string{"DROP INDEX"}},
		"ikinci göç yarıda": {func(s *sahteGoc, _ *plan.Gocler) {
			s.kayitlar[0], s.var_[goc1] = veritabani.GocKaydi{Surum: goc2, Kirli: true}, true
		}, []string{onar(goc1, goc2)}, nil},
		"yalnız kayıt kalmış": {func(s *sahteGoc, _ *plan.Gocler) {
			s.kayitlar[0], s.var_[goc2] = veritabani.GocKaydi{Surum: goc2, Kirli: true}, true
		}, []string{onar(goc2, goc2)}, []string{"DROP INDEX"}},
		"dal ilerlemişti, onun göçü yarıda": {func(s *sahteGoc, p *plan.Gocler) {
			geride(p)
			s.kayitlar[0] = veritabani.GocKaydi{Surum: goc1, Kirli: true}
		}, []string{onar(son0, goc1)}, nil},
		"dal ilerlemişti, ikinci göç yarıda": {func(s *sahteGoc, p *plan.Gocler) {
			geride(p)
			s.kayitlar[0], s.var_[goc1] = veritabani.GocKaydi{Surum: goc2, Kirli: true}, true
		}, []string{onar(goc1, goc2)}, nil},
		"kaynakta olmayan göç yarıda": {func(s *sahteGoc, p *plan.Gocler) {
			geriAlinmis(p)
			s.kayitlar[0] = veritabani.GocKaydi{Surum: goc1, Kirli: true}
		}, []string{"bu yayının göçlerinden değil"}, []string{"UPDATE"}},
		"kayıt bilinmeyen sürümde":  {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Surum = "20261227000000" }, []string{"plana uymuyor", "SELECT version, dirty"}, []string{"UPDATE"}},
		"önceki imaj doğrulanmamış": {func(_ *sahteGoc, p *plan.Gocler) { p.OncekiAcilir = false }, []string{"açılıp açılmadığı doğrulanmadı"}, []string{"kaynağından doğrulandı"}},
		"indeks yarım": {func(s *sahteGoc, _ *plan.Gocler) {
			s.kayitlar[0], s.indeks.Gecersiz = veritabani.GocKaydi{Surum: goc1, Kirli: true}, []string{"mail_queue_due_idx"}
		}, []string{"DROP INDEX CONCURRENTLY IF EXISTS mail_queue_due_idx;", onar(son0, goc1)}, nil},
		"indeks kuruluyor": {func(s *sahteGoc, _ *plan.Gocler) {
			s.kayitlar[0], s.indeks.Kurulan = veritabani.GocKaydi{Surum: goc1, Kirli: true}, 1
		},
			[]string{"hâlâ sürüyor", "SELECT version, dirty"}, []string{"UPDATE", "DROP INDEX"}},
		"göç sürüyor": {func(s *sahteGoc, _ *plan.Gocler) {
			s.kayitlar[0] = veritabani.GocKaydi{Surum: goc1, Kirli: true, KilitTutan: 1}
		},
			[]string{"göç hâlâ sürüyor"}, []string{"UPDATE"}},
		"başka bir göç": {func(s *sahteGoc, _ *plan.Gocler) {
			s.kayitlar[0] = veritabani.GocKaydi{Surum: "20261227000000", Kirli: true}
		}, []string{"bu yayının göçlerinden değil"}, []string{"UPDATE"}},
		"kayıt okunamıyor": {func(s *sahteGoc, _ *plan.Gocler) { s.hata["kayit"] = errors.New("x") }, []string{"Göç kaydı okunamadı"}, []string{"UPDATE"}},
		"nesne okunamıyor": {func(s *sahteGoc, _ *plan.Gocler) {
			s.kayitlar[0], s.hata["dogrula"] = veritabani.GocKaydi{Surum: goc1, Kirli: true}, errors.New("x")
		}, []string{"okunamadı"}, []string{"UPDATE"}},
		"indeks okunamıyor": {func(s *sahteGoc, _ *plan.Gocler) {
			s.kayitlar[0], s.hata["indeks"] = veritabani.GocKaydi{Surum: goc1, Kirli: true}, errors.New("x")
		}, []string{"okunamadı"}, []string{"UPDATE"}},
	} {
		t.Run(ad, func(t *testing.T) {
			s, p := iyiGoc(), gocPlani()
			p.HedefOzet, p.OncekiOzet = yeni, eski
			tc.boz(s, p.Gocler)
			m := (&Denetci{Goc: s.kaynaklar()}).GeriAlmaKomutlari(t.Context(), u, p, dokum, "/gunluk/9001/elle-kurtarildi")
			for _, x := range append(tc.var_, "     "+u.Imaj+"@"+eski+"\n", "beklenen yanıt: 204", "> '/gunluk/9001/elle-kurtarildi'", dokum.Yol, dokum.SHA256) {
				if !strings.Contains(m, x) {
					t.Errorf("%q yok", x)
				}
			}
			for _, x := range tc.yok {
				if strings.Contains(m, x) {
					t.Errorf("%q var", x)
				}
			}
			if t.Failed() {
				t.Log(m)
			}
			// Komutlar olduğu gibi yapıştırılır: kabuk hepsini ayrıştırabilmeli.
			for _, satir := range strings.Split(m, "\n") {
				if komut := strings.TrimSpace(satir); strings.HasPrefix(satir, "     ") && !strings.HasPrefix(komut, "ghcr.io/") && !strings.HasPrefix(komut, "read ") {
					if cikti, err := exec.Command("bash", "-n", "-c", komut).CombinedOutput(); err != nil {
						t.Errorf("kabuk ayrıştıramadı: %s\n%s", komut, cikti)
					}
				}
			}
		})
	}
	if m := (&Denetci{}).GeriAlmaKomutlari(t.Context(), u, gocPlani(), nil, "/x"); !strings.Contains(m, "bu kayıtta döküm yok") || !strings.Contains(m, "Göç kaydı okunamadı") {
		t.Fatal(m)
	}
}
