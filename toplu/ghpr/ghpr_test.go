package ghpr

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/toplu/etiket"
)

// sahteGitHub yalnız Oku'nun çağırdığı uçları sunar; istenen yolları kaydeder.
func sahteGitHub(t *testing.T, yanit map[string]any) (*httptest.Server, *[]string) {
	t.Helper()
	var istekler []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		istekler = append(istekler, r.URL.RequestURI())
		if r.Method != http.MethodGet {
			t.Errorf("yalnız GET: %s", r.Method)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer deneme-jetonu" {
			t.Errorf("Authorization %q", got)
		}
		anahtar := r.URL.Path
		if p := r.URL.Query().Get("page"); p != "" {
			if r.URL.Query().Get("per_page") != "100" {
				t.Errorf("per_page %q", r.URL.Query().Get("per_page"))
			}
			anahtar += "?page=" + p
		}
		v, ok := yanit[anahtar]
		if !ok {
			if strings.Contains(anahtar, "?page=") {
				v = []any{}
			} else {
				http.NotFound(w, r)
				return
			}
		}
		_ = json.NewEncoder(w).Encode(v)
	}))
	t.Cleanup(s.Close)
	return s, &istekler
}

func zaman(dk int) string {
	return time.Date(2026, 12, 6, 12, dk, 0, 0, time.UTC).Format(time.RFC3339)
}

func TestOku(t *testing.T) {
	// 101 olay: ikinci sayfa okunmalı. İlk 99'u etiketle ilgisiz.
	var olaylar []any
	for j := 0; j < 99; j++ {
		olaylar = append(olaylar, map[string]any{"event": "commented", "actor": map[string]any{"login": "x"}, "created_at": zaman(0)})
	}
	olaylar = append(olaylar, map[string]any{"event": "labeled", "actor": map[string]any{"login": "kaan"}, "label": map[string]any{"name": "yayina-hazir"}, "created_at": zaman(10)})
	s, istekler := sahteGitHub(t, map[string]any{
		"/repos/skylab-kulubu/core-frontend/pulls/7": map[string]any{
			"user": map[string]any{"login": "kaan"}, "merged": true, "merged_by": map[string]any{"login": "yustyy"},
			"body": "Bağımlılık: core-backend#582\r\n", "labels": []any{map[string]any{"name": "yayina-hazir"}, map[string]any{"name": "goc-incelendi"}},
			"head": map[string]any{"sha": "abc"}, "base": map[string]any{"ref": "main"},
		},
		"/repos/skylab-kulubu/core-frontend/issues/7/events?page=1": olaylar,
		"/repos/skylab-kulubu/core-frontend/issues/7/events?page=2": []any{
			map[string]any{"event": "labeled", "actor": map[string]any{"login": "yustyy"}, "label": map[string]any{"name": "goc-incelendi"}, "created_at": zaman(30)},
		},
		"/repos/skylab-kulubu/core-frontend/pulls/7/files?page=1": []any{
			map[string]any{"filename": "src/a.ts"},
			map[string]any{"filename": "db/migrations/20261207120000_x.up.sql"},
		},
		"/repos/skylab-kulubu/core-frontend/pulls/7/commits?page=1": []any{
			map[string]any{"sha": "c1", "commit": map[string]any{"committer": map[string]any{"date": zaman(1)}}},
			map[string]any{"sha": "c2", "commit": map[string]any{"committer": map[string]any{"date": zaman(2)}}},
			map[string]any{"sha": "c3", "commit": map[string]any{"committer": map[string]any{"date": zaman(3)}}},
		},
		// c3: main'in dala birleştirilmesi; main'den gelen başka bir göçe dokunur (PR'ın değil), sayılmaz. İlk sayfası dolu.
		"/repos/skylab-kulubu/core-frontend/commits/c3?page=1": map[string]any{"files": yuzDosya("src/b")},
		"/repos/skylab-kulubu/core-frontend/commits/c3?page=2": map[string]any{"files": []any{map[string]any{"filename": "db/migrations/20261206000000_main.up.sql"}}},
		"/repos/skylab-kulubu/core-frontend/commits/c2?page=1": map[string]any{"files": []any{map[string]any{"filename": "db/migrations/20261207120000_x.up.sql"}}},
	})
	i := &Istemci{Taban: s.URL, Jeton: "deneme-jetonu"}
	b, err := i.Oku(context.Background(), "skylab-kulubu", "core-frontend", 7, VarsayilanGocMu)
	if err != nil {
		t.Fatal(err)
	}
	want := etiket.PR{
		Depo: "core-frontend", No: 7, Taban: "main", Yazar: "kaan", Birlestiren: "yustyy", Birlesti: true,
		Etiketler: []string{"yayina-hazir", "goc-incelendi"},
		Olaylar: []etiket.Olay{
			{Tur: "labeled", Etiket: "yayina-hazir", Yapan: "kaan", Zaman: time.Date(2026, 12, 6, 12, 10, 0, 0, time.UTC)},
			{Tur: "labeled", Etiket: "goc-incelendi", Yapan: "yustyy", Zaman: time.Date(2026, 12, 6, 12, 30, 0, 0, time.UTC)},
		},
		Goc: true, GocSonCommit: time.Date(2026, 12, 6, 12, 2, 0, 0, time.UTC),
	}
	if !reflect.DeepEqual(b.PR, want) {
		t.Errorf("PR\n  alınan   %+v\n  beklenen %+v", b.PR, want)
	}
	if b.Govde != "Bağımlılık: core-backend#582\r\n" || b.BasSHA != "abc" {
		t.Errorf("gövde %q baş %q", b.Govde, b.BasSHA)
	}
	// c1 okunmaz: son göç commit'i c2 bulununca durur.
	for _, r := range *istekler {
		if strings.Contains(r, "/commits/c1") {
			t.Errorf("gereksiz istek %s", r)
		}
	}
	// Uçtan uca: okunan bilgiyle kapı geçer.
	k := etiket.Denetle(b.PR, etiket.Kurallar{Ekip: []string{"yustyy"}, Botlar: etiket.VarsayilanBotlar, Otomasyon: etiket.VarsayilanOtomasyon})
	if !k.Gecer {
		t.Errorf("kapı: %q", k.Nedenler)
	}
}

func TestOkuGocsuzVeBirlesmemis(t *testing.T) {
	s, istekler := sahteGitHub(t, map[string]any{
		"/repos/o/d/pulls/3":              map[string]any{"user": map[string]any{"login": "yustyy"}, "merged": false, "merged_by": nil, "body": nil, "labels": []any{}, "head": map[string]any{"sha": "h"}},
		"/repos/o/d/pulls/3/files?page=1": []any{map[string]any{"filename": "README.md", "previous_filename": ""}},
	})
	b, err := (&Istemci{Taban: s.URL, Jeton: "deneme-jetonu"}).Oku(context.Background(), "o", "d", 3, VarsayilanGocMu)
	if err != nil {
		t.Fatal(err)
	}
	if b.PR.Birlesti || b.PR.Birlestiren != "" || b.Govde != "" || b.PR.Goc {
		t.Errorf("%+v", b)
	}
	for _, r := range *istekler {
		if strings.Contains(r, "/commits") {
			t.Errorf("göçsüz PR'da commit okundu: %s", r)
		}
	}
}

func TestOkuTasinanGocDosyasi(t *testing.T) {
	s, _ := sahteGitHub(t, map[string]any{
		"/repos/o/d/pulls/4":              map[string]any{"user": map[string]any{"login": "yustyy"}, "merged": true, "merged_by": map[string]any{"login": "yustyy"}, "labels": []any{}},
		"/repos/o/d/pulls/4/files?page=1": []any{map[string]any{"filename": "eski/x.sql", "previous_filename": "migrations/0011_x.sql"}},
		"/repos/o/d/pulls/4/commits?page=1": []any{
			map[string]any{"sha": "c1", "commit": map[string]any{"committer": map[string]any{"date": zaman(1)}}},
		},
		"/repos/o/d/commits/c1?page=1": map[string]any{"files": []any{map[string]any{"filename": "eski/x.sql", "previous_filename": "migrations/0011_x.sql"}}},
	})
	b, err := (&Istemci{Taban: s.URL, Jeton: "deneme-jetonu"}).Oku(context.Background(), "o", "d", 4, VarsayilanGocMu)
	if err != nil {
		t.Fatal(err)
	}
	if !b.PR.Goc || b.PR.GocSonCommit.IsZero() {
		t.Errorf("taşınan göç görülmedi: %+v", b.PR)
	}
}

func yuzDosya(onek string) []any {
	d := make([]any, 100)
	for j := range d {
		d[j] = map[string]any{"filename": fmt.Sprintf("%s/%d.ts", onek, j)}
	}
	return d
}

func TestOkuCommitSiniri(t *testing.T) {
	var c []any
	for j := 0; j < 250; j++ {
		c = append(c, map[string]any{"sha": fmt.Sprintf("c%d", j), "commit": map[string]any{"committer": map[string]any{"date": zaman(1)}}})
	}
	s, _ := sahteGitHub(t, map[string]any{
		"/repos/o/d/pulls/6":                map[string]any{"user": map[string]any{"login": "yustyy"}, "labels": []any{}},
		"/repos/o/d/pulls/6/files?page=1":   []any{map[string]any{"filename": "db/migrations/1_x.up.sql"}},
		"/repos/o/d/pulls/6/commits?page=1": c[:100],
		"/repos/o/d/pulls/6/commits?page=2": c[100:200],
		"/repos/o/d/pulls/6/commits?page=3": c[200:],
	})
	_, err := (&Istemci{Taban: s.URL, Jeton: "deneme-jetonu"}).Oku(context.Background(), "o", "d", 6, VarsayilanGocMu)
	if err == nil || !strings.Contains(err.Error(), "250 commit") {
		t.Fatalf("hata %v", err)
	}
}

func TestOkuHTTPHatasi(t *testing.T) {
	s, _ := sahteGitHub(t, map[string]any{})
	_, err := (&Istemci{Taban: s.URL, Jeton: "deneme-jetonu"}).Oku(context.Background(), "o", "d", 9, nil)
	if err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("hata %v", err)
	}
}

func TestSayfaSiniri(t *testing.T) {
	dolu := make([]any, 100)
	for j := range dolu {
		dolu[j] = map[string]any{"event": "commented"}
	}
	y := map[string]any{"/repos/o/d/pulls/5": map[string]any{"user": map[string]any{"login": "yustyy"}, "labels": []any{}}}
	for p := 1; p <= enCokSayfa+1; p++ {
		y["/repos/o/d/issues/5/events?page="+strconv.Itoa(p)] = dolu
	}
	s, _ := sahteGitHub(t, y)
	_, err := (&Istemci{Taban: s.URL, Jeton: "deneme-jetonu"}).Oku(context.Background(), "o", "d", 5, nil)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%d sayfadan uzun", enCokSayfa)) {
		t.Fatalf("hata %v", err)
	}
}
