package tofu

import (
	"context"
	"net/url"
	"strings"
	"testing"
)

func TestHataBloklari(t *testing.T) {
	h := "╷\n│ Error: Missing Configuration for Required Attribute\n│\n│   with dokploy_postgres.k1,\n│   on uretilen.tf line 3:\n│    3: database_password = null\n╵\n╷\n│ Error: json: cannot unmarshal array\n│\n│   with dokploy_application.k3,\n╵\nError: Cannot import non-existent remote object\n"
	b := hataBloklari(h)
	if len(b) != 3 || b[0].adres != "dokploy_postgres.k1" || b[1].adres != "dokploy_application.k3" || b[2].adres != "" ||
		b[0].baslik != "Missing Configuration for Required Attribute" {
		t.Fatalf("%+v", b)
	}
	if k := kaynakSatirlariniAt([]byte(h)); strings.Contains(k, "database_password = null") {
		t.Fatalf("kaynak satırı atılmadı: %s", k)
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

func TestDuzSirSay(t *testing.T) {
	o := &Olcum{}
	say := map[string]int{}
	o.duzSirSay("uyg", map[string]any{
		"env":       "DB_PASSWORD=duz-deger\nAPI_TOKEN=${{vault.kv/x#y}}\n# SECRET=yorum\nNORMAL=1\nJWT_SECRET='baska'\nBOS_TOKEN=\n",
		"buildArgs": "NPM_TOKEN=x",
	}, say)
	if say["uyg env"] != 2 || say["uyg buildArgs"] != 1 {
		t.Fatalf("%v", say)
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
	for _, p := range []string{"to = dokploy_application.k1\n  id = \"abc_DEF-1\"", "id = \"application:a:b\"", `version = "= 0.8.0"`, "ephemeral = true"} {
		if !strings.Contains(y, p) {
			t.Fatalf("%q yok:\n%s", p, y)
		}
	}
	if !strings.Contains(olcumSifrelemesi("p"), `key_provider "pbkdf2"`) {
		t.Fatal("ölçüm planı şifrelenmiyor")
	}
}

type sahteOkuyucu struct{ cagrilar []string }

func (s *sahteOkuyucu) Oku(_ context.Context, uc string, _ url.Values, v any) error {
	s.cagrilar = append(s.cagrilar, uc)
	return nil
}

func TestOlcumKaynakYoksaDurur(t *testing.T) {
	o := &Olcum{Okuyucu: &sahteOkuyucu{}}
	if _, err := o.Kos(context.Background()); err == nil {
		t.Fatal("kaynaksız ölçüm geçti")
	}
}
