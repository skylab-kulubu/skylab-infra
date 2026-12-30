package tofu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/kilit"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/sabitler"
)

func TestHataBloklari(t *testing.T) {
	h := "╷\n│ Error: Missing Configuration for Required Attribute\n│\n│   with dokploy_postgres.k1,\n│   on uretilen.tf line 3:\n│    3: database_password = null\n╵\n╷\n│ Error: json: cannot unmarshal array\n│\n│   with dokploy_application.k3,\n╵\nError: Cannot import non-existent remote object\n"
	b := hataBloklari(h)
	if len(b) != 3 || b[0].adres != "dokploy_postgres.k1" || b[1].adres != "dokploy_application.k3" || b[2].adres != "" ||
		b[0].baslik != "Missing Configuration for Required Attribute" {
		t.Fatalf("%+v", b)
	}
	for _, metin := range []string{"Error: ayrinti-ornegi", "Error: Invalid Attribute Value ayrinti-ornegi\n    3: veri"} {
		b := hataBloklari(metin)
		if len(b) != 1 || strings.Contains(b[0].baslik, "ayrinti-ornegi") {
			t.Fatal("sağlayıcının metni hata sınıfına girdi")
		}
	}
}

func TestHaricMi(t *testing.T) {
	haric := []string{"forms", "arge", "skylab-site"}
	for ad, beklenen := range map[string]bool{
		"sky-lab-production-forms-backend-x": true, "sky-lab-production-arge-1": true, "skylab-site-abc": true,
		"sky-lab-production-platforms-x": false, "sky-lab-production-large-x": false, "sky-lab-skynotify-backend-x": false,
	} {
		if haricMi(ad, haric) != beklenen {
			t.Fatalf("%s: %v", ad, !beklenen)
		}
	}
}

func TestOlcumYonetilmeyenServisler(t *testing.T) {
	for _, ad := range []string{"production-formsfrontend", "sandbox-formsfrontend", "production-main-frontend", "sandbox-skylabsite",
		"production-forms", "sandbox-forms", "production-inscribed", "sandbox-arge"} {
		if !haricMi("sky-lab-"+ad+"-abc123", nil) {
			t.Errorf("yönetilmeyen uygulama hedef oldu: %s", ad)
		}
	}
	for _, ad := range []string{"sandbox-main-frontend", "production-skylabsite", "production-platforms", "sandbox-large", "production-main-frontend-worker"} {
		if haricMi("sky-lab-"+ad+"-abc123", nil) {
			t.Errorf("benzer ad yanlış dışlandı: %s", ad)
		}
	}
}

// Sınıflamanın kendisi sir paketinde sınanır; burada raporun hangi satırı nereye yazdığı ve hiçbir değerin, başvuru
// yolunun ya da ad sanılan değer parçasının rapora girmediği sınanır.
func TestDuzSirSay(t *testing.T) {
	r := yeniOlcumRaporu()
	(&Olcum{}).duzSirSay("uyg", map[string]any{
		"env": strings.Join([]string{
			"DB_PASSWORD=gizli-deger", "API_TOKEN=${{vault.kv/gizli-yol#gizli-alan}}", "# SECRET=gizli-deger", "#DB_PASSWORD=gizli-deger", "# olagan aciklama", "#KAPALI_AYAR=x7Kp9QzR4vLm", "# x7Kp9QzR4vLm", "#KAPALI_PORT=8080", "NORMAL=1", "JWT_SECRET='gizli-deger'", "BOS_TOKEN=",
			"V1_TOKEN_AUDIENCE_MODE=log", "ENCRYPTION_KEY=gizli-deger", "S3_ACCESS_KEY=gizli-deger",
			"DEPO_URL=https://gizlideger@example.org/y", "KANCA_URL=https://x.example.org/y?token=gizli-deger", "BAGLANTI_METNI=Server=db;Password=gizli-deger",
			"OZEL_AYAR=x7Kp9QzR4vLm",
			// Çok satırlı bir değerin parçası ad olarak basılmaz.
			"gizliTokenparcasi==", "JBSWY3DPEHPK3PXPGIZLI==",
		}, "\n"),
		"buildArgs": "NPM_TOKEN=x",
	}, &r)
	if r.DuzSir["uyg env"] != 10 || r.AtlananYorum != 2 || r.DuzSir["uyg buildArgs"] != 1 || len(r.DuzSir) != 2 {
		t.Fatalf("%v", r.DuzSir)
	}
	yaz := func(l []SirAdi) (adlar []string) {
		for _, x := range l {
			ek := ""
			if x.Yorum {
				ek = " yorum"
			}
			adlar = append(adlar, x.Yer+" "+x.Alan+" "+x.Ad+" "+x.Durum+ek)
		}
		return adlar
	}
	want := []string{"uyg env DB_PASSWORD bak", "uyg env SECRET bak yorum", "uyg env DB_PASSWORD bak yorum", "uyg env JWT_SECRET bak", "uyg env V1_TOKEN_AUDIENCE_MODE ayar", "uyg env ENCRYPTION_KEY bak",
		"uyg env S3_ACCESS_KEY bak", "uyg env DEPO_URL bak", "uyg env KANCA_URL bak", "uyg env BAGLANTI_METNI bak", "uyg env (ad basılmadı) bak", "uyg buildArgs NPM_TOKEN bak"}
	if adlar := yaz(r.SirAdlari); !slices.Equal(adlar, want) {
		t.Fatalf("adlar %v, beklenen %v", adlar, want)
	}
	if adlar := yaz(r.Taninmayan); !slices.Equal(adlar, []string{"uyg env KAPALI_AYAR taninmadi yorum", "uyg env (ad basılmadı) taninmadi yorum", "uyg env OZEL_AYAR taninmadi", "uyg env (ad basılmadı) taninmadi"}) {
		t.Fatalf("tanınmayanlar %v", adlar)
	}

	var cikti strings.Builder
	dosya := filepath.Join(t.TempDir(), "rapor.json")
	if err := (&Olcum{Cikti: &cikti, Rapor: dosya}).yaz(r); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(dosya)
	if err != nil {
		t.Fatal(err)
	}
	for _, metin := range []string{cikti.String(), string(b)} {
		for _, x := range []string{"gizli", "vault.", "x7Kp9QzR4vLm", "JBSWY3DP", "example.org"} {
			if strings.Contains(strings.ToLower(metin), strings.ToLower(x)) {
				t.Errorf("raporda %q var", x)
			}
		}
	}
	for _, x := range []string{"DÜZ SIR TOPLAM: 11 satır", "DB_PASSWORD (bak, yorum satırı)", "ATLANAN YORUM: 2 satır", "TANINMADI uyg env: OZEL_AYAR\n", "TANINMADI uyg env: KAPALI_AYAR (yorum satırı)", "TANINMAYAN TOPLAM: 4 satır"} {
		if !strings.Contains(cikti.String(), x) {
			t.Errorf("çıktıda %q yok:\n%s", x, cikti.String())
		}
	}
}

func TestYilanAdiVeIliski(t *testing.T) {
	if yilanAdi("stopGracePeriodSwarm") != "stop_grace_period_swarm" || yilanAdi("env") != "env" {
		t.Fatal(yilanAdi("stopGracePeriodSwarm"))
	}
	if !iliski(map[string]any{"a": 1}) || !iliski([]any{map[string]any{}}) || iliski([]any{"a"}) || iliski("x") {
		t.Fatal("ilişki sınıflaması")
	}
}

func TestOlcumYapilandirmasiKimlikleriTirnaklar(t *testing.T) {
	y := olcumYapilandirmasi([]hedef{{tur: "dokploy_application", ad: "k1", id: "abc_DEF-1"}, {tur: "dokploy_domain", ad: "k1", id: "application:a:b"}})
	for _, p := range []string{"to = dokploy_application.k1\n  id = \"abc_DEF-1\"", "id = \"application:a:b\"", `version = "= ` + sabitler.Dokploy.Surum + `"`, "ephemeral = true"} {
		if !strings.Contains(y, p) {
			t.Fatalf("%q yok:\n%s", p, y)
		}
	}
	if !strings.Contains(olcumSifrelemesi("p"), `key_provider "pbkdf2"`) {
		t.Fatal("ölçüm planı şifrelenmiyor")
	}
}

type sahteOkuyucu struct {
	cagrilar  []string
	projeler  []any
	servisler map[string]map[string]any
}

func (s *sahteOkuyucu) Oku(_ context.Context, uc string, q url.Values, v any) error {
	s.cagrilar = append(s.cagrilar, uc+q.Encode())
	if uc == "project.all" {
		*v.(*any) = s.projeler
		return nil
	}
	id := q.Get(strings.TrimSuffix(uc, ".one") + "Id")
	if m, ok := s.servisler[id]; ok {
		*v.(*map[string]any) = m
		return nil
	}
	return errors.New("beklenmeyen okuma")
}

func TestOlcumKaynakYoksaDurur(t *testing.T) {
	o := &Olcum{Okuyucu: &sahteOkuyucu{}, Calisma: t.TempDir()}
	if _, err := o.Kos(context.Background()); err == nil {
		t.Fatal("kaynaksız ölçüm geçti")
	}
}

func TestOlcumKilitTemizliktenOnce(t *testing.T) {
	d := filepath.Join(t.TempDir(), "olcum")
	acik := filepath.Join(d, "is-devam")
	if err := os.MkdirAll(acik, 0o700); err != nil {
		t.Fatal(err)
	}
	k, err := kilit.Dene(d + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer k.Birak()
	okuyucu := &sahteOkuyucu{}
	o := &Olcum{Okuyucu: okuyucu, Calisma: d}
	if _, err := o.Kos(t.Context()); !errors.Is(err, kilit.ErrTutuluyor) || len(okuyucu.cagrilar) != 0 {
		t.Fatalf("eşzamanlı ölçüm durmadı: %v", err)
	}
	if _, err := os.Stat(acik); err != nil {
		t.Fatal("koşan işin dizini silindi")
	}
}

func TestOlcumBasarisizRapor(t *testing.T) {
	d := t.TempDir()
	var cikti bytes.Buffer
	o := &Olcum{Okuyucu: &sahteOkuyucu{}, Calisma: filepath.Join(d, "olcum"), Cikti: &cikti, Rapor: d}
	_, err := o.Kos(t.Context())
	if err == nil || !strings.Contains(err.Error(), "rapor") {
		t.Fatalf("rapor yazılamadı ama hata yok: %v", err)
	}
	o.Rapor = filepath.Join(d, "olcum.json")
	_, err = o.Kos(t.Context())
	b, okuma := os.ReadFile(o.Rapor)
	var r map[string]any
	if err == nil || okuma != nil || json.Unmarshal(b, &r) != nil || r["tamamlandi"] != false || strings.Contains(cikti.String(), "içe aktarıldı") {
		t.Fatal("başarısız deneme başarılı gibi gösterildi")
	}
}

func TestOlcumIptalRaporu(t *testing.T) {
	ctx, iptal := context.WithCancel(t.Context())
	iptal()
	o := &Olcum{Rapor: filepath.Join(t.TempDir(), "olcum.json")}
	// Plan tamamlandıktan sonra, rapor hazırlanırken gelen iptal.
	r, err := o.sonuclandir(ctx, yeniOlcumRaporu(), nil)
	veri, okuma := os.ReadFile(o.Rapor)
	var kayit map[string]any
	if !errors.Is(err, context.Canceled) || r.Tamamlandi || okuma != nil ||
		json.Unmarshal(veri, &kayit) != nil || kayit["tamamlandi"] != false {
		t.Fatal("iptal edilen ölçüm tamamlanmış görünüyor")
	}
}

func ornekProje(ad, id string, servisler ...any) map[string]any {
	return map[string]any{"name": ad, "projectId": id, "env": "", "environments": []any{map[string]any{
		"environmentId": "e" + id, "name": "production", "isDefault": true, "applications": servisler,
	}}}
}

func TestOlcumProjeSiniriVeKimlik(t *testing.T) {
	pr := ornekProje("SKY LAB Production", "pr", map[string]any{"applicationId": "a"}, map[string]any{},
		map[string]any{"applicationId": "b"}, map[string]any{"applicationId": "c"}, map[string]any{"applicationId": "d"})
	sb := ornekProje("SKY LAB Sandbox", "sb", map[string]any{"applicationId": "s"})
	dis := ornekProje("SKY LAB Tools", "x", map[string]any{"applicationId": "dis"})
	dis["env"] = "TEST_TOKEN=ornek"
	pr["environments"] = append(pr["environments"].([]any), map[string]any{"name": "production", "environmentId": "eX",
		"isDefault": false, "applications": []any{map[string]any{"applicationId": "fazla"}}})
	pr["env"] = "TEST_TOKEN=ornek"
	dizi(sb["environments"])[0]["env"] = ""
	dizi(sb["environments"])[0]["postgres"] = []any{map[string]any{"postgresId": "db"}}
	okuyucu := &sahteOkuyucu{projeler: []any{pr, sb, dis}, servisler: map[string]map[string]any{
		"a": {"applicationId": "a", "environmentId": "epr", "appName": "sky-lab-production-core-abc123",
			"domains": []any{map[string]any{"domainId": "d1", "applicationId": "a"}, map[string]any{"domainId": "d2", "applicationId": "b"}}},
		"b":  {"applicationId": "yanlis", "environmentId": "epr", "appName": "sky-lab-production-core-abc123", "env": "B_TOKEN=ornek"},
		"c":  {"applicationId": "c", "environmentId": "esb", "appName": "sky-lab-production-core-abc123"},
		"d":  {"applicationId": "d", "environmentId": "epr", "appName": "sky-lab-sandbox-core-abc123"},
		"s":  {"applicationId": "s", "environmentId": "esb", "appName": "sky-lab-sandbox-skylabsite-abc123", "env": "S_TOKEN=ornek"},
		"db": {"postgresId": "db", "environmentId": "esb", "appName": "sky-lab-sandbox-postgres-abc123"},
	}}
	okuyucu.servisler["epr"] = map[string]any{"environmentId": "epr", "projectId": "pr", "env": "ORTAM_TOKEN=ornek"}
	o := &Olcum{Okuyucu: okuyucu}
	r := yeniOlcumRaporu()
	h, err := o.hedefleriBul(t.Context(), &r)
	if err != nil || len(h) != 3 || h[0].id != "a" || h[1].id != "application:a:d1" || h[2].id != "db" ||
		len(r.Haric) != 1 || r.Atlanan != 5 || len(r.OrtakOlculemedi) != 0 || len(r.DuzSir) != 2 || r.DuzSir["proje production env"] != 1 || r.DuzSir["ortam production env"] != 1 {
		t.Fatalf("kapsam veya kimlik denetimi: %v %+v", err, r)
	}
	if !slices.Equal(okuyucu.cagrilar, []string{"project.all", "environment.oneenvironmentId=epr", "application.oneapplicationId=a", "application.oneapplicationId=b",
		"application.oneapplicationId=c", "application.oneapplicationId=d", "application.oneapplicationId=s", "postgres.onepostgresId=db"}) {
		t.Fatalf("beklenmeyen okuma: %v", okuyucu.cagrilar)
	}
}

func TestOlcumBelirsizKapsam(t *testing.T) {
	pr := ornekProje("SKY LAB Production", "pr")
	sb := ornekProje("SKY LAB Sandbox", "sb")
	for _, projeler := range [][]any{{pr}, {pr, pr, sb}, {pr, ornekProje("SKY LAB Sandbox", "pr")}, {pr, ornekProje("SKY LAB Sandbox", "")}} {
		r := yeniOlcumRaporu()
		if _, err := (&Olcum{Okuyucu: &sahteOkuyucu{}}).servisleriBul(t.Context(), projeler, &r); err == nil {
			t.Fatal("tekil olmayan kapsam geçti")
		}
	}
	dizi(sb["environments"])[0]["applications"] = map[string]any{"applicationId": "a"}
	r := yeniOlcumRaporu()
	if _, err := (&Olcum{Okuyucu: &sahteOkuyucu{}}).servisleriBul(t.Context(), []any{pr, sb}, &r); err == nil {
		t.Fatal("bozuk uygulama listesi boş sayıldı")
	}
}

func TestOlcumPlanVeSwarm(t *testing.T) {
	hedefler := []hedef{{tur: "dokploy_application", ad: "k1", id: "a", tam: map[string]any{
		"buildSecrets": "ornek", "networkSwarm": []any{map[string]any{"Target": "ag"}},
		"updateConfigSwarm": map[string]any{"Delay": 1}, "restartPolicySwarm": map[string]any{"Condition": "any"},
		"domains": []any{map[string]any{"domainId": "d"}},
	}}, {tur: "dokploy_application", ad: "k2", id: "b"}}
	alanlar := map[string]map[string]any{"dokploy_application": {"build_secrets": true, "update_config_swarm": true, "restart_policy_swarm": true}}
	const degisim = `{"address":"dokploy_application.k1","type":"dokploy_application","name":"k1",
		"change":{"importing":{"id":"a"},"actions":["no-op"],"before":{"build_secrets":null,"update_config_swarm":{},"restart_policy_swarm":{"condition":"any"}}}}`
	plan := func(s string) []byte { return []byte(`{"resource_changes":[` + s + `]}`) }
	r := yeniOlcumRaporu()
	if err := olcumPlani(&r, plan(degisim), hedefler, hedefler[:1], alanlar); err != nil || r.Planlanan != 1 || r.SifirFark != 1 ||
		r.Okunmayan["dokploy_application"]["build_secrets"] != 1 || r.Okunmayan["dokploy_application"]["update_config_swarm"] != 1 ||
		r.DogrulanamayanSwarm["restartPolicySwarm"] != 1 || r.KarsiliksizAlan["dokploy_application"]["networkSwarm"] != 1 || len(r.KarsiliksizAlan["dokploy_application"]) != 1 {
		t.Fatalf("plan doğrulaması: %v %+v", err, r)
	}
	for ad, veri := range map[string]string{
		"eksik": degisim, "çift": degisim + "," + degisim,
		"fazla":           degisim + "," + strings.ReplaceAll(degisim, "k1", "k3"),
		"içe aktarma yok": degisim + "," + strings.NewReplacer("k1", "k2", `"a"`, `"b"`, "importing", "yok").Replace(degisim),
		"kimlik farklı":   degisim + "," + strings.ReplaceAll(degisim, "k1", "k2"),
	} {
		r := yeniOlcumRaporu()
		if err := olcumPlani(&r, plan(veri), hedefler, hedefler, alanlar); err == nil || r.Planlanan != 0 || r.SifirFark != 0 || len(r.Eylemler) != 0 {
			t.Errorf("geçersiz plan başarılı sayıldı: %s", ad)
		}
	}
	for ad, veri := range map[string]string{
		"boş içe aktarma": strings.Replace(degisim, `{"id":"a"}`, `{}`, 1),
		"null kimlik":     strings.Replace(degisim, `"id":"a"`, `"id":null`, 1),
		"boş kimlik":      strings.Replace(degisim, `"id":"a"`, `"id":""`, 1),
		"başka kimlik":    strings.Replace(degisim, `"id":"a"`, `"id":"ornek"`, 1),
		"bozuk eylem":     strings.Replace(degisim, `["no-op"]`, `["no-op",null]`, 1),
		"birleşik eylem":  strings.Replace(degisim, `["no-op"]`, `["create+delete"]`, 1),
	} {
		r := yeniOlcumRaporu()
		err := olcumPlani(&r, plan(veri), hedefler, hedefler[:1], alanlar)
		if err == nil || strings.Contains(err.Error(), "ornek") || r.Planlanan != 0 || r.SifirFark != 0 || len(r.Eylemler) != 0 {
			t.Errorf("bozuk içe aktarma kabul edildi veya değer basıldı: %s", ad)
		}
	}
}

// Sağlayıcı Swarm ayarlarını JSON metni olarak tutar: Dokploy'daki değerle anlamca aynı metin doğrulanmış sayılır.
// Dokploy'un "dockerfile" alanı (Dockerfile'ın yolu) sağlayıcıda dockerfile_path'tir.
func TestOlcumSwarmMetniVeAlanKarsiligi(t *testing.T) {
	hedefler := []hedef{{tur: "dokploy_application", ad: "k1", id: "a", tam: map[string]any{
		"dockerfile":          "Dockerfile",
		"updateConfigSwarm":   map[string]any{"Parallelism": 1, "Delay": 10000000000, "Order": "start-first"},
		"rollbackConfigSwarm": map[string]any{"Parallelism": 1},
		"healthCheckSwarm":    map[string]any{"Test": []any{"CMD", "true"}},
	}}}
	alanlar := map[string]map[string]any{"dokploy_application": {"dockerfile": true, "dockerfile_path": true,
		"update_config_swarm": true, "rollback_config_swarm": true, "health_check_swarm": true}}
	// update: aynı değer, başka anahtar sırası; rollback: farklı değer; health: metin değil.
	const degisim = `{"address":"dokploy_application.k1","type":"dokploy_application","name":"k1",
		"change":{"importing":{"id":"a"},"actions":["no-op"],"before":{"dockerfile":null,"dockerfile_path":"Dockerfile",
		"update_config_swarm":"{\"Order\":\"start-first\",\"Delay\":10000000000,\"Parallelism\":1}",
		"rollback_config_swarm":"{\"Parallelism\":2}","health_check_swarm":{"Test":["CMD","true"]}}}}`
	r := yeniOlcumRaporu()
	if err := olcumPlani(&r, []byte(`{"resource_changes":[`+degisim+`]}`), hedefler, hedefler, alanlar); err != nil {
		t.Fatal(err)
	}
	if len(r.Okunmayan) != 0 || len(r.KarsiliksizAlan) != 0 {
		t.Errorf("dockerfile dockerfile_path'e okunmuş sayılmalı: okunmayan %v karşılıksız %v", r.Okunmayan, r.KarsiliksizAlan)
	}
	want := map[string]int{"rollbackConfigSwarm": 1, "healthCheckSwarm": 1}
	if !reflect.DeepEqual(r.DogrulanamayanSwarm, want) {
		t.Errorf("Swarm doğrulaması: %v, beklenen %v", r.DogrulanamayanSwarm, want)
	}
	if r.SifirFark != 1 {
		t.Errorf("sıfır fark: %d", r.SifirFark)
	}
}

func TestAyniJSON(t *testing.T) {
	for _, c := range []struct {
		metin any
		deger any
		ayni  bool
	}{
		{`{"a":1,"b":[1,2]}`, map[string]any{"b": []any{1, 2}, "a": 1.0}, true},
		{`{"a":1}`, map[string]any{"a": 2}, false},
		{`bozuk`, map[string]any{"a": 1}, false},
		{map[string]any{"a": 1}, map[string]any{"a": 1}, false},
		{`[{"Target":"ag"}]`, []any{map[string]any{"Target": "ag"}}, true},
	} {
		if got := ayniJSON(c.metin, c.deger); got != c.ayni {
			t.Errorf("ayniJSON(%v, %v) = %v", c.metin, c.deger, got)
		}
	}
}

// Karşılıksız alan kuralı bütün kaynak türlerinde geçerli: yalnız listedeki kimlik ve tarihler sayılmaz, sağlayıcının
// tanımadığı her ayar kendi türünün altında görünür (planlanamayan kaynakta da).
func TestOlcumKarsiliksizAlanButunTurlerde(t *testing.T) {
	hedefler := []hedef{
		{tur: "dokploy_domain", ad: "k1", id: "application:a:d", tam: map[string]any{"domainId": "d", "createdAt": "2026",
			"uniqueConfigKey": 1.0, "applicationId": "a", "host": "ornek", "internalPath": "/", "enabled": true, "stripPath": false}},
		{tur: "dokploy_mount", ad: "k1", id: "m", tam: map[string]any{"mountId": "m", "applicationId": "a", "mountPath": "/veri"}},
		{tur: "dokploy_postgres", ad: "k1", id: "p", tam: map[string]any{"postgresId": "p", "createdAt": "2026", "name": "db", "assignedTo": "uye",
			"networkIds": []any{"ag"}, "healthCheckSwarm": map[string]any{"Retries": 3.0}}},
		{tur: "dokploy_redis", ad: "k1", id: "r", tam: map[string]any{"redisId": "r", "createdAt": "2026", "assignedTo": "uye", "detachDokployNetwork": true}},
	}
	alanlar := map[string]map[string]any{
		"dokploy_domain": {"application_id": true, "host": true}, "dokploy_mount": {"mount_path": true, "service_id": true},
		"dokploy_postgres": {"name": true}, "dokploy_redis": {"name": true},
	}
	degisim := func(tur, id, once string) string {
		return `{"address":"` + tur + `.k1","type":"` + tur + `","name":"k1","change":{"importing":{"id":"` + id + `"},"actions":["no-op"],"before":` + once + `}}`
	}
	gosterim := `{"resource_changes":[` + strings.Join([]string{
		degisim("dokploy_domain", "application:a:d", `{"application_id":"a","host":"ornek"}`),
		degisim("dokploy_mount", "m", `{"mount_path":"/veri","service_id":"a"}`),
		degisim("dokploy_postgres", "p", `{"name":"db"}`)}, ",") + `]}`
	r := yeniOlcumRaporu()
	if err := olcumPlani(&r, []byte(gosterim), hedefler, hedefler[:3], alanlar); err != nil {
		t.Fatal(err)
	}
	want := map[string]map[string]int{
		"dokploy_domain":   {"enabled": 1, "internalPath": 1},
		"dokploy_postgres": {"healthCheckSwarm": 1, "networkIds": 1},
		"dokploy_redis":    {"detachDokployNetwork": 1},
	}
	if !reflect.DeepEqual(r.KarsiliksizAlan, want) || len(r.Okunmayan) != 0 || len(r.DogrulanamayanSwarm) != 0 {
		t.Errorf("karşılıksız %v (beklenen %v), okunmayan %v, Swarm %v", r.KarsiliksizAlan, want, r.Okunmayan, r.DogrulanamayanSwarm)
	}
}
