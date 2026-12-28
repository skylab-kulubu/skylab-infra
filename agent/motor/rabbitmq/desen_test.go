package rabbitmq

import (
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"
)

func TestGenisler(t *testing.T) {
	for _, d := range []struct {
		eski, yeni string
		olmali     bool
	}{
		// Gerçek değişiklikler: yeni bir servis ya da yeni bir kuyruk eklenir.
		{`^(core|skymail)\.[a-z]+$`, `^(core|skymail|skynotify|forms)\.[a-z]+$`, true},
		{`^(core|skymail)\.[a-z]+\.retry\.[0-9]+[smh]$`, `^(core|skymail|forms)\.[a-z]+\.retry\.[0-9]+[smh]$`, true},
		{`^core\.(forms|keycloak)$`, `^core\.(forms|keycloak|erasure)$`, true},
		{`^skymail\.events$`, `^(skymail\.events|skymail-exchange\.retry)$`, true},
		{`^$`, `^forms\.core$`, true},
		{`^core\.`, `.*`, true},
		{`^core\.forms$`, `^core\.[a-z]+$`, true},
		{`\.dlq$`, `\.(dlq|olu)$`, true},
		{`^(a|b)$`, `^(b|a)$`, true},

		// Daralma: bugün hiçbir nesneyi etkilemese de.
		{`^(core|skymail|forms)\.[a-z]+$`, `^(core|skymail)\.[a-z]+$`, false},
		{`^[a-z]+\.events$`, `^(core|forms|keycloak|skymail|skynotify)\.events$`, false},
		{`\.dlq$`, `^core\.[a-z]+\.dlq$`, false},
		{`^core\.`, `^core\.$`, false},
		{`.*`, `^$`, false},
		{`^forms\.core$`, `^$`, false},
		{`^forms\.core$`, `^forms\.retry$`, false},
		{`^core\.forms`, `^core\.forms$`, false},
		{`core`, `^core`, false},
		// Kaçışsız nokta her karakteri eşler.
		{`^core.forms$`, `^core\.forms$`, false},
		{`^core\.forms$`, `^core.forms$`, true},
	} {
		if g, err := genisler(d.eski, d.yeni); err != nil || g != d.olmali {
			t.Errorf("genisler(%q, %q) = %v, %v; %v olmalı", d.eski, d.yeni, g, err, d.olmali)
		}
	}
}

func TestGenislerKarsilastiramazsaHata(t *testing.T) {
	for _, d := range [][2]string{{`(`, `.*`}, {`.*`, `(`}, {`\bcore\b`, `.*`}, {`(?m)^core$`, `.*`}, {`^a{2}$`, `.*`}, {`.*`, `^(?:core)`}} {
		if _, err := genisler(d[0], d[1]); err == nil {
			t.Errorf("genisler(%q, %q) hata vermeli", d[0], d[1])
		}
	}
}

// Rastgele küçük desenlerde sonuç, kısa adların hepsini tek tek deneyen karşılaştırmayla çelişmez.
func TestGenislerRastgele(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	var desen func(derinlik int) string
	desen = func(derinlik int) string {
		if derinlik == 0 {
			return []string{"a", "b", ".", "[ab]", `\.`}[r.IntN(5)]
		}
		x, y := desen(derinlik-1), desen(derinlik-1)
		return []string{x + y, "(" + x + "|" + y + ")", "(" + x + ")*", "(" + x + ")?" + y, x}[r.IntN(5)]
	}
	cit := func(s string) string {
		return []string{"", "^"}[r.IntN(2)] + "(" + s + ")" + []string{"", "$"}[r.IntN(2)]
	}
	adlar := []string{""}
	for i := 0; i < len(adlar) && len(adlar[i]) < 5; i++ {
		for _, k := range []string{"a", "b", "c", "."} {
			adlar = append(adlar, adlar[i]+k)
		}
	}
	adlar = adlar[1:] // boş ad yoktur
	evet, hayir := 0, 0
	for range 1500 {
		eski, yeni := cit(desen(2)), cit(desen(2))
		if r.IntN(3) == 0 {
			yeni = strings.Replace(eski, "a", "(a|b)", 1)
		}
		g, err := genisler(eski, yeni)
		if err != nil {
			t.Fatalf("genisler(%q, %q): %v", eski, yeni, err)
		}
		re, rn := regexp.MustCompile(eski), regexp.MustCompile(yeni)
		karsi := ""
		var_ := false
		for _, ad := range adlar {
			if re.MatchString(ad) && !rn.MatchString(ad) {
				karsi, var_ = ad, true
				break
			}
		}
		if g == var_ {
			t.Fatalf("genisler(%q, %q) = %v; örnek ad %q (bulundu: %v)", eski, yeni, g, karsi, var_)
		}
		if g {
			evet++
		} else {
			hayir++
		}
	}
	if evet < 100 || hayir < 100 {
		t.Fatalf("deneme dengesiz: %d genişleyen, %d genişlemeyen", evet, hayir)
	}
}
