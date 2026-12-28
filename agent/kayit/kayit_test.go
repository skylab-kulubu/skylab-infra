package kayit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/internal/sahtegithub"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

const (
	depoYolu   = "/repos/skylab-kulubu/skylab-infra"
	kosuNo     = 4242
	dagitimNo  = 9001
	yapitNo    = 77
	ajanSurumu = "v0.1.0"
	yusufID    = 72147465
)

// adimlar koşmuş bir işin adımlarıdır (koşmamış işte boş).
var adimlar = []any{map[string]any{"name": "Set up job", "status": "completed", "conclusion": "success"}}

var (
	sha       = sahtegithub.SHA(0xa1)
	basSHA    = sahtegithub.SHA(0xb2)
	urunSHA   = sahtegithub.SHA(0xc3)
	agacSHA   = sahtegithub.SHA(0xc4)
	prodSHA   = sahtegithub.SHA(0xc5)
	hedef     = "sha256:" + strings.Repeat("d", 64)
	onceki    = "sha256:" + strings.Repeat("e", 64)
	saat0     = time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	simdiSaat = saat0.Add(30 * time.Minute)
)

func z(dk int) string { return saat0.Add(time.Duration(dk) * time.Minute).Format(time.RFC3339) }

// sahteGunluk doğrulamanın ajanın günlüğüne sorduklarına sabit yanıt verir.
type sahteGunluk struct {
	islenmis     map[int64]bool
	kosuIslenmis map[string]bool
	ayarOzet     string
	ayarZaman    time.Time
	ayarVar      bool
}

func (g *sahteGunluk) DagitimIslendi(id int64) (bool, error) { return g.islenmis[id], nil }
func (g *sahteGunluk) KosuIslendi(t politika.Tur, k int64, d int) (bool, error) {
	return g.kosuIslenmis[fmt.Sprintf("%s/%d/%d", t, k, d)], nil
}
func (g *sahteGunluk) AyarPlani(int64, int) (string, time.Time, bool, error) {
	return g.ayarOzet, g.ayarZaman, g.ayarVar, nil
}

// senaryo geçerli bir kaydın dünyasıdır; testler tek bir şeyi bozar.
type senaryo struct {
	dagitim   map[string]any
	yuk       map[string]any
	kosu      map[string]any
	deneme    map[string]any
	isler     []any
	onaylar   []any
	yapitlar  []any
	plan      map[string]any
	zipAdlar  []string
	zipFazla  map[string][]byte
	commitler []any
	gunluk    *sahteGunluk
	ozetiBoz  bool
	enSon     int64
	ekDeneme  map[int]ekDeneme
	yukHam    []byte
}

// ekDeneme koşunun ikinci (ya da sonraki) denemesidir.
type ekDeneme struct {
	deneme map[string]any
	isler  []any
}

func depo(ad string) map[string]any { return map[string]any{"full_name": ad} }

func kosuNesnesi(yol, olay string) map[string]any {
	return map[string]any{
		"id": kosuNo, "path": yol, "event": olay, "head_branch": "main", "head_sha": sha, "run_attempt": 1,
		"run_started_at": z(0), "repository": depo("skylab-kulubu/skylab-infra"), "head_repository": depo("skylab-kulubu/skylab-infra"),
	}
}

func kopya(m map[string]any) map[string]any {
	n := map[string]any{}
	for k, v := range m {
		n[k] = v
	}
	return n
}

func topluSenaryo() *senaryo {
	k := kosuNesnesi(".github/workflows/toplu-yayin.yml", "workflow_dispatch")
	return &senaryo{
		dagitim: map[string]any{
			"id": dagitimNo, "sha": sha, "ref": sha, "task": "deploy:toplu", "environment": "production",
			"creator": map[string]any{"login": "skylab-release[bot]", "type": "Bot"}, "created_at": z(21),
		},
		yuk:    map[string]any{"surum": 1, "kosu": kosuNo, "deneme": 1},
		kosu:   k,
		deneme: kopya(k),
		isler: []any{
			map[string]any{"id": 1, "name": "plan", "run_id": kosuNo, "run_attempt": 1, "status": "completed", "conclusion": "success", "created_at": z(1), "started_at": z(1), "completed_at": z(6), "runner_id": 11, "steps": adimlar},
			map[string]any{"id": 2, "name": "yayin", "run_id": kosuNo, "run_attempt": 1, "status": "in_progress", "conclusion": nil, "created_at": z(6), "started_at": z(20), "completed_at": nil, "runner_id": 12, "steps": adimlar},
		},
		onaylar: []any{map[string]any{"state": "approved", "user": map[string]any{"login": "yustyy", "id": yusufID, "type": "User"}, "environments": []any{map[string]any{"name": "production"}}}},
		yapitlar: []any{map[string]any{
			"id": yapitNo, "name": "plan-1", "size_in_bytes": 600, "expired": false, "created_at": z(5),
			"workflow_run": map[string]any{"id": kosuNo, "head_sha": sha},
		}},
		plan: map[string]any{
			"surum": 1, "tur": "toplu", "ortam": "production", "kosu": kosuNo, "deneme": 1, "kaynak_commit": sha,
			"ajan_surumu": ajanSurumu, "olusturma": z(4), "son_gecerlilik": saat0.Add(6 * time.Hour).Format(time.RFC3339),
			"urunler": []any{map[string]any{
				"ad": "skymail-frontend", "kaynak_sha": urunSHA, "agac": agacSHA, "hedef_ozet": hedef, "onceki_ozet": onceki, "onceki_production": prodSHA,
			}},
		},
		zipAdlar:  []string{"plan.json"},
		commitler: []any{sahtegithub.Commit(basSHA, sha), sahtegithub.Commit(sha, sahtegithub.SHA(0xa0)), sahtegithub.Commit(sahtegithub.SHA(0xa0))},
		gunluk:    &sahteGunluk{islenmis: map[int64]bool{}, kosuIslenmis: map[string]bool{}},
	}
}

// planSenaryo onaysız ayar planı kaydıdır (ayar-uygula.yml, push).
func planSenaryo() *senaryo {
	s := topluSenaryo()
	k := kosuNesnesi(".github/workflows/ayar-uygula.yml", "push")
	s.kosu, s.deneme = k, kopya(k)
	s.dagitim["task"], s.dagitim["environment"] = "plan", "plan"
	s.dagitim["creator"] = map[string]any{"login": "github-actions[bot]", "type": "Bot"}
	s.dagitim["created_at"] = z(2)
	s.isler = []any{map[string]any{"id": 1, "name": "plan", "run_id": kosuNo, "run_attempt": 1, "status": "in_progress", "conclusion": nil, "created_at": z(1), "started_at": z(1), "completed_at": nil, "runner_id": 11, "steps": adimlar}}
	s.onaylar, s.yapitlar, s.plan = []any{}, []any{}, nil
	return s
}

// ayarSenaryo production-config onayından sonraki ayar kaydıdır; plan ajanın günlüğünde.
func ayarSenaryo() *senaryo {
	s := planSenaryo()
	s.dagitim["task"], s.dagitim["environment"] = "deploy:ayar", "production-config"
	s.dagitim["created_at"] = z(21)
	s.isler = []any{
		map[string]any{"id": 1, "name": "plan", "run_id": kosuNo, "run_attempt": 1, "status": "completed", "conclusion": "success", "created_at": z(1), "started_at": z(1), "completed_at": z(5), "runner_id": 11, "steps": adimlar},
		map[string]any{"id": 2, "name": "uygula", "run_id": kosuNo, "run_attempt": 1, "status": "in_progress", "conclusion": nil, "created_at": z(6), "started_at": z(20), "completed_at": nil, "runner_id": 12, "steps": adimlar},
	}
	s.onaylar = []any{map[string]any{"state": "approved", "user": map[string]any{"login": "yustyy", "id": yusufID}, "environments": []any{map[string]any{"name": "production-config"}}}}
	s.yuk["plan_sha256"] = strings.Repeat("7", 64)
	s.gunluk.ayarOzet, s.gunluk.ayarZaman, s.gunluk.ayarVar = strings.Repeat("7", 64), saat0.Add(3*time.Minute), true
	return s
}

// gorevSenaryo onaylı tek seferlik görev kaydıdır (gorev.yml, workflow_dispatch, production-config onayı).
func gorevSenaryo() *senaryo {
	s := topluSenaryo()
	k := kosuNesnesi(".github/workflows/gorev.yml", "workflow_dispatch")
	s.kosu, s.deneme = k, kopya(k)
	s.dagitim["task"], s.dagitim["environment"] = "deploy:gorev", "production-config"
	s.dagitim["creator"] = map[string]any{"login": "github-actions[bot]", "type": "Bot"}
	s.isler[1].(map[string]any)["name"] = "gorev"
	s.onaylar = []any{map[string]any{"state": "approved", "user": map[string]any{"login": "yustyy", "id": yusufID}, "environments": []any{map[string]any{"name": "production-config"}}}}
	s.plan = map[string]any{
		"surum": 1, "tur": "gorev", "ortam": "production-config", "kosu": kosuNo, "deneme": 1, "kaynak_commit": sha,
		"ajan_surumu": ajanSurumu, "olusturma": z(4), "son_gecerlilik": saat0.Add(2 * time.Hour).Format(time.RFC3339),
		"gorev": map[string]any{"ad": "olgu", "ozet": strings.Repeat("c", 64)},
	}
	return s
}

// ikinciDeneme: koşunun tamamı yeniden koşturulmuş (deneme 2); kayıt ve plan 2. denemenin.
func ikinciDeneme() *senaryo {
	s := topluSenaryo()
	s.kosu["run_attempt"] = 2
	d2 := kopya(s.kosu)
	d2["run_started_at"] = z(30)
	s.ekDeneme = map[int]ekDeneme{2: {deneme: d2, isler: []any{
		map[string]any{"id": 3, "name": "plan", "run_id": kosuNo, "run_attempt": 2, "status": "completed", "conclusion": "success", "created_at": z(31), "started_at": z(31), "completed_at": z(33), "runner_id": 13, "steps": adimlar},
		map[string]any{"id": 4, "name": "yayin", "run_id": kosuNo, "run_attempt": 2, "status": "in_progress", "conclusion": nil, "created_at": z(33), "started_at": z(40), "completed_at": nil, "runner_id": 14, "steps": adimlar},
	}}}
	s.yuk["deneme"] = 2
	s.plan["deneme"] = 2
	s.plan["olusturma"] = z(32)
	s.yapitlar = []any{map[string]any{
		"id": yapitNo, "name": "plan-2", "size_in_bytes": 600, "expired": false, "created_at": z(32),
		"workflow_run": map[string]any{"id": kosuNo, "head_sha": sha},
	}}
	s.dagitim["created_at"] = z(41)
	s.onaylar = append(s.onaylar, s.onaylar[0])
	return s
}

// kur senaryoyu sahte GitHub'a koyar; dönen kayıt ve doğrulayıcı.
func (s *senaryo) kur(t *testing.T) (*sahtegithub.Sunucu, github.Dagitim, *Dogrulayici) {
	t.Helper()
	gh := sahtegithub.Yeni(t)
	gh.Jeton = "deneme-jetonu"
	gh.Yanit[fmt.Sprintf("%s/actions/runs/%d", depoYolu, kosuNo)] = s.kosu
	gh.Yanit[fmt.Sprintf("%s/actions/runs/%d/attempts/1", depoYolu, kosuNo)] = s.deneme
	gh.Yanit[fmt.Sprintf("%s/actions/runs/%d/attempts/1/jobs", depoYolu, kosuNo)] = map[string]any{"total_count": len(s.isler), "jobs": s.isler}
	gh.Yanit[fmt.Sprintf("%s/actions/runs/%d/approvals", depoYolu, kosuNo)] = s.onaylar
	gh.Yanit[fmt.Sprintf("%s/actions/runs/%d/artifacts", depoYolu, kosuNo)] = map[string]any{"total_count": len(s.yapitlar), "artifacts": s.yapitlar}
	gh.Commitler = s.commitler
	if s.enSon == 0 {
		s.enSon = kosuNo
	}
	gh.Yanit[depoYolu+"/actions/workflows/ayar-uygula.yml/runs"] = map[string]any{"workflow_runs": []any{map[string]any{"id": s.enSon}}}
	for n, d := range s.ekDeneme {
		gh.Yanit[fmt.Sprintf("%s/actions/runs/%d/attempts/%d", depoYolu, kosuNo, n)] = d.deneme
		gh.Yanit[fmt.Sprintf("%s/actions/runs/%d/attempts/%d/jobs", depoYolu, kosuNo, n)] = map[string]any{"total_count": len(d.isler), "jobs": d.isler}
	}
	if s.plan != nil {
		ham, err := json.Marshal(s.plan)
		if err != nil {
			t.Fatal(err)
		}
		icerik := map[string][]byte{"plan.json": ham}
		for k, v := range s.zipFazla {
			icerik[k] = v
		}
		gh.Zip[yapitNo] = sahtegithub.Zip(t, s.zipAdlar, icerik)
		if _, ok := s.yuk["plan_sha256"]; !ok {
			s.yuk["plan_sha256"] = plan.Ozet(ham)
			if s.ozetiBoz {
				s.yuk["plan_sha256"] = strings.Repeat("0", 64)
			}
		}
	}
	yuk, _ := json.Marshal(s.yuk)
	if s.yukHam != nil {
		yuk = s.yukHam
	}
	dm := kopya(s.dagitim)
	dm["payload"] = json.RawMessage(yuk)
	ham, _ := json.Marshal(dm)
	var d github.Dagitim
	if err := json.Unmarshal(ham, &d); err != nil {
		t.Fatal(err)
	}
	ist := &github.Istemci{Taban: gh.URL, Jeton: github.SabitJeton("deneme-jetonu"), Sahip: politika.Sahip, Depo: politika.Depo}
	v := &Dogrulayici{GitHub: ist, Gunluk: s.gunluk, AjanSurumu: ajanSurumu, Saat: func() time.Time { return simdiSaat }}
	return gh, d, v
}

func dogrula(t *testing.T, s *senaryo) (Dogrulanmis, error) {
	t.Helper()
	gh, d, v := s.kur(t)
	sonuc, err := v.Dogrula(context.Background(), d)
	if n := gh.YazimSayisi(); n != 0 {
		t.Errorf("doğrulama GitHub'a %d yazım yaptı: %v", n, gh.Yazimlar)
	}
	if gh.IndirmeKimlikli != 0 {
		t.Errorf("yapıt indirme adresine Authorization gönderildi")
	}
	return sonuc, err
}

func TestGecerliKayitlar(t *testing.T) {
	sonuc, err := dogrula(t, topluSenaryo())
	if err != nil {
		t.Fatalf("geçerli toplu kayıt: %v", err)
	}
	if sonuc.Plan == nil || sonuc.Plan.Urunler[0].HedefOzet != hedef || sonuc.Kural.Tur != politika.Toplu {
		t.Fatalf("plan okunmadı: %+v", sonuc)
	}
	if !sonuc.OnayBekleme.Equal(saat0.Add(6 * time.Minute)) {
		t.Errorf("onay beklemesi %v", sonuc.OnayBekleme)
	}
	if _, err := dogrula(t, planSenaryo()); err != nil {
		t.Fatalf("geçerli plan kaydı: %v", err)
	}
	if _, err := dogrula(t, ayarSenaryo()); err != nil {
		t.Fatalf("geçerli ayar kaydı: %v", err)
	}
	if g, err := dogrula(t, gorevSenaryo()); err != nil || g.Kural.Tur != politika.Gorev || g.Plan == nil {
		t.Fatalf("geçerli görev kaydı: %v", err)
	}
	if g, err := dogrula(t, ikinciDeneme()); err != nil || g.Yuk.Deneme != 2 {
		t.Fatalf("geçerli ikinci deneme: %v", err)
	}
}

// Kabul ölçütleri (bilet 06) ve öbür red yolları: her satır geçerli senaryodan tek bir şeyi bozar.
func TestRet(t *testing.T) {
	durumlar := []struct {
		ad    string
		kur   func() *senaryo
		boz   func(s *senaryo)
		neden Neden
	}{
		// Kabul: dal push'undan gelen plan kaydı reddedilir.
		{"dal push'undan plan kaydı", planSenaryo, func(s *senaryo) {
			s.kosu["head_branch"], s.deneme["head_branch"] = "ozellik", "ozellik"
		}, NedenDal},
		// Kabul: olayı ya da dalı beklenmeyen koşunun kaydı reddedilir.
		{"olay push (toplu workflow_dispatch bekler)", topluSenaryo, func(s *senaryo) { s.kosu["event"] = "push" }, NedenOlay},
		{"olay pull_request (plan push bekler)", planSenaryo, func(s *senaryo) { s.kosu["event"] = "pull_request" }, NedenOlay},
		{"dal main değil", topluSenaryo, func(s *senaryo) { s.kosu["head_branch"] = "ozellik" }, NedenDal},
		{"denemenin dalı main değil", topluSenaryo, func(s *senaryo) { s.deneme["head_branch"] = "ozellik" }, NedenDal},
		// Kabul: sha'sı koşunun head_sha'sı olmayan ya da main'in ilk ebeveyn zincirinde olmayan kayıt reddedilir.
		{"sha head_sha değil", topluSenaryo, func(s *senaryo) { s.dagitim["sha"] = sahtegithub.SHA(0xf0) }, NedenSHA},
		{"commit main'de yok", topluSenaryo, func(s *senaryo) {
			s.commitler = []any{sahtegithub.Commit(basSHA, sahtegithub.SHA(0xa0)), sahtegithub.Commit(sahtegithub.SHA(0xa0))}
		}, NedenIlkEbeveyn},
		{"commit yalnız birleştirmenin ikinci ebeveyninde", topluSenaryo, func(s *senaryo) {
			s.commitler = []any{
				sahtegithub.Commit(basSHA, sahtegithub.SHA(0xa0), sha),
				sahtegithub.Commit(sha, sahtegithub.SHA(0x90)),
				sahtegithub.Commit(sahtegithub.SHA(0xa0), sahtegithub.SHA(0x90)),
				sahtegithub.Commit(sahtegithub.SHA(0x90)),
			}
		}, NedenIlkEbeveyn},
		// Kabul: sahte onaysız koşu reddedilir.
		{"onay geçmişi boş", topluSenaryo, func(s *senaryo) { s.onaylar = []any{} }, NedenOnay},
		{"onay reddedilmiş", topluSenaryo, func(s *senaryo) {
			s.onaylar = []any{map[string]any{"state": "rejected", "user": map[string]any{"login": "yustyy", "id": yusufID}, "environments": []any{map[string]any{"name": "production"}}}}
		}, NedenOnay},
		{"onay başka ortam için", topluSenaryo, func(s *senaryo) {
			s.onaylar = []any{map[string]any{"state": "approved", "user": map[string]any{"login": "yustyy", "id": yusufID}, "environments": []any{map[string]any{"name": "production-keycloak"}}}}
		}, NedenOnay},
		{"onaylayan listede değil", topluSenaryo, func(s *senaryo) {
			s.onaylar = append(s.onaylar, map[string]any{"state": "approved", "user": map[string]any{"login": "baskasi"}, "environments": []any{map[string]any{"name": "production"}}})
		}, NedenOnaylayan},
		{"onay işi koşmamış", topluSenaryo, func(s *senaryo) {
			s.isler[1].(map[string]any)["started_at"], s.isler[1].(map[string]any)["status"] = nil, "waiting"
		}, NedenIs},
		{"onay işi atlanmış", topluSenaryo, func(s *senaryo) {
			s.isler[1].(map[string]any)["status"], s.isler[1].(map[string]any)["conclusion"] = "completed", "skipped"
		}, NedenIs},
		{"onay işi yok", topluSenaryo, func(s *senaryo) { s.isler = s.isler[:1] }, NedenIs},
		{"kayıt onay işi koşmadan açılmış", topluSenaryo, func(s *senaryo) { s.dagitim["created_at"] = z(10) }, NedenZaman},
		// Kabul: başka iş akışından gelen kayıt reddedilir.
		{"başka iş akışı", topluSenaryo, func(s *senaryo) {
			s.kosu["path"], s.deneme["path"] = ".github/workflows/deneme-onay.yml", ".github/workflows/deneme-onay.yml"
		}, NedenIsAkisi},
		{"ayar kaydı plan iş akışından değil", ayarSenaryo, func(s *senaryo) { s.kosu["path"] = ".github/workflows/gorev.yml" }, NedenIsAkisi},
		// Kabul: plan özeti tutmayan kayıt reddedilir.
		{"plan özeti tutmuyor", topluSenaryo, func(s *senaryo) { s.ozetiBoz = true }, NedenPlanOzeti},
		{"ayar planı özeti tutmuyor", ayarSenaryo, func(s *senaryo) { s.gunluk.ayarOzet = strings.Repeat("8", 64) }, NedenPlanOzeti},
		{"ayar planı yok", ayarSenaryo, func(s *senaryo) { s.gunluk.ayarVar = false }, NedenPlan},
		{"ayar planı onay beklemesinden sonra", ayarSenaryo, func(s *senaryo) { s.gunluk.ayarZaman = saat0.Add(7 * time.Minute) }, NedenYapitZamani},

		// 1. deneme onaylandı, tam yeniden koşu (2. deneme) reddedildi: reddedilen kapı işi koşmamıştır (koşucu ve
		// adım yok); 1. denemenin onayı 2. denemenin kaydını geçirmez.
		{"reddedilen yeniden koşu", ikinciDeneme, func(s *senaryo) {
			s.onaylar = []any{s.onaylar[0], map[string]any{"state": "rejected", "user": map[string]any{"login": "yustyy", "id": yusufID}, "environments": []any{map[string]any{"name": "production"}}}}
			is := s.ekDeneme[2].isler[1].(map[string]any)
			is["status"], is["conclusion"], is["runner_id"], is["steps"], is["completed_at"] = "completed", "failure", nil, []any{}, z(41)
			is["started_at"] = z(41)
		}, NedenIs},
		{"yalnız başarısız işler yeniden koşturulmuş (kopya iş)", ikinciDeneme, func(s *senaryo) {
			is := s.ekDeneme[2].isler[1].(map[string]any)
			is["created_at"], is["started_at"] = z(40), z(20)
		}, NedenIs},
		{"onaylayanın adı tutuyor kimliği tutmuyor", topluSenaryo, func(s *senaryo) {
			s.onaylar = []any{map[string]any{"state": "approved", "user": map[string]any{"login": "yustyy", "id": 1}, "environments": []any{map[string]any{"name": "production"}}}}
		}, NedenOnaylayan},
		{"production onayı production-keycloak kaydını geçirmez", topluSenaryo, func(s *senaryo) { s.dagitim["environment"] = "production-keycloak" }, NedenOnay},
		{"kayıt dal adıyla açılmış", topluSenaryo, func(s *senaryo) { s.dagitim["ref"] = "main" }, NedenSHA},
		{"daha yeni ayar koşusu var", ayarSenaryo, func(s *senaryo) { s.enSon = kosuNo + 1 }, NedenEski},
		{"daha yeni plan koşusu var", planSenaryo, func(s *senaryo) { s.enSon = kosuNo + 1 }, NedenEski},
		{"ayar koşusunun daha yeni denemesi var", ayarSenaryo, func(s *senaryo) { s.kosu["run_attempt"] = 2 }, NedenEski},
		{"ayar planının süresi dolmuş", ayarSenaryo, func(s *senaryo) { s.gunluk.ayarZaman = simdiSaat.Add(-25 * time.Hour) }, NedenPlanSuresi},
		{"kayıt iş bittikten sonra açılmış", topluSenaryo, func(s *senaryo) {
			s.isler[1].(map[string]any)["status"], s.isler[1].(map[string]any)["conclusion"] = "completed", "success"
			s.isler[1].(map[string]any)["completed_at"] = z(20)
		}, NedenZaman},
		{"yük dize", topluSenaryo, func(s *senaryo) { s.yukHam = []byte(`"{\"surum\":1}"`) }, NedenYuk},
		{"yükte büyük harfli anahtar", topluSenaryo, func(s *senaryo) {
			s.yukHam = []byte(`{"surum":1,"KOSU":4242,"deneme":1,"plan_sha256":"` + strings.Repeat("a", 64) + `"}`)
		}, NedenYuk},
		{"yükte yinelenen anahtar", topluSenaryo, func(s *senaryo) {
			s.yukHam = []byte(`{"surum":1,"kosu":1,"kosu":4242,"deneme":1,"plan_sha256":"` + strings.Repeat("a", 64) + `"}`)
		}, NedenYuk},
		{"görev planı toplu türünde", gorevSenaryo, func(s *senaryo) {
			s.plan = topluSenaryo().plan
			s.plan["ortam"] = "production-config"
			delete(s.plan, "urunler")
		}, NedenPlan},
		{"görevi skylab-release açmış", gorevSenaryo, func(s *senaryo) {
			s.dagitim["creator"] = map[string]any{"login": "skylab-release[bot]", "type": "Bot"}
		}, NedenOlusturan},
		{"oluşturan kişi (GitHub'ın ortam kaydı gibi)", topluSenaryo, func(s *senaryo) {
			s.dagitim["creator"] = map[string]any{"login": "yustyy", "type": "User"}
		}, NedenOlusturan},
		{"ürün kaydını GITHUB_TOKEN açmış", topluSenaryo, func(s *senaryo) {
			s.dagitim["creator"] = map[string]any{"login": "github-actions[bot]", "type": "Bot"}
		}, NedenOlusturan},
		{"yükte bilinmeyen alan", topluSenaryo, func(s *senaryo) { s.yuk["fazla"] = 1 }, NedenYuk},
		{"yükte plan özeti yok", topluSenaryo, func(s *senaryo) { s.yuk["plan_sha256"] = "" }, NedenYuk},
		{"onaysız plan kaydı özet taşıyor", planSenaryo, func(s *senaryo) { s.yuk["plan_sha256"] = strings.Repeat("1", 64) }, NedenYuk},
		{"kayıt işlenmiş", topluSenaryo, func(s *senaryo) { s.gunluk.islenmis[dagitimNo] = true }, NedenIslenmis},
		{"koşunun bu denemesi başka kayıtla işlenmiş", topluSenaryo, func(s *senaryo) {
			s.gunluk.kosuIslenmis[fmt.Sprintf("toplu/%d/1", kosuNo)] = true
		}, NedenIslenmis},
		{"çatal koşu", topluSenaryo, func(s *senaryo) { s.kosu["head_repository"] = depo("baskasi/skylab-infra") }, NedenKosu},
		{"koşu yok", topluSenaryo, func(s *senaryo) { s.yuk["kosu"] = 999 }, NedenKosu},
		{"deneme koşudan büyük", topluSenaryo, func(s *senaryo) { s.yuk["deneme"] = 2 }, NedenDeneme},
		{"yapıt yok", topluSenaryo, func(s *senaryo) { s.yapitlar = []any{} }, NedenYapit},
		{"yapıt başka koşunun", topluSenaryo, func(s *senaryo) {
			s.yapitlar[0].(map[string]any)["workflow_run"] = map[string]any{"id": 1, "head_sha": sha}
		}, NedenYapit},
		{"yapıt onay beklemesinden sonra yüklenmiş", topluSenaryo, func(s *senaryo) { s.yapitlar[0].(map[string]any)["created_at"] = z(7) }, NedenYapitZamani},
		{"yapıt önceki denemeden", topluSenaryo, func(s *senaryo) {
			s.deneme["run_started_at"] = z(5)
			s.yapitlar[0].(map[string]any)["created_at"] = saat0.Add(4 * time.Minute).Format(time.RFC3339)
		}, NedenYapitZamani},
		{"arşivde fazladan dosya", topluSenaryo, func(s *senaryo) {
			s.zipAdlar = []string{"plan.json", "betik.sh"}
			s.zipFazla = map[string][]byte{"betik.sh": []byte("echo")}
		}, NedenYapit},
		{"plan başka koşu için", topluSenaryo, func(s *senaryo) { s.plan["kosu"] = 1 }, NedenPlan},
		{"plan başka ortam için", topluSenaryo, func(s *senaryo) { s.plan["ortam"] = "production-keycloak" }, NedenUrun},
		{"planda katalog dışı ürün", topluSenaryo, func(s *senaryo) {
			s.plan["urunler"].([]any)[0].(map[string]any)["ad"] = "forms-backend"
		}, NedenUrun},
		{"planın süresi dolmuş", topluSenaryo, func(s *senaryo) { s.plan["son_gecerlilik"] = z(25) }, NedenPlanSuresi},
		{"plan başka ajan sürümü için", topluSenaryo, func(s *senaryo) { s.plan["ajan_surumu"] = "v0.0.9" }, NedenAjanSurumu},
	}
	for _, d := range durumlar {
		t.Run(d.ad, func(t *testing.T) {
			s := d.kur()
			d.boz(s)
			_, err := dogrula(t, s)
			n, ok := RetNedeni(err)
			if !ok || n != d.neden {
				t.Fatalf("beklenen red %q, gelen %v", d.neden, err)
			}
		})
	}
}

func TestBizimDegil(t *testing.T) {
	// GitHub'ın ortam işi için kendiliğinden açtığı kayıt: task "deploy", oluşturan koşuyu başlatan kişi.
	s := topluSenaryo()
	s.dagitim["task"] = "deploy"
	s.dagitim["creator"] = map[string]any{"login": "yustyy", "type": "User"}
	if _, err := dogrula(t, s); !errors.Is(err, ErrBizimDegil) {
		t.Fatalf("beklenen ErrBizimDegil, gelen %v", err)
	}
}

func TestGeciciHata(t *testing.T) {
	s := topluSenaryo()
	gh, d, v := s.kur(t)
	gh.Kod[fmt.Sprintf("%s/actions/runs/%d", depoYolu, kosuNo)] = 502
	_, err := v.Dogrula(context.Background(), d)
	if err == nil {
		t.Fatal("hata bekleniyordu")
	}
	if _, ok := RetNedeni(err); ok {
		t.Fatalf("GitHub 502 kesin red sayıldı: %v", err)
	}
}

func TestRetIletisiDegerTasimaz(t *testing.T) {
	for n := range aciklamalar {
		e := (&Ret{Neden: n}).Error()
		if strings.ContainsAny(e, "@/") || strings.Contains(e, "sha256:") {
			t.Errorf("%s: %q", n, e)
		}
	}
}
