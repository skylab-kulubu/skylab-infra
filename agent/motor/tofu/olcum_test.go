package tofu

import (
	"context"
	"net/url"
	"strings"
	"testing"
)

func TestDusenKaynaklar(t *testing.T) {
	h := "Error: x\n\n  with dokploy_application.k3,\n  on uretilen.tf line 1:\nError: y\n  with dokploy_redis.k1,\n  with dokploy_application.k3,"
	d := dusenKaynaklar(h)
	if len(d) != 2 || d[0] != "dokploy_application.k3" || d[1] != "dokploy_redis.k1" {
		t.Fatalf("%v", d)
	}
	if o := hataOzetleri(h); len(o) != 2 || o[0] != "x" {
		t.Fatalf("%v", o)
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
