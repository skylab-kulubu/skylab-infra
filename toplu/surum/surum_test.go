package surum

import (
	"slices"
	"strings"
	"testing"
)

func TestCoz(t *testing.T) {
	for _, ad := range []string{"v0.0.0", "v1.2.3", "v10.20.30"} {
		if s, ok := Coz(ad); !ok || s.String() != ad {
			t.Errorf("%s: %v %v", ad, s, ok)
		}
	}
	for _, ad := range []string{"", "1.2.3", "v1.2", "v1.2.3-rc.1", "v01.2.3", "v1.2.3\n", "latest", "v99999999999999999999.0.0"} {
		if _, ok := Coz(ad); ok {
			t.Errorf("%q kabul edildi", ad)
		}
	}
}

func TestSonraki(t *testing.T) {
	for _, d := range []struct {
		onceki, mesajlar, sonraki string
	}{
		{"v1.1.3", "fix: a (#1)", "v1.1.4"},
		{"v1.1.3", "Başlıksız eski commit", "v1.1.4"},
		{"v1.1.3", "docs: a|feat(x): b|fix: c", "v1.2.0"},
		{"v1.1.3", "feat: a|fix(y)!: b", "v2.0.0"},
		{"v1.1.3", "chore: a\n\ngövde\nBREAKING CHANGE: b", "v2.0.0"},
		{"v1.1.3", "fix: a\n\nBREAKING-CHANGE: b", "v2.0.0"},
		{"v1.1.3", "fix: a\n\nBu bir BREAKING CHANGE: değil", "v1.1.4"},
		{"v0.4.2", "feat!: a", "v0.5.0"},
		{"v0.4.2", "feature: a", "v0.4.3"},
	} {
		onceki, _ := Coz(d.onceki)
		var c []Commit
		for _, m := range strings.Split(d.mesajlar, "|") {
			c = append(c, Commit{Mesaj: m})
		}
		if s := onceki.Sonraki(c); s.String() != d.sonraki {
			t.Errorf("%s + %q = %s, beklenen %s", d.onceki, d.mesajlar, s, d.sonraki)
		}
	}
}

func TestKayan(t *testing.T) {
	for _, d := range []struct{ s, hepsi, kayan string }{
		{"v1.2.0", "v1.1.3 v1.2.0", "v1.2 v1 latest"},
		{"v1.1.4", "v1.1.3 v1.2.0", "v1.1"},
		{"v1.9.0", "v1.8.0 v2.0.0", "v1.9 v1"},
		{"v1.1.4", "v1.1.5", ""},
		{"v0.3.0", "v0.2.9", "v0.3 latest"},
		{"v1.0.0", "", "v1.0 v1 latest"},
	} {
		s, _ := Coz(d.s)
		var hepsi []Surum
		for _, ad := range strings.Fields(d.hepsi) {
			b, _ := Coz(ad)
			hepsi = append(hepsi, b)
		}
		if k := s.Kayan(hepsi); !slices.Equal(k, strings.Fields(d.kayan)) {
			t.Errorf("%s (%s): %v", d.s, d.hepsi, k)
		}
	}
}

func TestNotlar(t *testing.T) {
	const sha = "abcdef0123456789abcdef0123456789abcdef01"
	not := Notlar([]Commit{
		{sha, "ci: eylemler (#1)"},
		{sha, "fix(liste): boş kutu (#2)\r\n\r\ngövde"},
		{sha, "feat: yeni ekran (#3)"},
		{sha, "Eski biçim"},
		{sha, "fix: @birisi istedi (#4)"},
		{sha, "refactor(x)!: bilet 12 uyarınca"},
		{sha, "docs: @types/node notu (#5)"},
		{sha, "ci: \x1b[31mrenk\x1b[0m\rve \u202eters\u2069\x00 yazı (#6)"},
		{sha, "ci: @\x00birisi (#7)"},
	})
	want := `### Kırıcı değişiklikler

- ayrıntı abcdef0 commit'inde

### Yeni

- yeni ekran (#3)

### Düzeltme

- **liste:** boş kutu (#2)
- ayrıntı PR'da (#4)

### Altyapı

- eylemler (#1)
- [31mrenk[0mve ters yazı (#6)
- ayrıntı PR'da (#7)

### Belge

- @types/node notu (#5)

### Diğer

- Eski biçim

`
	if not != want {
		t.Fatalf("not:\n%s", not)
	}
}
