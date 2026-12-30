package sunucu

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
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
		"göçler uygulanmış": {func(s *sahteGoc, _ *plan.Gocler) {
			s.kayitlar[0].Surum, s.var_[goc1], s.var_[goc2] = goc2, true, true
		}, []string{"Kayıt " + goc2 + " ve temiz", "uygulanmamış göçü: 0. Onarım gerekmez", "kaynağından doğrulandı"}, []string{"UPDATE", "DROP INDEX"}},
		"kayıt temiz, nesne eksik": {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Surum, s.var_[goc1] = goc2, true },
			[]string{"nesneleri yerinde değil: " + goc2 + ".", "SELECT version, dirty"}, []string{"Onarım gerekmez", "UPDATE", goc1}},
		"kayıt temiz, indeks yarım": {func(s *sahteGoc, _ *plan.Gocler) {
			s.kayitlar[0].Surum, s.var_[goc1], s.var_[goc2] = goc2, true, true
			s.indeks.Gecersiz = []string{"mail_queue_due_idx"}
		}, []string{"REINDEX INDEX CONCURRENTLY mail_queue_due_idx;"}, []string{"Onarım gerekmez", "UPDATE", "DROP INDEX"}},
		// Sorgu indeksin geçerli olduğuna da bakıyorsa göç eksik görünür; onarım yine indeksinkidir.
		"kayıt temiz, indeks yarım, doğrulama geçmiyor": {func(s *sahteGoc, _ *plan.Gocler) {
			s.kayitlar[0].Surum, s.var_[goc1], s.indeks.Gecersiz = goc2, true, []string{"mail_queue_due_idx"}
		}, []string{"nesneleri yerinde değil: " + goc2 + ".", "REINDEX INDEX CONCURRENTLY mail_queue_due_idx;"}, []string{"Onarım gerekmez", "UPDATE"}},
		"kayıt temiz, indeks kuruluyor": {func(s *sahteGoc, _ *plan.Gocler) { s.indeks.Kurulan = 1 },
			[]string{"hâlâ kuruluyor", "SELECT version, dirty"}, []string{"Onarım gerekmez"}},
		"kayıt temiz, nesne okunamıyor": {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].Surum, s.hata["dogrula"] = goc2, errors.New("x") },
			[]string{"doğrulanamadı", "SELECT version, dirty"}, []string{"Onarım gerekmez"}},
		"kayıt temiz, indeks okunamıyor": {func(s *sahteGoc, _ *plan.Gocler) { s.hata["indeks"] = errors.New("x") },
			[]string{"indeksler okunamadı", "SELECT version, dirty"}, []string{"Onarım gerekmez"}},
		"göç başlamamış": {func(*sahteGoc, *plan.Gocler) {}, []string{"uygulanmamış göçü: 2. Onarım gerekmez"}, []string{"UPDATE"}},
		"ilk göç yarıda": {func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0] = veritabani.GocKaydi{Surum: goc1, Kirli: true} }, []string{onar(son0, goc1), "UPDATE 1"}, []string{"DROP INDEX"}},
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
		// Sorgu yalnız indeksin adına bakıyor: bozuk indeks de "var" görünür.
		"indeks yarım, doğrulama geçiyor": {func(s *sahteGoc, _ *plan.Gocler) {
			s.kayitlar[0], s.var_[goc1] = veritabani.GocKaydi{Surum: goc1, Kirli: true}, true
			s.indeks.Gecersiz = []string{"mail_queue_due_idx"}
		}, []string{"indeksi yarım kalmış", "Yarım kalan indeks mail_queue_due_idx", "DROP INDEX CONCURRENTLY IF EXISTS mail_queue_due_idx;", onar(son0, goc1)},
			[]string{onar(goc1, goc1), "yalnız kayıt düzeltilir"}},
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
			m := (&Denetci{Goc: s.kaynaklar()}).GeriAlmaKomutlari(t.Context(), u, p, "geri dönüş elle: görevler sağlıksız", DonusVar, dokum, "/gunluk/9001/elle-kurtarildi")
			for _, x := range append(tc.var_, "Neden: geri dönüş elle: görevler sağlıksız\n", "     "+u.Imaj+"@"+eski+"\n", "beklenen yanıt: 204", "her satırda "+eski+" ve Running", "koşan görevlerin hepsi dddddddddddd", "echo geri-donuldu > '/gunluk/9001/elle-kurtarildi'", dokum.Yol, dokum.SHA256) {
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
			kabukAyristirir(t, m)
		})
	}
	if m := (&Denetci{}).GeriAlmaKomutlari(t.Context(), u, gocPlani(), "x", DonusVar, nil, "/x"); !strings.Contains(m, "bu kayıtta döküm yok") || !strings.Contains(m, "Göç kaydı okunamadı") {
		t.Fatal(m)
	}
}

// kabukAyristirir metindeki komutların olduğu gibi yapıştırılabildiğini denetler.
func kabukAyristirir(t *testing.T, metin string) {
	t.Helper()
	for _, satir := range strings.Split(metin, "\n") {
		if komut := strings.TrimSpace(satir); strings.HasPrefix(satir, "     ") && !strings.HasPrefix(komut, "ghcr.io/") && !strings.HasPrefix(komut, "read ") {
			if cikti, err := exec.Command("bash", "-n", "-c", komut).CombinedOutput(); err != nil {
				t.Errorf("kabuk ayrıştıramadı: %s\n%s", komut, cikti)
			}
		}
	}
}

// Metin önceki imajı yalnız ajanın kendi kararı da oysa yazar; öbür durumlarda imaj alanına dokunulmaz.
func TestGeriAlmaKomutlariDonusYok(t *testing.T) {
	u, _ := politika.UrunBul("skynotify-backend")
	yeni, eski := "sha256:"+strings.Repeat("d", 64), "sha256:"+strings.Repeat("e", 64)
	const tamam, dondu = "echo tamamlandi > '/x'", "echo geri-donuldu > '/x'"
	for ad, d := range map[string]struct {
		boz   func(*plan.Urun)
		donus Donus // sıfırsa karar plandan
		var_  []string
		yok   []string
	}{
		"düzeltme yayını":        {func(p *plan.Urun) { p.Duzeltme = true }, 0, []string{"düzeltme yayını", tamam, dondu}, nil},
		"aynı özet":              {func(p *plan.Urun) { p.OncekiOzet = p.HedefOzet }, 0, []string{"dönülecek başka bir özet yok", tamam, dondu}, nil},
		"dışarıdan ulaşılamıyor": {func(*plan.Urun) {}, DonusUlasilmaz, []string{"aynı kesintinin arkasında", tamam}, []string{dondu}},
	} {
		t.Run(ad, func(t *testing.T) {
			s, p := iyiGoc(), gocPlani()
			s.kayitlar[0].Surum, s.var_[goc1], s.var_[goc2] = goc2, true, true
			p.HedefOzet, p.OncekiOzet = yeni, eski
			d.boz(&p)
			if d.donus == 0 {
				d.donus = DonusKarari(p)
			}
			m := (&Denetci{Goc: s.kaynaklar()}).GeriAlmaKomutlari(t.Context(), u, p, "neden", d.donus, nil, "/x")
			for _, x := range append(d.var_, "Onarım gerekmez", "İMAJ ALANINA DOKUNULMAZ", "beklenen yanıt: 204", "her satırda "+p.HedefOzet+" ve Running", "Koşan görevlerin hepsi yeni özette ve site") {
				if !strings.Contains(m, x) {
					t.Errorf("%q yok", x)
				}
			}
			for _, x := range append(d.yok, "     "+u.Imaj+"@", "ÖNCEKİ İMAJ", "Deploy.", "geri_al") {
				if strings.Contains(m, x) {
					t.Errorf("%q var", x)
				}
			}
			if t.Failed() {
				t.Log(m)
			}
			kabukAyristirir(t, m)
		})
	}
	// Ajan işaretini okuyamadıysa karar da yoktur: önce ölçülür.
	m := (&Denetci{}).GeriAlmaKomutlari(t.Context(), u, gocPlani(), "neden", DonusBelirsiz, nil, "/x")
	if strings.Contains(m, "ÖNCEKİ İMAJ") || strings.Contains(m, "service inspect") || !strings.Contains(m, "docker service ps --no-trunc") || !strings.Contains(m, u.Uygulama) {
		t.Fatal(m)
	}
	kabukAyristirir(t, m)
}

// Göç işi tutmayan yayında yeni imaj hiç dağıtılmamıştır: önceki imaj koşar, Deploy'a basılmaz, kayıt onarılır.
func TestGeriAlmaKomutlariGocIsi(t *testing.T) {
	yeni, eski := "sha256:"+strings.Repeat("d", 64), "sha256:"+strings.Repeat("e", 64)
	u := ayriIs()
	for ad, kirli := range map[string]bool{"göç yarıda": true, "göçler uygulanmış": false} {
		t.Run(ad, func(t *testing.T) {
			s, p := iyiGoc(), gocPlani()
			p.HedefOzet, p.OncekiOzet = yeni, eski
			s.kayitlar[0], s.var_[goc1], s.var_[goc2] = veritabani.GocKaydi{Surum: goc2, Kirli: kirli}, true, !kirli
			m := (&Denetci{Goc: s.kaynaklar()}).GeriAlmaKomutlari(t.Context(), u, p, "neden", DonusGoc, nil, "/x")
			var_ := []string{"ÖNCEKİ İMAJ KOŞUYOR, DAĞITIM YOK", "     " + u.Imaj + "@" + eski + "\n", "her satırda " + eski + " ve Running", "'name=^/skylab-goc-skynotify-backend$'",
				"\\du skynotify_owner", "echo geri-donuldu > '/x'", "toplu yayınla çıkar"}
			yok := []string{"echo tamamlandi", "sonra Deploy", "kendiliğinden", "geri_al ile"}
			if kirli {
				var_ = append(var_, "UPDATE schema_migrations SET version = "+goc1, "dirty yanıtı f olmalı")
			} else {
				yok = append(yok, "UPDATE")
			}
			for _, x := range var_ {
				if !strings.Contains(m, x) {
					t.Errorf("%q yok", x)
				}
			}
			for _, x := range yok {
				if strings.Contains(m, x) {
					t.Errorf("%q var", x)
				}
			}
			if t.Failed() {
				t.Log(m)
			}
			kabukAyristirir(t, m)
		})
	}
	for _, x := range GocDurdu(u, &veritabani.GocKaydi{Surum: goc2, Kirli: true}) {
		if x.Ileti == rapor.GizliIleti || x.Adim != "geri-alma" {
			t.Errorf("%+v", x)
		}
	}
}

// İmaj alanını başkası değiştirmişse o değerin üstüne yazdıran bir adım yoktur: önce o yayını yapan bitirir.
func TestGeriAlmaKomutlariBaskaAlan(t *testing.T) {
	yeni, eski := "sha256:"+strings.Repeat("d", 64), "sha256:"+strings.Repeat("e", 64)
	u := ayriIs()
	for ad, tc := range map[string]struct {
		gocler *plan.Gocler
		var_   string
		yok    string
	}{
		"önceki imaj açılıyor":   {&plan.Gocler{ProductionSon: goc1, Yeni: gocPlani().Gocler.Yeni, OncekiAcilir: true}, "Göçler geri alınmaz", "doğrulanmadı"},
		"önceki imaj bilinmiyor": {&plan.Gocler{ProductionSon: goc1, Yeni: gocPlani().Gocler.Yeni}, "doğrulanmadı", "ÖNCEKİ İMAJ"},
	} {
		t.Run(ad, func(t *testing.T) {
			p := plan.Urun{Ad: u.Ad, HedefOzet: yeni, OncekiOzet: eski, Gocler: tc.gocler}
			m := (&Denetci{Goc: iyiGoc().kaynaklar()}).GeriAlmaKomutlari(t.Context(), u, p, "neden", DonusBaskaAlan, nil, "/x")
			for _, x := range []string{tc.var_, "ARAYA BAŞKA BİR YAYIN GİRMİŞ", "     " + u.Imaj + "@" + eski + "\n", "     " + u.Imaj + "@" + yeni + "\n",
				"O yayını yapan bitirir", "her satırda o yayının özeti ve Running", "echo geri-donuldu > '/x'"} {
				if !strings.Contains(m, x) {
					t.Errorf("%q yok", x)
				}
			}
			if strings.Contains(m, tc.yok) || strings.Contains(m, "echo tamamlandi") {
				t.Errorf("%q ya da tamamlandi var", tc.yok)
			}
			if t.Failed() {
				t.Log(m)
			}
			kabukAyristirir(t, m)
		})
	}
	// Göçü olmayan ürünün raporu göçten söz etmez.
	gocsuz, _ := politika.UrunBul("skymail-frontend")
	for _, u := range []politika.Urun{u, gocsuz} {
		if s := rapor.Ozet(ArayaGirdi(u, DonusBaskaAlan)); !strings.Contains(s, DonusBaskaAlan.String()) || strings.Contains(s, "göçler geri alınmaz") != u.Goc {
			t.Error(s)
		}
	}
}

// Dış adresi olmayan üründe boş adresli curl satırı ya da "beklenen yanıt: 0" yazılmaz; görevlerin sağlığı sorulur.
func TestGeriAlmaKomutlariDisAdresYok(t *testing.T) {
	u, _ := politika.UrunBul("skymail-backend")
	yeni, eski := "sha256:"+strings.Repeat("d", 64), "sha256:"+strings.Repeat("e", 64)
	for _, donus := range []Donus{DonusVar, DonusGoc, DonusAraya, DonusBaskaAlan, DonusBelirsiz} {
		p := gocPlani()
		p.HedefOzet, p.OncekiOzet = yeni, eski
		m := (&Denetci{Goc: iyiGoc().kaynaklar()}).GeriAlmaKomutlari(t.Context(), u, p, "neden", donus, nil, "/x")
		for _, x := range []string{"Ürünün dış adresi yok, siteye bakılmaz", "docker ps --filter 'label=com.docker.swarm.service.name=" + u.Uygulama + "'", "docker service ps --no-trunc"} {
			if !strings.Contains(m, x) {
				t.Errorf("%v: %q yok\n%s", donus, x, m)
			}
		}
		for _, x := range []string{"curl", "beklenen yanıt: 0", "site beklenen"} {
			if strings.Contains(m, x) {
				t.Errorf("%v: %q var\n%s", donus, x, m)
			}
		}
		kabukAyristirir(t, m)
	}
}

// Komutlar ürünün ortamındaki kaba gider: production'ınki harfi harfine bugünküdür, sandbox ürününün metninde production kabı
// geçmez, tanınmayan ortamda komut hiçbir kabı bulamaz.
func TestGeriAlmaKomutlariPostgresKabi(t *testing.T) {
	u, _ := politika.UrunBul("skynotify-backend")
	if got := sqlKomutu(u, "SELECT 1;"); got != `  docker exec "$(docker ps -q --filter name=sky-lab-production-postgres-)" sh -c 'PGPASSWORD="$POSTGRES_PASSWORD" exec psql -X -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-postgres}" -d skynotify -c "SELECT 1;"'` {
		t.Fatal(got)
	}
	dokum := &veritabani.Dokum{Yol: "/x.dump.age"}
	for ortam, want := range map[string]string{politika.OrtamProduction: "name=sky-lab-production-postgres-)", politika.OrtamSandbox: "name=sky-lab-sandbox-postgres-)",
		"baska": "name=postgres-kabi-bilinmiyor)"} {
		u.Ortam = ortam
		p := gocPlani()
		p.HedefOzet, p.OncekiOzet = "sha256:"+strings.Repeat("d", 64), "sha256:"+strings.Repeat("e", 64)
		s := iyiGoc()
		s.kayitlar[0] = veritabani.GocKaydi{Surum: goc1, Kirli: true}
		m := (&Denetci{Goc: s.kaynaklar()}).GeriAlmaKomutlari(t.Context(), u, p, "neden", DonusVar, dokum, "/x")
		if n := strings.Count(m, "docker ps -q --filter name="); n < 3 || strings.Count(m, want) != n {
			t.Errorf("%s: %d komut\n%s", ortam, n, m)
		}
		kabukAyristirir(t, m)
	}
}
