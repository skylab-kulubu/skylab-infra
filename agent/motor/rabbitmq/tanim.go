// Package rabbitmq, RabbitMQ'nun topolojisini (exchange, kuyruk, bağ, policy) ve servis kullanıcılarının izinlerini depodaki
// tanımlardan (rabbitmq/) uygulayan ayar motorudur. Parola bilmez, kullanıcı açmaz, broker'ı kurmaz ve yeniden başlatmaz.
// Kuralların anlatımı: rabbitmq/README.md.
package rabbitmq

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

// Dizin tanımların depodaki yeridir.
const Dizin = "rabbitmq"

var tanimDosyalari = []string{"topology.json", "users.json"}

// Ortamlar broker'ı olan ortamlardır, uygulama sırasıyla.
var Ortamlar = []string{Sandbox, Production}

const (
	Sandbox    = "sandbox"
	Production = "production"
)

const (
	kuyrukTuru = "quorum"
	hicbiri    = "^$"
	// Bağların yönlendirme anahtarında ortama göre doldurulan tek yer tutucu.
	realmYeri = "{keycloak_realm}"
)

// ozellikler bir kuyruğun argümanları ya da bir policy'nin tanımıdır. Sayılar yazıldığı gibi tutulur.
type ozellikler map[string]any

func (o ozellikler) MarshalJSON() ([]byte, error) {
	if o == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(map[string]any(o))
}

func (o *ozellikler) UnmarshalJSON(b []byte) error {
	*o = nil
	if string(b) == "[]" { // RabbitMQ boş sözlüğü bazen boş liste yazar
		return nil
	}
	c := json.NewDecoder(bytes.NewReader(b))
	c.UseNumber()
	return c.Decode((*map[string]any)(o))
}

// Aşağıdaki türler RabbitMQ'nun tanım (definitions) biçimidir: dosyadan, broker'dan ve broker'a aynı alanlarla gider.
type exchange struct {
	Ad         string     `json:"name"`
	Vhost      string     `json:"vhost"`
	Tur        string     `json:"type"`
	Kalici     bool       `json:"durable"`
	OtoSil     bool       `json:"auto_delete"`
	Ic         bool       `json:"internal"`
	Argumanlar ozellikler `json:"arguments"`
}

type kuyruk struct {
	Ad         string     `json:"name"`
	Vhost      string     `json:"vhost"`
	Kalici     bool       `json:"durable"`
	OtoSil     bool       `json:"auto_delete"`
	Argumanlar ozellikler `json:"arguments"`
}

type bag struct {
	Kaynak     string     `json:"source"`
	Vhost      string     `json:"vhost"`
	Hedef      string     `json:"destination"`
	HedefTuru  string     `json:"destination_type"`
	Anahtar    string     `json:"routing_key"`
	Argumanlar ozellikler `json:"arguments"`
}

type policy struct {
	Vhost   string     `json:"vhost"`
	Ad      string     `json:"name"`
	Desen   string     `json:"pattern"`
	Neye    string     `json:"apply-to"`
	Oncelik int        `json:"priority"`
	Tanim   ozellikler `json:"definition"`
}

type izin struct {
	Kullanici string `json:"user"`
	Vhost     string `json:"vhost"`
	Ac        string `json:"configure"`
	Yaz       string `json:"write"`
	Oku       string `json:"read"`
}

type konuIzni struct {
	Kullanici string `json:"user"`
	Vhost     string `json:"vhost"`
	Exchange  string `json:"exchange"`
	Yaz       string `json:"write"`
	Oku       string `json:"read"`
}

type topoloji struct {
	Exchanges []exchange `json:"exchanges,omitempty"`
	Kuyruklar []kuyruk   `json:"queues,omitempty"`
	Baglar    []bag      `json:"bindings,omitempty"`
	Policyler []policy   `json:"policies,omitempty"`
}

// silinecek motorun silmesine izin verilen nesnelerdir. Burada adı geçmeyen hiçbir şey silinmez.
type silinecek struct {
	Baglar    []bag    `json:"bindings"`
	Kuyruklar []string `json:"queues"`
}

// servis bir servisin izinleridir. Broker'da iki giriş adı vardır (<ad>_a ve <ad>_b); ikisi de aynı izni alır.
type servis struct {
	Ad      string
	Izinler []izin
	Konular []konuIzni
}

func (s servis) girisler() [2]string { return [2]string{s.Ad + "_a", s.Ad + "_b"} }

// tanim bir ortamın istenen durumudur.
type tanim struct {
	Vhost     string
	Topoloji  topoloji
	Silinecek silinecek
	Servisler []servis
}

type topolojiDosyasi struct {
	Ortamlar map[string]struct {
		Realm string `json:"keycloak_realm"`
	} `json:"ortam_degiskenleri"`
	Vhostlar []struct {
		Ad    string `json:"name"`
		Bilgi struct {
			KuyrukTuru string `json:"default_queue_type"`
		} `json:"metadata"`
	} `json:"vhosts"`
	topoloji
	Silinecek silinecek `json:"silinecek"`
}

type kullaniciDosyasi struct {
	Vhost        string `json:"vhost"`
	Kullanicilar []struct {
		Ad       string   `json:"ad"`
		Ortamlar []string `json:"ortamlar"`
		Izin     struct {
			Yaz string `json:"write"`
			Oku string `json:"read"`
		} `json:"izin"`
		Konular []struct {
			Exchange string `json:"exchange"`
			Yaz      string `json:"write"`
			Oku      string `json:"read"`
		} `json:"konu_izinleri"`
	} `json:"kullanicilar"`
}

var (
	reNesne   = regexp.MustCompile(`^[a-z][a-z0-9-]*(\.[a-z0-9-]+)*$`)
	reAnahtar = regexp.MustCompile(`^[A-Za-z0-9_.*#-]*$`)
	reServis  = regexp.MustCompile(`^[a-z][a-z-]*$`)
	reRealm   = regexp.MustCompile(`^[a-z][a-z-]*$`)
	reOzellik = regexp.MustCompile(`^[a-z][a-z-]*$`)
)

// oku commit'in tanımlarını bu ortam için okur ve denetler. Bilinmeyen alan reddedilir: parola, adres ya da açıklama bu
// dosyalara giremez.
func oku(depo, ortam string) (tanim, error) {
	if !slices.Contains(Ortamlar, ortam) {
		return tanim{}, errors.New("bilinmeyen ortam")
	}
	var td topolojiDosyasi
	var kd kullaniciDosyasi
	if err := dosyaOku(filepath.Join(depo, Dizin, "topology.json"), &td); err != nil {
		return tanim{}, err
	}
	if err := dosyaOku(filepath.Join(depo, Dizin, "users.json"), &kd); err != nil {
		return tanim{}, err
	}
	d := &denetci{}
	t := tanim{Topoloji: td.topoloji, Silinecek: td.Silinecek}
	if d.kosul(len(td.Vhostlar) == 1, "tam bir vhost olmalı") {
		t.Vhost = td.Vhostlar[0].Ad
		d.kosul(reNesne.MatchString(t.Vhost), "vhost adı geçersiz")
		d.kosul(td.Vhostlar[0].Bilgi.KuyrukTuru == kuyrukTuru, "vhost'un varsayılan kuyruk türü quorum olmalı")
	}
	d.kosul(kd.Vhost == t.Vhost, "iki dosyanın vhost'u aynı olmalı")
	d.kosul(len(td.Ortamlar) == len(Ortamlar), "ortam_degiskenleri tam olarak sandbox ve production taşımalı")
	for _, o := range Ortamlar {
		d.kosul(reRealm.MatchString(td.Ortamlar[o].Realm), "%s ortamının keycloak_realm değeri yok ya da geçersiz", o)
	}
	for _, l := range [][]bag{t.Topoloji.Baglar, t.Silinecek.Baglar} {
		for i := range l {
			l[i].Anahtar = strings.ReplaceAll(l[i].Anahtar, realmYeri, td.Ortamlar[ortam].Realm)
		}
	}
	d.topoloji(t)
	d.silinecek(t)
	t.Servisler = d.servisler(kd, t, ortam)
	return t, d.sonuc()
}

func dosyaOku(yol string, v any) error {
	b, err := os.ReadFile(yol)
	if err != nil {
		return fmt.Errorf("%s okunamadı", filepath.Base(yol))
	}
	c := json.NewDecoder(bytes.NewReader(b))
	c.DisallowUnknownFields()
	if err := c.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(yol), err)
	}
	if _, err := c.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s: JSON'dan sonra fazladan içerik var", filepath.Base(yol))
	}
	return nil
}

// denetci bulguları biriktirir; hepsi bir arada döner.
type denetci struct{ bulgular []error }

func (d *denetci) kosul(tamam bool, ileti string, x ...any) bool {
	if !tamam {
		d.bulgular = append(d.bulgular, fmt.Errorf(ileti, x...))
	}
	return tamam
}

func (d *denetci) sonuc() error {
	if len(d.bulgular) == 0 {
		return nil
	}
	return fmt.Errorf("RabbitMQ tanımları kurallara uymuyor: %w", errors.Join(d.bulgular...))
}

func (d *denetci) ad(tur, ad string, gorulen map[string]bool) {
	d.kosul(reNesne.MatchString(ad), "%s adı geçersiz: %q", tur, ad)
	d.kosul(!gorulen[ad], "%s iki kez yazılmış: %s", tur, ad)
	gorulen[ad] = true
}

func (d *denetci) ozellikler(nerede string, o ozellikler) {
	for k, v := range o {
		d.kosul(reOzellik.MatchString(k), "%s: özellik adı geçersiz: %q", nerede, k)
		switch x := v.(type) {
		case json.Number:
			_, err := x.Int64()
			d.kosul(err == nil, "%s: %s tamsayı olmalı", nerede, k)
		case string:
			d.kosul(reNesne.MatchString(x), "%s: %s değeri geçersiz", nerede, k)
		default:
			d.kosul(false, "%s: %s metin ya da sayı olmalı", nerede, k)
		}
	}
}

func (d *denetci) topoloji(t tanim) {
	exler, kuyruklar, policyler := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, x := range t.Topoloji.Exchanges {
		d.ad("exchange", x.Ad, exler)
		d.kosul(x.Vhost == t.Vhost, "exchange %s: vhost %s olmalı", x.Ad, t.Vhost)
		d.kosul(slices.Contains([]string{"direct", "fanout", "topic"}, x.Tur), "exchange %s: türü direct, fanout ya da topic olmalı", x.Ad)
		d.kosul(x.Kalici && !x.OtoSil && !x.Ic && len(x.Argumanlar) == 0, "exchange %s: kalıcı ve argümansız olmalı", x.Ad)
	}
	exVar := func(nerede string, o ozellikler, alanlar ...string) {
		for _, a := range alanlar {
			if ad, var_ := o[a].(string); var_ {
				d.kosul(exler[ad], "%s: %s olmayan bir exchange'i gösteriyor", nerede, a)
			}
		}
	}
	for _, q := range t.Topoloji.Kuyruklar {
		d.ad("kuyruk", q.Ad, kuyruklar)
		nerede := "kuyruk " + q.Ad
		d.kosul(q.Vhost == t.Vhost, "%s: vhost %s olmalı", nerede, t.Vhost)
		d.kosul(q.Kalici && !q.OtoSil && q.Argumanlar["x-queue-type"] == kuyrukTuru, "%s: kalıcı bir quorum kuyruk olmalı", nerede)
		d.ozellikler(nerede, q.Argumanlar)
		exVar(nerede, q.Argumanlar, "x-dead-letter-exchange")
	}
	gorulen := map[string]bool{}
	for _, b := range t.Topoloji.Baglar {
		d.bag(t, b)
		d.kosul(exler[b.Kaynak] && kuyruklar[b.Hedef], "bağın kaynağı ya da hedefi tanımlı değil: %s → %s", b.Kaynak, b.Hedef)
		d.kosul(!gorulen[anahtar(b)], "bağ iki kez yazılmış: %s → %s [%s]", b.Kaynak, b.Hedef, b.Anahtar)
		gorulen[anahtar(b)] = true
	}
	for _, p := range t.Topoloji.Policyler {
		d.ad("policy", p.Ad, policyler)
		nerede := "policy " + p.Ad
		d.kosul(p.Vhost == t.Vhost, "%s: vhost %s olmalı", nerede, t.Vhost)
		d.kosul(p.Neye == neyeExchange || p.Neye == neyeKuyruk, "%s: apply-to exchanges ya da queues olmalı", nerede)
		d.kosul(len(p.Tanim) > 0, "%s: tanımı boş", nerede)
		d.desen(nerede, p.Desen)
		d.ozellikler(nerede, p.Tanim)
		exVar(nerede, p.Tanim, "alternate-exchange", "dead-letter-exchange")
	}
	if len(d.bulgular) > 0 {
		return
	}
	for _, n := range t.Topoloji.nesneler() {
		_, err := etkin(t.Topoloji.Policyler, n)
		d.kosul(err == nil, "%s: aynı öncelikte iki policy uyuyor; hangisinin geçerli olduğu belirsiz", n.Ad)
	}
}

func (d *denetci) bag(t tanim, b bag) {
	d.kosul(b.Vhost == t.Vhost && b.HedefTuru == "queue" && len(b.Argumanlar) == 0,
		"bağ %s → %s: vhost %s içinde bir kuyruğa ve argümansız olmalı", b.Kaynak, b.Hedef, t.Vhost)
	d.kosul(reAnahtar.MatchString(b.Anahtar), "bağ %s → %s: yönlendirme anahtarı geçersiz", b.Kaynak, b.Hedef)
}

func (d *denetci) silinecek(t tanim) {
	for _, b := range t.Silinecek.Baglar {
		d.bag(t, b)
		d.kosul(reNesne.MatchString(b.Kaynak) && reNesne.MatchString(b.Hedef), "silinecek bağın kaynağı ya da hedefi geçersiz")
		d.kosul(!slices.ContainsFunc(t.Topoloji.Baglar, func(x bag) bool { return anahtar(x) == anahtar(b) }),
			"bağ hem tanımlı hem silinecek: %s → %s [%s]", b.Kaynak, b.Hedef, b.Anahtar)
		d.kosul(rapor.Temiz(bagSilme(b)) == nil, "silinecek bağ public plana sığmıyor, elle silinir: %s → %s [%s]", b.Kaynak, b.Hedef, b.Anahtar)
	}
	for _, ad := range t.Silinecek.Kuyruklar {
		d.kosul(reNesne.MatchString(ad), "silinecek kuyruğun adı geçersiz: %q", ad)
		d.kosul(!slices.ContainsFunc(t.Topoloji.Kuyruklar, func(q kuyruk) bool { return q.Ad == ad }), "kuyruk hem tanımlı hem silinecek: %s", ad)
		d.kosul(rapor.Temiz(kuyrukSilme(ad)) == nil, "silinecek kuyruk public plana sığmıyor, elle silinir: %s", ad)
	}
}

func (d *denetci) desen(nerede, desen string) {
	_, err := desenOku(desen)
	d.kosul(err == nil && desen != "", "%s: deseni boş ya da geçersiz", nerede)
}

func (d *denetci) servisler(kd kullaniciDosyasi, t tanim, ortam string) []servis {
	var l []servis
	gorulen := map[string]bool{}
	for _, k := range kd.Kullanicilar {
		d.kosul(reServis.MatchString(k.Ad), "kullanıcı adı geçersiz: %q", k.Ad)
		d.kosul(!gorulen[k.Ad], "kullanıcı iki kez yazılmış: %s", k.Ad)
		gorulen[k.Ad] = true
		nerede := "kullanıcı " + k.Ad
		d.kosul(len(k.Ortamlar) > 0, "%s: ortamlar boş", nerede)
		for _, o := range k.Ortamlar {
			d.kosul(slices.Contains(Ortamlar, o), "%s: bilinmeyen ortam %q", nerede, o)
		}
		d.desen(nerede+" write", k.Izin.Yaz)
		d.desen(nerede+" read", k.Izin.Oku)
		s := servis{Ad: k.Ad}
		konular := map[string]bool{}
		for _, x := range k.Konular {
			d.kosul(slices.ContainsFunc(t.Topoloji.Exchanges, func(e exchange) bool { return e.Ad == x.Exchange }),
				"%s: konu izninin exchange'i tanımlı değil: %q", nerede, x.Exchange)
			d.kosul(!konular[x.Exchange], "%s: aynı exchange için iki konu izni: %s", nerede, x.Exchange)
			konular[x.Exchange] = true
			d.desen(nerede+" konu izni", x.Yaz)
			d.desen(nerede+" konu izni", x.Oku)
		}
		for _, g := range s.girisler() {
			// Hiçbir servis broker'da nesne açamaz ya da silemez; dosyada bunun alanı da yoktur.
			s.Izinler = append(s.Izinler, izin{Kullanici: g, Vhost: t.Vhost, Ac: hicbiri, Yaz: k.Izin.Yaz, Oku: k.Izin.Oku})
			for _, x := range k.Konular {
				s.Konular = append(s.Konular, konuIzni{Kullanici: g, Vhost: t.Vhost, Exchange: x.Exchange, Yaz: x.Yaz, Oku: x.Oku})
			}
		}
		if slices.Contains(k.Ortamlar, ortam) {
			l = append(l, s)
		}
	}
	return l
}

// anahtar bir tanımın karşılaştırma ve sıralama anahtarıdır: bütün alanlarının sabit sıralı JSON'u.
func anahtar(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		// Türler yukarıda sabit; yalnız metin, sayı ve sözlük taşırlar.
		panic(err)
	}
	return string(b)
}

const (
	neyeExchange = "exchanges"
	neyeKuyruk   = "queues"
	neyeHepsi    = "all"
)

// nesne policy'nin uygulanabildiği bir exchange ya da kuyruktur.
type nesne struct{ Neye, Ad string }

func (t topoloji) nesneler() []nesne {
	var l []nesne
	for _, x := range t.Exchanges {
		l = append(l, nesne{neyeExchange, x.Ad})
	}
	for _, q := range t.Kuyruklar {
		l = append(l, nesne{neyeKuyruk, q.Ad})
	}
	return l
}

// etkin nesneye uygulanan policy'nin adını verir (yoksa boş). RabbitMQ uyanlardan önceliği en yüksek olanı uygular; en
// yüksek öncelikte iki policy varsa hangisini seçeceği belli değildir.
func etkin(policyler []policy, n nesne) (string, error) {
	ad, oncelik, esit := "", 0, false
	for _, p := range policyler {
		if p.Neye != n.Neye && p.Neye != neyeHepsi {
			continue
		}
		re, err := regexp.Compile(p.Desen)
		if err != nil {
			return "", err
		}
		if !re.MatchString(n.Ad) {
			continue
		}
		switch {
		case ad == "" || p.Oncelik > oncelik:
			ad, oncelik, esit = p.Ad, p.Oncelik, false
		case p.Oncelik == oncelik:
			esit = true
		}
	}
	if esit {
		return "", errors.New("aynı öncelikte iki policy")
	}
	return ad, nil
}
