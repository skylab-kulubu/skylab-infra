package denetim

import (
	"regexp"
	"slices"
	"strings"
)

// Jinja kuralları izin listesidir: burada yazmayan süzgeç, sınama, işlev ve deyim reddedilir. Dosya okuyan ya da komut
// koşan bir ifadeye ad vermenin çok yolu olduğu için (süzgeç adını metinden üretmek gibi) yasak listesi yetmez.
//
// Kurallar metnin tamamına uygulanır; ifadenin nerede bittiği aranmaz, çünkü tırnak içindeki "}}" yanıltabilir. Bu
// yüzden şablonların düz metninde de parantez ve boru kullanılmaz.
var (
	izinliSuzgecler = []string{"b64decode", "basename", "default", "first", "from_yaml", "join", "length", "map",
		"reject", "rejectattr", "select", "selectattr", "sort", "splitext", "trim"}
	izinliSinamalar = []string{"defined", "eq", "mapping", "match", "none", "search", "sequence", "string"}
	izinliDeyimler  = []string{"for", "endfor", "if", "elif", "else", "endif", "macro", "endmacro"}
	// islecler adından sonra "(" gelebilen sözcüklerdir; çağrı değildir.
	islecler = []string{"and", "or", "not", "in", "is", "if", "elif", "else"}
	// yasakAdlar çağrılmadan da (makroya verilerek gibi) kullanılamaz.
	yasakAdlar = []string{"lookup", "query", "q", "now", "vars", "varnames", "hostvars", "self", "environment"}
	// mapDisi süzgeçler map('ad') içinde kullanılamaz: from_yaml'ın girdisi orada görülmez, öbürleri ikinci bir ad alır.
	mapDisi = []string{"from_yaml", "map", "reject", "rejectattr", "select", "selectattr"}

	reIfade   = regexp.MustCompile(`\{\{|\{%|\{#`)
	reBaslik  = regexp.MustCompile(`(?i)#\s*jinja2`)
	reDeyim   = regexp.MustCompile(`\{%[-+]?\s*([^\s%-]*)`)
	reSuzgec  = regexp.MustCompile(`\|\s*([^\s(|,)\]}%]*)`)
	reSinama  = regexp.MustCompile(`\bis\s+(?:not\s+)?([^\s(,)\]}%|]*)`)
	reAd      = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)
	reCagri   = regexp.MustCompile(`([^\s]?)(\s*)\(`)
	reCozulen = regexp.MustCompile(`\|\s*b64decode\s*$`)
	reSonAd   = regexp.MustCompile(`(^|[^A-Za-z0-9_.])([A-Za-z_][A-Za-z0-9_]*)$`)
	// Adını bağımsız değişkenden alan süzgeçler: ad düz yazılmış ve listede olmalı.
	reAdla       = regexp.MustCompile(`(^|[^A-Za-z0-9_])(map|select|reject|selectattr|rejectattr)\s*\(`)
	reMapNitelik = regexp.MustCompile(`^\s*attribute\s*=\s*'[a-z_.]+'\s*\)`)
	reIlkAd      = regexp.MustCompile(`^\s*'([a-z0-9_]+)'\s*[,)]`)
	reNitelikAdi = regexp.MustCompile(`^\s*'[a-z_.]+'\s*(\)|,\s*'([a-z]+)'\s*[,)])`)

	reDepoDisi = regexp.MustCompile(`(^|[^A-Za-z0-9_])` + depoDisi + `([^A-Za-z0-9_]|$)`)
	// Üyelik sorusu ("x in depo_disi") değer taşımaz; no_log gerektirmez.
	reUyelik = regexp.MustCompile(`(^|\s)in ` + depoDisi + `(\s|$)`)
)

// jinja Jinja taşıyan metni denetler; depo dışı değer kullanılıyorsa doğru döner. ifade, metnin ayraçsız bir ifade
// (when, that) ya da şablon dosyası olduğunu söyler.
func (d *denetci) jinja(ad string, satir int, s string, ifade bool) bool {
	if !ifade && !reIfade.MatchString(s) {
		return false
	}
	bulgu := func(yer int, ileti string, arg ...any) {
		d.ekle(ad, satir+strings.Count(s[:yer], "\n"), KuralJinja, ileti, arg...)
	}
	for _, m := range reAd.FindAllStringIndex(s, -1) {
		if x := s[m[0]:m[1]]; slices.Contains(yasakAdlar, x) || strings.Contains(x, "__") {
			bulgu(m[0], "ifadede yasak ad: %s", x)
		}
	}
	for _, m := range reDeyim.FindAllStringSubmatchIndex(s, -1) {
		if x := s[m[2]:m[3]]; !slices.Contains(izinliDeyimler, x) {
			bulgu(m[0], "izinsiz deyim: %s", x)
		}
	}
	for _, m := range reSuzgec.FindAllStringSubmatchIndex(s, -1) {
		x := s[m[2]:m[3]]
		if !slices.Contains(izinliSuzgecler, x) {
			bulgu(m[0], "izinsiz süzgeç: %s", x)
		}
		// from_yaml depodaki bir metinden yeni bir şablon üretebilir ve Ansible onu çalıştırır. b64decode'un çıktısına
		// Ansible güvenmez; içindeki şablon metin olarak kalır.
		if x == "from_yaml" && !reCozulen.MatchString(s[:m[0]]) {
			bulgu(m[0], "from_yaml yalnız b64decode'un hemen ardından gelir")
		}
	}
	for _, m := range reSinama.FindAllStringSubmatchIndex(s, -1) {
		if x := s[m[2]:m[3]]; !slices.Contains(izinliSinamalar, x) {
			bulgu(m[0], "izinsiz sınama: %s", x)
		}
	}
	cagrilabilir := slices.Concat(izinliSuzgecler, izinliSinamalar, islecler)
	for _, m := range reCagri.FindAllStringSubmatchIndex(s, -1) {
		if m[2] == m[3] || strings.ContainsAny(s[m[2]:m[3]], "([{,+~=<>%*:-") {
			continue // gruplama ya da liste; çağrı değil
		}
		// Makroların adı "makro_" ile başlar; böylece bir işlevin adı makro diye geçemez.
		if x := reSonAd.FindStringSubmatch(s[:m[3]]); x == nil || !slices.Contains(cagrilabilir, x[2]) && !strings.HasPrefix(x[2], "makro_") {
			bulgu(m[0], "izinsiz çağrı")
		}
	}
	for _, m := range reAdla.FindAllStringSubmatchIndex(s, -1) {
		arg, uygun := s[m[1]:], false
		switch s[m[4]:m[5]] {
		case "map":
			x := reIlkAd.FindStringSubmatch(arg)
			uygun = reMapNitelik.MatchString(arg) || x != nil && slices.Contains(izinliSuzgecler, x[1]) && !slices.Contains(mapDisi, x[1])
		case "select", "reject":
			x := reIlkAd.FindStringSubmatch(arg)
			uygun = x != nil && slices.Contains(izinliSinamalar, x[1])
		default:
			x := reNitelikAdi.FindStringSubmatch(arg)
			uygun = x != nil && (x[2] == "" || slices.Contains(izinliSinamalar, x[2]))
		}
		if !uygun {
			bulgu(m[0], "süzgeç ya da sınama adı düz yazılmalı ve listede olmalı")
		}
	}
	return reDepoDisi.MatchString(reUyelik.ReplaceAllString(s, " "))
}
