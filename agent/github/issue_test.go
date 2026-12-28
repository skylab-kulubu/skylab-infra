package github

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/internal/sahtegithub"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

func TestIssuelar(t *testing.T) {
	gh := sahtegithub.Yeni(t)
	i := &Istemci{Taban: gh.URL, Sahip: "o", Depo: "r"}
	ctx := t.Context()
	is := func(no int, baslik, kim string) map[string]any {
		return map[string]any{"number": no, "title": baslik, "user": map[string]any{"login": kim}}
	}
	pr := is(4, "Gece farkı: d", "skylab-deployer[bot]")
	pr["pull_request"] = map[string]any{"url": "x"}
	gh.Yanit["/repos/o/r/issues"] = []any{is(1, "Gece farkı: a", "skylab-deployer[bot]"), is(2, "Gece farkı: b", "baskasi"),
		is(3, "Gece farkı: c", "skylab-release[bot]"), pr}
	acik, err := i.AcikIssuelar(ctx)
	if err != nil || !maps.Equal(acik, map[string]int64{"Gece farkı: a": 1}) {
		t.Fatalf("yalnız ajanın issue'su sayılmalı: %v %v", acik, err)
	}

	if err := i.IssueYaz(ctx, 0, "Gece farkı: a", []string{"Sabit metin.", "", "- kuyruk eklenir: x", "- parola=abc @kisi 10.0.0.5"}); err != nil {
		t.Fatal(err)
	}
	if err := i.IssueYaz(ctx, 7, "Gece farkı: a", nil); err != nil {
		t.Fatal(err)
	}
	if err := i.IssueKapat(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(gh.Yazimlar, []string{"POST /repos/o/r/issues", "PATCH /repos/o/r/issues/7", "PATCH /repos/o/r/issues/7"}) {
		t.Fatalf("yazımlar %v", gh.Yazimlar)
	}
	if g := gh.YazimGovdeleri[0]; !strings.Contains(g, `Sabit metin.\n\n- kuyruk eklenir: x\n`+rapor.GizliIleti) || strings.Contains(g, "abc") {
		t.Fatalf("gövde %s", g)
	}
	if g := gh.YazimGovdeleri[2]; g != `{"state":"closed","state_reason":"completed"}` {
		t.Fatalf("kapatma %s", g)
	}
	for _, b := range []string{"", "Gece farkı: a@b.c"} {
		if err := i.IssueYaz(ctx, 0, b, nil); err == nil {
			t.Errorf("%q başlığı yazıldı", b)
		}
	}
	gh.Kod["/repos/o/r/issues"] = http.StatusForbidden
	if _, err := i.AcikIssuelar(ctx); err == nil {
		t.Error("okunamayan liste boş sayıldı")
	}
}

// Issue token'ı yalnız issue yazar; öteki kiplerin token'ında bu izin yoktur.
func TestIssueIzinleri(t *testing.T) {
	if z := IssueIzinleri(); !maps.Equal(z, Izinler{"issues": "write", "metadata": "read"}) {
		t.Errorf("%v", z)
	}
	for _, z := range []Izinler{GolgeIzinleri(), CanliIzinleri()} {
		if _, var_ := z["issues"]; var_ {
			t.Errorf("issue izni ayrı token'da kalmalı: %v", z)
		}
	}
}

func TestYazimHatasi(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer s.Close()
	i := &Istemci{Taban: s.URL, Sahip: "o", Depo: "r"}
	if i.IssueYaz(t.Context(), 0, "a", nil) == nil || i.IssueYaz(t.Context(), 1, "a", nil) == nil || i.IssueKapat(t.Context(), 1) == nil {
		t.Error("reddedilen yazım başarı sayıldı")
	}
}
