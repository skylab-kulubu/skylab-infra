// Package denetim, ansible/ dizininin güvenlik kurallarını denetler. PR'da CI koşar; ajan da bir commit'i sunucuda
// Ansible'a vermeden önce aynı paketi koşacak.
//
// Neden: Ansible sunucuda root olarak koşar. Dili dosya okuyabilir, komut çalıştırabilir, başka adrese gidebilir ve
// her yere yazabilir. Sunucu dosyalarını yerleştirmek için bunların hiçbiri gerekmez. Bu yüzden izin listesi vardır:
// burada yazmayan modül, anahtar, dosya ve yazma yeri reddedilir. Ayrıca depo herkese açıktır; adres, e-posta ve
// sunucunun iç yolları dosyalara yazılamaz.
package denetim

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Bulgu bir kural ihlalidir. Dosya deponun köküne göre yoldur.
type Bulgu struct {
	Dosya string
	Satir int
	Kural string
	Ileti string
}

func (b Bulgu) String() string {
	return fmt.Sprintf("%q:%d: [%s] %q", b.Dosya, b.Satir, b.Kural, b.Ileti)
}

// Kurallar.
const (
	KuralDosya   = "dosya"   // izinsiz dosya, yer ya da sembolik bağlantı
	KuralYaml    = "yaml"    // çözülemeyen ya da iki yoruma açık YAML
	KuralAyar    = "ayar"    // ansible.cfg ya da envanter beklenenden farklı
	KuralAnahtar = "anahtar" // oyunda, görevde ya da modülde izinsiz anahtar
	KuralModul   = "modul"   // izinsiz modül
	KuralYol     = "yol"     // izinsiz yazma ya da okuma yeri
	KuralJinja   = "jinja"   // dosya okuyan ya da komut koşan ifade
	KuralGizli   = "gizli"   // depo dışı değer kullanan görevde no_log yok
	KuralBirim   = "birim"   // systemd birim dosyasında izinsiz yönerge ya da komut
	KuralBolum   = "bolum"   // Traefik dosyasında boş kalabilecek bölüm
	KuralDeger   = "deger"   // herkese açık depoya yazılmayacak değer (adres, e-posta, iç yol)
)

const (
	dizin = "ansible"
	// depoDisi, depo dışı değerlerin yüklendiği tek değişkendir.
	depoDisi      = "depo_disi"
	depoDisiDosya = "/etc/skylab-infra/ansible/depo-disi.yml"
	enBuyukDosya  = 256 << 10
)

// izinliDosyalar ansible/ altında bulunabilecek dosyalardır. host_vars, eklenti ve modül dizinleri yoktur.
var izinliDosyalar = regexp.MustCompile(`^(README\.md|ansible\.cfg|\.ansible-lint|\.yamllint|koleksiyonlar\.liste` +
	`|(lint/)?gereksinimler\.(in|txt)|sunucu\.yml|envanter/sunucu\.yml|envanter/group_vars/all/[a-z0-9_]+\.yml` +
	`|roller/[a-z0-9_]+/(defaults|tasks|handlers)/main\.yml|roller/[a-z0-9_]+/templates/[a-z0-9@._-]+\.j2` +
	`|deneme/[a-z0-9._-]+|denetim/([a-z]+/)?[a-z_]+\.go)$`)

// ansibleCfg ansible.cfg'nin [defaults] bölümünün tamamıdır; başka anahtar ya da değer kabul edilmez.
var ansibleCfg = map[string]string{
	"inventory": "envanter/sunucu.yml", "roles_path": "roller", "stdout_callback": "ansible.posix.json",
	"interpreter_python": "/usr/bin/python3", "gathering": "explicit", "retry_files_enabled": "False", "nocows": "True",
}

// moduller izinli modüller ve bağımsız değişkenleridir. command, shell, raw, script, get_url gibi modüller yoktur.
var moduller = map[string][]string{
	"ansible.builtin.assert":          {"that", "fail_msg", "quiet"},
	"ansible.builtin.find":            {"paths", "patterns"},
	"ansible.builtin.include_vars":    {"file", "name"},
	"ansible.builtin.slurp":           {"src"},
	"ansible.builtin.stat":            {"path", "checksum_algorithm"},
	"ansible.builtin.systemd_service": {"name", "enabled", "state", "daemon_reload"},
	"ansible.builtin.template":        {"src", "dest", "owner", "group", "mode"},
}

// yazmaOnekleri rollerin dosya koyabileceği yerlerdir. Görevdeki yol bu öneklerden biriyle, düz metin olarak başlar.
var yazmaOnekleri = []string{"/etc/dokploy/traefik/dynamic/", birimOneki}

// okumaOnekleri salt okunan yerlerdir (yazma yerlerine ek olarak).
var okumaOnekleri = []string{"/etc/skylab-infra/ansible", "/usr/local/sbin/skylab-"}

// birimOneki yönetilen systemd birimlerinin yeridir. Birim dosyası root olarak komut koşturabildiği için içeriği de
// izin listesiyle denetlenir (birim).
const birimOneki = "/etc/systemd/system/skylab-"

// birimAnahtarlari birim dosyalarında kullanılabilen yönergelerdir. Ortam değişkeni, kullanıcı ve dosya yolu alan
// yönergeler yoktur.
var birimAnahtarlari = []string{"Description", "After", "Wants", "Type", "UMask", "Nice", "TimeoutStartSec",
	"CPUSchedulingPolicy", "IOSchedulingClass", "IOSchedulingPriority", "CPUQuota", "MemoryHigh", "MemoryMax", "OOMPolicy",
	"NoNewPrivileges", "PrivateTmp", "ProtectSystem", "SuccessExitStatus", "ExecStart", "ExecStopPost", "OnCalendar",
	"AccuracySec", "Persistent", "WantedBy"}

// listelenenDizinler dosya adları listelenebilen dizinlerdir.
var listelenenDizinler = []string{"/etc/dokploy/traefik/dynamic"}

var (
	oyunAnahtarlari  = []string{"name", "hosts", "gather_facts", "roles"}
	gorevAnahtarlari = []string{"name", "when", "loop", "loop_control", "register", "no_log", "vars", "notify", "listen"}
	ifadeAnahtarlari = []string{"when", "that"}
	reIfade          = regexp.MustCompile(`\{\{|\{%|\{#`)
	reYasakAd        = regexp.MustCompile(`(^|[^A-Za-z0-9_])(lookup|query|q|vars|varnames|hostvars|self|include|import|extends|fileglob|expanduser|expandvars|realpath|unvault|vault|\{%[-+]?\s*from)([^A-Za-z0-9_]|$)`)
	reYolDegiskeni   = regexp.MustCompile(`\{\{ [a-z_][a-z0-9_.]* \| basename \}\}`)
	reDepoDisi       = regexp.MustCompile(`(^|[^A-Za-z0-9_])` + depoDisi + `([^A-Za-z0-9_]|$)`)
	// Üyelik sorusu ("x in depo_disi") değer taşımaz; no_log gerektirmez.
	reUyelik = regexp.MustCompile(`(^|\s)in ` + depoDisi + `(\s|$)`)

	reBolum      = regexp.MustCompile(`^(\s*)["']?(http|tcp|udp|routers|services|middlewares|serversTransports)["']?\s*:\s*([^\s#].*)?(#.*)?$`)
	reAltAnahtar = regexp.MustCompile(`^(\s*)[A-Za-z0-9_-]+:(\s|$)`)

	reIPv4   = regexp.MustCompile(`(^|[^0-9.])([0-9]{1,3}(\\?\.[0-9]{1,3}){3})`)
	reIPv6   = regexp.MustCompile(`(?i)(^|[^0-9a-z:])([0-9a-f]{0,4}(:[0-9a-f]{0,4}){2,7})`)
	reEposta = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`)
	reHTTP   = regexp.MustCompile("http://([^\\s/:\"'`,;)]*)")
	reYol    = regexp.MustCompile(`(^|[^A-Za-z0-9_.:/@}-])(/(bin|boot|data|dev|etc|home|lib|mnt|opt|proc|root|run|sbin|srv|sys|tmp|usr|var)(/[^\s"'` + "`" + `,;)\]}]*)?)`)
	// izinliYollar herkese açık dosyalarda adı geçebilecek sunucu yollarıdır.
	izinliYollar = regexp.MustCompile(`^(/etc/dokploy/traefik/dynamic(/.*)?|/etc/skylab-infra/ansible(/.*)?|/usr/bin/python3` +
		`|/etc/systemd/system/skylab-.*|/usr/local/sbin/skylab-.*)$`)

	reBirimBolumu = regexp.MustCompile(`^\[(Unit|Service|Timer|Install)\]$`)
	reKomut       = regexp.MustCompile(`^/usr/local/sbin/skylab-[a-z0-9-]+( (--)?[a-z]+)?$`)
	reBirimSonu   = regexp.MustCompile(`\.(service|timer)$`)
)

type denetci struct {
	depo     string
	bulgular []Bulgu
}

func (d *denetci) ekle(dosya string, satir int, kural, ileti string, arg ...any) {
	d.bulgular = append(d.bulgular, Bulgu{dosya, satir, kural, fmt.Sprintf(ileti, arg...)})
}

// Denetle depo kökündeki ansible/ dizinini denetler. Hata yalnız dosya sistemi okunamadığında döner.
func Denetle(depo string) ([]Bulgu, error) {
	d := &denetci{depo: depo}
	kok := filepath.Join(depo, dizin)
	err := filepath.WalkDir(kok, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			return nil
		}
		goreli, _ := filepath.Rel(kok, p)
		goreli = filepath.ToSlash(goreli)
		ad := dizin + "/" + goreli
		b, err := e.Info()
		if err != nil {
			return err
		}
		switch {
		case !e.Type().IsRegular():
			d.ekle(ad, 0, KuralDosya, "düz dosya değil")
			return nil
		case !izinliDosyalar.MatchString(goreli):
			d.ekle(ad, 0, KuralDosya, "bu dosya ansible/ altında olamaz")
			return nil
		case b.Size() > enBuyukDosya:
			d.ekle(ad, 0, KuralDosya, "dosya çok büyük")
			return nil
		case strings.HasPrefix(goreli, "denetim/"):
			return nil // Go kodu; kuralların kendi örnekleri orada
		}
		icerik, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		d.dosya(ad, goreli, icerik)
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(d.bulgular, func(a, b Bulgu) int {
		if c := strings.Compare(a.Dosya, b.Dosya); c != 0 {
			return c
		}
		if a.Satir != b.Satir {
			return a.Satir - b.Satir
		}
		return strings.Compare(a.Ileti, b.Ileti)
	})
	return d.bulgular, nil
}

func (d *denetci) dosya(ad, goreli string, icerik []byte) {
	d.acikDegerler(ad, icerik)
	switch {
	case goreli == "ansible.cfg":
		d.cfg(ad, icerik)
	case strings.HasPrefix(goreli, "deneme/"):
		// Yalnız CI'ın deneme kabında kullanılır; sunucuda okunmaz.
	case strings.HasSuffix(goreli, ".j2"):
		if bytes.HasPrefix(icerik, []byte("#jinja2:")) {
			d.ekle(ad, 1, KuralJinja, "#jinja2: başlığı ayraçları değiştirir")
		}
		d.jinja(ad, 1, string(icerik), true)
		if strings.HasPrefix(goreli, "roller/traefik/") {
			d.bosBolum(ad, string(icerik))
		}
		if reBirimSonu.MatchString(strings.TrimSuffix(goreli, ".j2")) {
			d.birim(ad, string(icerik))
		}
	case strings.HasSuffix(goreli, ".yml"):
		n := d.yaml(ad, icerik)
		if n == nil {
			return
		}
		switch {
		case goreli == "sunucu.yml":
			d.oyunlar(ad, n)
		case goreli == "envanter/sunucu.yml":
			d.envanter(ad, n)
		case strings.Contains(goreli, "/tasks/"), strings.Contains(goreli, "/handlers/"):
			d.gorevler(ad, goreli, n)
		default:
			d.degiskenler(ad, n)
		}
	}
}

// acikDegerler herkese açık depoya yazılmayacak değerleri arar. Adres ve e-posta için yalnız belge örnekleri, IP için
// ayrıca döngü adresi serbesttir; özel ağ adresi de sunucunun düzenini anlattığı için yasaktır.
func (d *denetci) acikDegerler(ad string, icerik []byte) {
	if strings.HasSuffix(ad, "gereksinimler.txt") {
		return
	}
	for i, satir := range strings.Split(string(icerik), "\n") {
		for _, m := range reIPv4.FindAllStringSubmatch(satir, -1) {
			if a, err := netip.ParseAddr(strings.ReplaceAll(m[2], `\`, "")); err == nil && !ornekAdres(a) {
				d.ekle(ad, i+1, KuralDeger, "IP adresi")
			}
		}
		for _, m := range reIPv6.FindAllStringSubmatch(satir, -1) {
			if a, err := netip.ParseAddr(m[2]); err == nil && !ornekAdres(a) {
				d.ekle(ad, i+1, KuralDeger, "IP adresi")
			}
		}
		for _, m := range reEposta.FindAllString(satir, -1) {
			if !strings.HasSuffix(m, "@example.com") && !strings.HasSuffix(m, ".example") {
				d.ekle(ad, i+1, KuralDeger, "e-posta adresi")
			}
		}
		for _, m := range reHTTP.FindAllStringSubmatch(satir, -1) {
			if h := strings.ReplaceAll(m[1], `\`, ""); h != "localhost" && h != "127.0.0.1" && h != "(localhost|127.0.0.1" {
				d.ekle(ad, i+1, KuralDeger, "iç adres (http://)")
			}
		}
		for _, m := range reYol.FindAllStringSubmatch(satir, -1) {
			if y := strings.TrimRight(m[2], ".:"); !izinliYollar.MatchString(y) {
				d.ekle(ad, i+1, KuralDeger, "izin listesinde olmayan sunucu yolu")
			}
		}
	}
}

var ornekAglar = []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("2001:db8::/32")}

func ornekAdres(a netip.Addr) bool {
	return a.IsLoopback() || slices.ContainsFunc(ornekAglar, func(p netip.Prefix) bool { return p.Contains(a) })
}

func (d *denetci) cfg(ad string, icerik []byte) {
	gorulen := map[string]bool{}
	for i, satir := range strings.Split(string(icerik), "\n") {
		s := strings.TrimSpace(satir)
		if s == "" || strings.HasPrefix(s, "#") || s == "[defaults]" {
			continue
		}
		k, v, _ := strings.Cut(satir, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if beklenen, var_ := ansibleCfg[k]; !var_ || v != beklenen || gorulen[k] {
			d.ekle(ad, i+1, KuralAyar, "beklenmeyen satır: %s", k)
		}
		gorulen[k] = true
	}
	if len(gorulen) != len(ansibleCfg) {
		d.ekle(ad, 0, KuralAyar, "eksik ayar")
	}
}

// yaml belgeyi çözer. Ansible başka bir çözücü kullandığı için iki yoruma açık yazım (bağlantı, etiket, tekrar eden
// anahtar, birden çok belge) reddedilir.
func (d *denetci) yaml(ad string, icerik []byte) *yaml.Node {
	coz := yaml.NewDecoder(bytes.NewReader(icerik))
	var belge, ikinci yaml.Node
	if err := coz.Decode(&belge); err != nil {
		d.ekle(ad, 0, KuralYaml, "çözülemedi: %v", err)
		return nil
	}
	if err := coz.Decode(&ikinci); !errors.Is(err, io.EOF) {
		d.ekle(ad, 0, KuralYaml, "tek belge olmalı")
		return nil
	}
	once := len(d.bulgular)
	d.dugum(ad, belge.Content[0])
	if len(d.bulgular) > once {
		return nil
	}
	return belge.Content[0]
}

func (d *denetci) dugum(ad string, n *yaml.Node) {
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		d.ekle(ad, n.Line, KuralYaml, "YAML bağlantısı (& ya da *) yok")
		return
	}
	if n.Style&yaml.TaggedStyle != 0 || !slices.Contains([]string{"!!map", "!!seq", "!!str", "!!int", "!!bool", "!!null"}, n.ShortTag()) {
		d.ekle(ad, n.Line, KuralYaml, "izinsiz tür ya da etiket")
	}
	if n.Kind == yaml.MappingNode {
		gorulen := map[string]bool{}
		for i := 0; i < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.ShortTag() != "!!str" || gorulen[k.Value] {
				d.ekle(ad, k.Line, KuralYaml, "anahtar metin değil ya da iki kez yazılmış")
			}
			gorulen[k.Value] = true
		}
	}
	for _, c := range n.Content {
		d.dugum(ad, c)
	}
}

// eslem bir YAML eşlemesinin anahtarları ve değerleridir.
func eslem(n *yaml.Node) map[string]*yaml.Node {
	m := map[string]*yaml.Node{}
	if n != nil && n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			m[n.Content[i].Value] = n.Content[i+1]
		}
	}
	return m
}

func metin(n *yaml.Node) string {
	if n == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	return n.Value
}

func (d *denetci) envanter(ad string, n *yaml.Node) {
	var v map[string]any
	beklenen := map[string]any{"all": map[string]any{"hosts": map[string]any{"sunucu": map[string]any{"ansible_connection": "local"}}}}
	if err := n.Decode(&v); err != nil || fmt.Sprint(v) != fmt.Sprint(beklenen) {
		d.ekle(ad, n.Line, KuralAyar, "envanterde yalnız yerel bağlantılı sunucu olur")
	}
}

func (d *denetci) oyunlar(ad string, n *yaml.Node) {
	if n.Kind != yaml.SequenceNode {
		d.ekle(ad, n.Line, KuralYaml, "liste olmalı")
	}
	for _, oyun := range n.Content {
		m := eslem(oyun)
		for k, v := range m {
			if !slices.Contains(oyunAnahtarlari, k) {
				d.ekle(ad, v.Line, KuralAnahtar, "oyunda izinsiz anahtar: %s", k)
			}
		}
		if metin(m["hosts"]) != "sunucu" || metin(m["gather_facts"]) != "false" || m["roles"] == nil {
			d.ekle(ad, oyun.Line, KuralAyar, "hosts: sunucu, gather_facts: false ve roles gerekli")
			continue
		}
		for _, r := range m["roles"].Content {
			if rm := eslem(r); len(rm) != 1 || !regexp.MustCompile(`^[a-z0-9_]+$`).MatchString(metin(rm["role"])) {
				d.ekle(ad, r.Line, KuralAnahtar, "rol yalnız \"role: <ad>\" biçiminde yazılır")
			}
		}
	}
}

// degiskenler group_vars ve defaults dosyalarıdır.
func (d *denetci) degiskenler(ad string, n *yaml.Node) {
	if n.Kind != yaml.MappingNode {
		d.ekle(ad, n.Line, KuralYaml, "eşleme olmalı")
	}
	d.degiskenAdlari(ad, n)
	if d.metinler(ad, n, false) {
		d.ekle(ad, n.Line, KuralGizli, "%s yalnız görevde ve şablonda kullanılır", depoDisi)
	}
}

func (d *denetci) degiskenAdlari(ad string, n *yaml.Node) {
	for k, v := range eslem(n) {
		if strings.HasPrefix(k, "ansible_") || k == depoDisi {
			d.ekle(ad, v.Line, KuralAnahtar, "bu değişken burada tanımlanamaz: %s", k)
		}
	}
}

func (d *denetci) gorevler(ad, goreli string, n *yaml.Node) {
	if n.Kind != yaml.SequenceNode {
		d.ekle(ad, n.Line, KuralYaml, "liste olmalı")
	}
	for _, g := range n.Content {
		m := eslem(g)
		modul := ""
		for k, v := range m {
			switch {
			case slices.Contains(gorevAnahtarlari, k):
			case moduller[k] != nil && modul == "":
				modul = k
			case strings.Contains(k, "."):
				d.ekle(ad, v.Line, KuralModul, "izinsiz modül: %s", k)
			default:
				d.ekle(ad, v.Line, KuralAnahtar, "görevde izinsiz anahtar: %s", k)
			}
		}
		if modul == "" {
			d.ekle(ad, g.Line, KuralModul, "görevin izinli bir modülü yok")
			continue
		}
		if ad_ := metin(m["name"]); ad_ == "" || reIfade.MatchString(ad_) {
			d.ekle(ad, g.Line, KuralAnahtar, "görevin düz metin bir adı olmalı")
		}
		d.degiskenAdlari(ad, m["vars"])
		gizli := d.metinler(ad, g, false)
		arg := eslem(m[modul])
		if len(arg) == 0 {
			d.ekle(ad, g.Line, KuralAnahtar, "modülün bağımsız değişkenleri eşleme olmalı")
		}
		for k, v := range arg {
			if !slices.Contains(moduller[modul], k) {
				d.ekle(ad, v.Line, KuralAnahtar, "%s için izinsiz bağımsız değişken: %s", modul, k)
			}
		}
		switch modul {
		case "ansible.builtin.include_vars":
			if metin(arg["file"]) != depoDisiDosya || metin(arg["name"]) != depoDisi {
				d.ekle(ad, g.Line, KuralYol, "yalnız %s, %s adıyla yüklenir", depoDisiDosya, depoDisi)
			}
			gizli = true
		case "ansible.builtin.template":
			d.yol(ad, arg["dest"], g.Line, yazmaOnekleri)
			// Birim yerine yazılan dosya birim denetiminden geçmiş olmalı: hedefin sonu şablonun sonuyla aynıdır.
			if y := metin(arg["dest"]); strings.HasPrefix(y, birimOneki) {
				if son := reBirimSonu.FindString(y); son == "" || !strings.HasSuffix(metin(arg["src"]), son+".j2") {
					d.ekle(ad, g.Line, KuralBirim, "birim dosyası .service.j2 ya da .timer.j2 şablonundan gelmeli")
				}
			}
			gizli = d.sablon(ad, goreli, arg["src"], g.Line) || gizli
		case "ansible.builtin.stat":
			d.yol(ad, arg["path"], g.Line, slices.Concat(yazmaOnekleri, okumaOnekleri))
		case "ansible.builtin.systemd_service":
			ad_ := reYolDegiskeni.ReplaceAllString(metin(arg["name"]), "x")
			if !regexp.MustCompile(`^skylab-[a-z0-9-]+\.timer$`).MatchString(ad_) || metin(arg["enabled"]) != "true" ||
				metin(arg["state"]) != "started" {
				d.ekle(ad, g.Line, KuralBirim, "yalnız skylab zamanlayıcısı açılır (enabled: true, state: started)")
			}
		case "ansible.builtin.find":
			if !slices.Contains(listelenenDizinler, metin(arg["paths"])) {
				d.ekle(ad, g.Line, KuralYol, "bu dizin listelenemez")
			}
		case "ansible.builtin.slurp":
			// Sunucudaki dosyanın içeriği görev çıktısına girmesin; sonucu yalnız koşullarda kullanmak için saklanabilir.
			d.yol(ad, arg["src"], g.Line, yazmaOnekleri)
			if metin(m["no_log"]) != "true" {
				d.ekle(ad, g.Line, KuralGizli, "dosya okuyan görevde no_log: true gerekli")
			}
		}
		if gizli {
			if v := m["no_log"]; v == nil || v.ShortTag() != "!!bool" || v.Value != "true" {
				d.ekle(ad, g.Line, KuralGizli, "depo dışı değer kullanan görevde no_log: true gerekli")
			}
			if m["register"] != nil {
				d.ekle(ad, g.Line, KuralGizli, "depo dışı değer kullanan görevin sonucu saklanamaz")
			}
		}
	}
}

// yol görevdeki yolun izinli bir önekle, düz metin olarak başladığını ve üst dizine çıkmadığını denetler. Yolda değişken
// yalnız "{{ ad | basename }}" biçiminde olur; basename dizin ayracını attığı için değer başka dizine götüremez.
func (d *denetci) yol(ad string, n *yaml.Node, satir int, onekler []string) {
	y := reYolDegiskeni.ReplaceAllString(metin(n), "x")
	if strings.Contains(y, "..") || reIfade.MatchString(y) || !slices.ContainsFunc(onekler, func(o string) bool { return strings.HasPrefix(y, o) }) {
		d.ekle(ad, satir, KuralYol, "izinli yerlerin dışında ya da basename'siz değişkenli yol")
	}
}

// sablon şablonun rolün kendi templates/ dizininde olduğunu denetler ve depo dışı değer kullanıp kullanmadığını söyler.
// Adında değişken varsa hangi şablonun seçileceği bilinmez; rolün bütün şablonlarına bakılır.
func (d *denetci) sablon(ad, goreli string, n *yaml.Node, satir int) bool {
	src := metin(n)
	rol := strings.Join(strings.Split(goreli, "/")[:2], "/")
	desen := reYolDegiskeni.ReplaceAllString(src, "*")
	dosyalar, _ := filepath.Glob(filepath.Join(d.depo, dizin, filepath.FromSlash(rol), "templates", filepath.Base(desen)))
	if len(dosyalar) == 0 || desen != filepath.Base(desen) || reIfade.MatchString(desen) {
		d.ekle(ad, satir, KuralYol, "şablon rolün templates/ dizininde, düz adıyla yazılmalı")
		return true
	}
	return slices.ContainsFunc(dosyalar, func(p string) bool {
		b, err := os.ReadFile(p)
		return err != nil || reDepoDisi.Match(b)
	})
}

// birim systemd birim dosyasını denetler: şablon ifadesi yoktur, yönergeler izin listesindedir ve çalıştırılan komut
// yalnız sunucudaki bir skylab betiğidir.
func (d *denetci) birim(ad, icerik string) {
	if reIfade.MatchString(icerik) {
		d.ekle(ad, 0, KuralBirim, "birim dosyasında şablon ifadesi olmaz")
	}
	for i, l := range strings.Split(icerik, "\n") {
		if l == "" || strings.HasPrefix(l, "#") || reBirimBolumu.MatchString(l) {
			continue
		}
		k, v, _ := strings.Cut(l, "=")
		switch {
		case !slices.Contains(birimAnahtarlari, k) || strings.HasSuffix(v, `\`):
			d.ekle(ad, i+1, KuralBirim, "izinsiz satır: %s", k)
		case strings.HasPrefix(k, "Exec") && !reKomut.MatchString(v):
			d.ekle(ad, i+1, KuralBirim, "%s yalnız bir skylab betiğini çalıştırabilir", k)
		}
	}
}

// bosBolum Traefik şablonunda içi boş kalabilecek bölümü arar. Traefik, bir dosyada "routers: {}" gibi boş bir bölüm
// görünce bütün dinamik dosyaları birden bırakır. Bölümün altındaki ilk satır düz yazılmış, daha içeride bir anahtar
// olmalı; döngü ya da koşulla başlarsa içi boş çıkabilir.
func (d *denetci) bosBolum(ad, icerik string) {
	satirlar := strings.Split(icerik, "\n")
	for i, l := range satirlar {
		m := reBolum.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		dolu := false
		for _, s := range satirlar[i+1:] {
			if t := strings.TrimSpace(s); t == "" || strings.HasPrefix(t, "#") {
				continue
			}
			a := reAltAnahtar.FindStringSubmatch(s)
			dolu = m[3] == "" && a != nil && len(a[1]) > len(m[1])
			break
		}
		if !dolu {
			d.ekle(ad, i+1, KuralBolum, "%s bölümü boş kalabilir", m[2])
		}
	}
}

// metinler düğümün altındaki bütün metinlerde Jinja kurallarını denetler; depo dışı değer kullanılıyorsa doğru döner.
func (d *denetci) metinler(ad string, n *yaml.Node, ifade bool) bool {
	if n.Kind == yaml.ScalarNode {
		return d.jinja(ad, n.Line, n.Value, ifade)
	}
	gizli := false
	for i, c := range n.Content {
		alt := ifade
		if n.Kind == yaml.MappingNode && i%2 == 1 {
			alt = ifade || slices.Contains(ifadeAnahtarlari, n.Content[i-1].Value)
		}
		gizli = d.metinler(ad, c, alt) || gizli
	}
	return gizli
}

// jinja Jinja taşıyan metnin tamamına bakar (ifadenin sınırını ayırmaya çalışmaz: tırnak içindeki "}}" yanıltabilir).
func (d *denetci) jinja(ad string, satir int, s string, ifade bool) bool {
	if !ifade && !reIfade.MatchString(s) {
		return false
	}
	for i, l := range strings.Split(s, "\n") {
		if m := reYasakAd.FindStringSubmatch(l); m != nil {
			d.ekle(ad, satir+i, KuralJinja, "ifadede yasak ad: %s", m[2])
		}
	}
	return reDepoDisi.MatchString(reUyelik.ReplaceAllString(s, " "))
}
