package fark

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

type sahteOkuyucu map[string]string

func (o sahteOkuyucu) Oku(_ context.Context, yol string, v any) error {
	yol, _, _ = strings.Cut(yol, "?")
	if o[yol] == "" {
		return errors.New("404 " + yol)
	}
	return json.Unmarshal([]byte(o[yol]), v)
}

const kisi = `{"type":"User","reviewer":{"login":"yustyy","id":72147465,"type":"User"}}`

func ortam(ad string) string {
	return `{"id":1,"name":"` + ad + `","updated_at":"2026-12-01T00:00:00Z","can_admins_bypass":false,
	"protection_rules":[{"id":2,"type":"branch_policy"},{"id":3,"type":"required_reviewers","prevent_self_review":false,"reviewers":[` + kisi + `]}],
	"deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true}}`
}

// canliGitHub GitHub'ın yanıtlarının biçimidir: numaralar, tarihler ve dosyada yazmayan yeni alanlar dahil.
func canliGitHub() sahteOkuyucu {
	o := sahteOkuyucu{
		"/rules/branches/main": `[{"type":"deletion","ruleset_id":9},{"type":"non_fast_forward"},{"type":"required_linear_history"},
			{"type":"pull_request","parameters":{"allowed_merge_methods":["squash"],"dismiss_stale_reviews_on_push":true,"yeni_alan":true,
			"dismissal_restriction":{"enabled":false,"allowed_actors":[]},"require_extra_approval_for_unattributed_changes":true,"required_reviewers":[],
			"require_code_owner_review":false,"require_last_push_approval":false,"required_approving_review_count":0,"required_review_thread_resolution":false}},
			{"type":"required_status_checks","parameters":{"do_not_enforce_on_create":false,"strict_required_status_checks_policy":false,"required_status_checks":[
			{"context":"go","integration_id":15368},{"context":"tarama","integration_id":15368},{"context":"yapi","integration_id":15368},
			{"context":"baslik / baslik","integration_id":15368}]}}]`,
		"/environments": `{"environments":[{"id":4,"name":"plan","can_admins_bypass":true,"protection_rules":[],"deployment_branch_policy":null},` +
			ortam("production") + "," + ortam("production-config") + "," + ortam("production-keycloak") + `],"total_count":4}`,
	}
	for _, ad := range []string{"production", "production-config", "production-keycloak"} {
		o["/environments/"+ad+"/deployment-branch-policies"] = `{"total_count":1,"branch_policies":[{"id":5,"name":"main","type":"branch"}]}`
	}
	return o
}

func TestGitHubAyarlari(t *testing.T) {
	depo := func(context.Context) (motor.Girdi, error) { return motor.Girdi{Dizin: "../.."}, nil }
	const kurallar, ortamlar = "/rules/branches/main", "/environments"
	for _, o := range []struct {
		ad, yol, eski, yeni string
		bek                 string
	}{
		{"aynı", kurallar, "", "", ""},
		{"kural kalkmış", kurallar, `{"type":"non_fast_forward"},`, "", "dal main: kural non_fast_forward yok"},
		{"kural eklenmiş", kurallar, `{"type":"non_fast_forward"}`, `{"type":"non_fast_forward"},{"type":"creation"}`, "dal main: kural creation fazla"},
		{"iki kez", kurallar, `{"type":"non_fast_forward"}`, `{"type":"non_fast_forward"},{"type":"non_fast_forward"}`, "dal main: non_fast_forward kuralı iki kez"},
		{"birleştirme yolu", kurallar, `["squash"]`, `["squash","merge"]`, "dal main: kural pull_request farklı"},
		{"eski inceleme", kurallar, `"dismiss_stale_reviews_on_push":true`, `"dismiss_stale_reviews_on_push":false`, "dal main: kural pull_request farklı"},
		{"inceleme düşürme", kurallar, `"dismissal_restriction":{"enabled":false`, `"dismissal_restriction":{"enabled":true`, "dal main: kural pull_request farklı"},
		{"ek onay", kurallar, `"require_extra_approval_for_unattributed_changes":true`, `"require_extra_approval_for_unattributed_changes":false`, "dal main: kural pull_request farklı"},
		{"yeni dalda denetim yok", kurallar, `"do_not_enforce_on_create":false`, `"do_not_enforce_on_create":true`, "dal main: kural required_status_checks farklı"},
		{"denetim eksik", kurallar, `{"context":"tarama","integration_id":15368},`, "", "dal main: kural required_status_checks farklı"},
		{"denetim başka App", kurallar, `"yapi","integration_id":15368`, `"yapi","integration_id":7`, "dal main: kural required_status_checks farklı"},
		{"yönetici atlar", ortamlar, `"name":"production","updated_at":"2026-12-01T00:00:00Z","can_admins_bypass":false`,
			`"name":"production","can_admins_bypass":true`, "ortam production: can_admins_bypass farklı"},
		{"ortam yok", ortamlar, "," + ortam("production-keycloak") + `],"total_count":4`, `],"total_count":3`, "ortam production-keycloak yok"},
		{"ortam fazla", ortamlar, `],"total_count":4`, `,{"name":"baska","protection_rules":[],"deployment_branch_policy":null}],"total_count":5`, "ortam baska fazla"},
		{"ikinci onaylayıcı", ortamlar, kisi + "]}],\n\t\"deployment_branch_policy\":{\"protected_branches\":false,\"custom_branch_policies\":true}}]",
			kisi + "," + kisi + "]}],\n\t\"deployment_branch_policy\":{\"protected_branches\":false,\"custom_branch_policies\":true}}]",
			"ortam production-keycloak: protection_rules farklı"},
		{"dal serbest", "/environments/production-config/deployment-branch-policies", `"main"`, `"*"`, "ortam production-config: dallar farklı"},
	} {
		gh := canliGitHub()
		if !strings.Contains(gh[o.yol], o.eski) {
			t.Fatalf("%s: örnek yanıtta yok", o.ad)
		}
		gh[o.yol] = strings.Replace(gh[o.yol], o.eski, o.yeni, 1)
		s, err := GitHub(gh, depo).Bak(t.Context())
		if err != nil {
			t.Errorf("%s: %v", o.ad, err)
			continue
		}
		var l []string
		for _, x := range s.Satirlar {
			l = append(l, x.Ileti)
		}
		if o.bek == "" && s.Durum != FarkYok || o.bek != "" && (s.Durum != Fark || !slices.Equal(l, []string{o.bek}) || s.Iz == "" || len(s.Acik) != 0) {
			t.Errorf("%s: %+v", o.ad, s)
		}
	}
	// Başka bir onaylayıcı, sayı ve tür tutsa da farktır; adı hiçbir yere yazılmaz.
	gh := canliGitHub()
	gh[ortamlar] = strings.ReplaceAll(gh[ortamlar], `"login":"yustyy","id":72147465`, `"login":"baskasi","id":1`)
	s, err := GitHub(gh, depo).Bak(t.Context())
	if err != nil || s.Durum != Fark || len(s.Satirlar) != 3 || !strings.Contains(s.Satirlar[0].Ileti, "onaylayıcı ajanın listesinde değil") {
		t.Errorf("yabancı onaylayıcı: %+v %v", s, err)
	}
	for _, x := range s.Satirlar {
		if strings.Contains(x.Ileti, "baskasi") || x.Ileti == rapor.GizliIleti {
			t.Errorf("satır %q", x.Ileti)
		}
	}
	// Bir sayfaya sığmayan liste eksik okunmuş olur.
	for _, yol := range []string{ortamlar, "/environments/production/deployment-branch-policies"} {
		gh := canliGitHub()
		gh[yol] = strings.NewReplacer(`"total_count":4`, `"total_count":101`, `"total_count":1`, `"total_count":101`).Replace(gh[yol])
		if s, err := GitHub(gh, depo).Bak(t.Context()); err == nil {
			t.Errorf("%s eksik ama hata yok: %+v", yol, s)
		}
	}
	for yol := range canliGitHub() {
		gh := canliGitHub()
		delete(gh, yol)
		if s, err := GitHub(gh, depo).Bak(t.Context()); err == nil || s.Durum == Fark {
			t.Errorf("%s okunamadı ama hata yok: %+v", yol, s)
		}
	}
}

func TestIcerir(t *testing.T) {
	coz := func(m string) (v any) {
		if err := json.Unmarshal([]byte(m), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, o := range []struct {
		istenen, canli string
		bek            bool
	}{
		{`{"a":1}`, `{"a":1,"b":2}`, true}, {`{"a":1}`, `{"b":2}`, false}, {`{"a":false}`, `{}`, false},
		{`{"a":[]}`, `{"a":[]}`, true}, {`{"a":[]}`, `{}`, false}, {`{"a":[]}`, `{"a":[1]}`, false},
		{`[1,2]`, `[2,1]`, true}, {`[1,1]`, `[1,2]`, false}, {`{}`, `null`, false}, {`1`, `"1"`, false}, {`1`, `{}`, false},
	} {
		if s := icerir(coz(o.istenen), coz(o.canli)); s != o.bek {
			t.Errorf("%s ⊆ %s: %v", o.istenen, o.canli, s)
		}
	}
}

func TestGitHubDosyasi(t *testing.T) {
	d := t.TempDir()
	girdi := func(context.Context) (motor.Girdi, error) { return motor.Girdi{Dizin: d}, nil }
	if _, err := GitHub(canliGitHub(), girdi).Bak(t.Context()); err == nil {
		t.Error("dosya yokken hata yok")
	}
	if err := os.Mkdir(filepath.Join(d, GitHubDizini), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"", "{}", `{"dallar":{"main":{}},"ortamlar":{}}`, `{"dallar":{"main":{}},"ortamlar":{"a":{}},"baska":1}`} {
		if err := os.WriteFile(filepath.Join(d, GitHubDizini, "ayarlar.json"), []byte(m), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := GitHub(canliGitHub(), girdi).Bak(t.Context()); err == nil {
			t.Errorf("%q kabul edildi", m)
		}
	}
	dusen := func(context.Context) (motor.Girdi, error) { return motor.Girdi{}, errors.New("yok") }
	if _, err := GitHub(canliGitHub(), dusen).Bak(t.Context()); err == nil {
		t.Error("içerik yokken hata yok")
	}
}
