//go:build tumlesik

package rabbitmq

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/motor"
)

// Gerçek broker'larla (CI, .github/workflows/rabbitmq.yml): production'daki sürümde iki kap, sunucudaki gibi servis etiketli.
type gercek struct {
	*Motor
	t      *testing.T
	parola string
}

func gercekBroker(t *testing.T, ortam, durum, yonetim string) *gercek {
	t.Helper()
	g := &gercek{t: t, parola: rand.Text()}
	g.Motor = &Motor{Ortam: ortam, Durum: durum, YonetimDosyasi: yonetim, Yaz: true, Kapi: func(context.Context) error { return nil },
		Gunluk: func(f string, a ...any) { t.Logf(f, a...) }}
	return g
}

func (g *gercek) ctl(girdi string, arg ...string) []byte {
	g.t.Helper()
	br := g.broker()
	k, err := br.kap(g.t.Context())
	if err != nil {
		g.t.Fatal(err)
	}
	var in []byte
	if girdi != "" {
		in = []byte(girdi)
	}
	out, err := br.ctl(g.t.Context(), k, in, true, arg...)
	if err != nil {
		g.t.Fatal(err)
	}
	return out
}

// hazirla kurulum sihirbazının işini yapar: vhost, yönetim kullanıcısı ve servis girişleri. Motor bunları açmaz.
func (g *gercek) hazirla(d tanim) {
	g.t.Helper()
	kullanicilar := l{m{"name": "yonetici", "password": g.parola, "tags": "administrator"}}
	for _, s := range d.Servisler {
		for _, ad := range s.girisler() {
			kullanicilar = append(kullanicilar, m{"name": ad, "password": rand.Text(), "tags": ""})
		}
	}
	b, err := json.Marshal(m{
		"vhosts":      l{m{"name": d.Vhost, "metadata": m{"default_queue_type": "quorum", "description": "deneme", "tags": l{}}}},
		"users":       kullanicilar,
		"permissions": l{m{"user": "yonetici", "vhost": d.Vhost, "configure": ".*", "write": ".*", "read": ".*"}},
	})
	if err != nil {
		g.t.Fatal(err)
	}
	g.ctl(string(b), "import_definitions", "/dev/stdin", "--format", "json")
	g.ctl("", "delete_user", "guest")
}

func (g *gercek) planla(gr motor.Girdi) motor.Plan {
	g.t.Helper()
	p, err := g.Planla(g.t.Context(), gr)
	if err != nil {
		g.t.Fatal(err)
	}
	return p
}

func (g *gercek) uygulanir(gr motor.Girdi) motor.Plan {
	g.t.Helper()
	p := g.planla(gr)
	if err := g.Uygula(g.t.Context(), gr, p); err != nil {
		g.t.Fatal(err)
	}
	if q := g.planla(gr); !q.Bos {
		g.t.Fatalf("uygulamadan sonra plan boş olmalı:\n%s", iletiler(q))
	}
	return p
}

func (g *gercek) durur(gr motor.Girdi, beklenen string) {
	g.t.Helper()
	if _, err := g.Planla(g.t.Context(), gr); err == nil || !strings.Contains(err.Error(), beklenen) {
		g.t.Errorf("hata %q içermeli: %v", beklenen, err)
	}
}

// policyler broker'ın her nesneye gerçekten uyguladığı policy'yi motorun hesabıyla karşılaştırır.
func (g *gercek) policyler(d tanim) {
	g.t.Helper()
	for neye, komut := range map[string]string{neyeKuyruk: "list_queues", neyeExchange: "list_exchanges"} {
		var liste []struct {
			Ad     string `json:"name"`
			Policy string `json:"policy"`
		}
		if err := json.Unmarshal(g.ctl("", komut, "-p", d.Vhost, "--formatter", "json", "name", "policy"), &liste); err != nil {
			g.t.Fatal(err)
		}
		say := 0
		for _, x := range liste {
			if x.Ad == "" || strings.HasPrefix(x.Ad, "amq.") {
				continue
			}
			say++
			if ad, err := etkin(d.Topoloji.Policyler, nesne{neye, x.Ad}); err != nil || ad != x.Policy {
				g.t.Errorf("%s: broker %q uyguluyor, hesap %q (%v)", x.Ad, x.Policy, ad, err)
			}
		}
		if want := map[string]int{neyeKuyruk: len(d.Topoloji.Kuyruklar), neyeExchange: len(d.Topoloji.Exchanges)}[neye]; say != want {
			g.t.Errorf("%s: %d nesne, %d olmalı", neye, say, want)
		}
	}
}

func (g *gercek) mesajKoy(kuyruk string) {
	g.t.Helper()
	k, err := g.broker().kap(g.t.Context())
	if err != nil {
		g.t.Fatal(err)
	}
	var out, hata bytes.Buffer
	err = kos(g.t.Context(), []string{"docker", "exec", k.kimlik, "wget", "-q", "-O-",
		"--header", "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("yonetici:"+g.parola)), "--header", "Content-Type: application/json",
		"--post-data", fmt.Sprintf(`{"properties":{"delivery_mode":2},"routing_key":%q,"payload":"x","payload_encoding":"string"}`, kuyruk),
		"http://127.0.0.1:15672/api/exchanges/skylab/amq.default/publish"}, nil, &out, &hata)
	if err != nil || !strings.Contains(out.String(), "true") {
		g.t.Fatalf("mesaj konamadı: %v %s %s", err, out.String(), hata.String())
	}
}

// depoKopyasi depodaki gerçek tanımları değiştirip yeni bir commit gibi verir.
func depoKopyasi(t *testing.T, commit string, degistir func(topoloji, kullanicilar m)) motor.Girdi {
	t.Helper()
	dz := t.TempDir()
	if err := os.Mkdir(filepath.Join(dz, Dizin), 0o755); err != nil {
		t.Fatal(err)
	}
	d := map[string]m{}
	for _, ad := range []string{"topology.json", "users.json"} {
		b, err := os.ReadFile(filepath.Join(depoKoku, Dizin, ad))
		if err != nil {
			t.Fatal(err)
		}
		var x m
		if err := json.Unmarshal(b, &x); err != nil {
			t.Fatal(err)
		}
		d[ad] = x
	}
	degistir(d["topology.json"], d["users.json"])
	for ad, x := range d {
		b, err := json.Marshal(x)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dz, Dizin, ad), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return motor.Girdi{Commit: commit, Dizin: dz}
}

func TestTumlesik(t *testing.T) {
	durum := t.TempDir()
	yonetim := filepath.Join(t.TempDir(), "yerel.json")
	if err := os.WriteFile(yonetim, []byte(`{"yonetim_kullanicilari": ["yonetici"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, p := gercekBroker(t, Sandbox, durum, yonetim), gercekBroker(t, Production, durum, yonetim)
	s.hazirla(depodan(t, Sandbox))
	p.hazirla(depodan(t, Production))
	ilk := motor.Girdi{Commit: commit1, Dizin: depoKoku}

	// Depodaki tanımlar boş broker'a uygulanır; production sandbox'ı bekler.
	if err := p.Uygula(t.Context(), ilk, p.planla(ilk)); err == nil || !strings.Contains(err.Error(), "sandbox'a başarıyla uygulanmadı") {
		t.Fatalf("production sandbox'tan önce uygulanmamalı: %v", err)
	}
	for _, g := range []*gercek{s, p} {
		if g.uygulanir(ilk).Bos {
			t.Fatal("boş broker'ın planı boş olmamalı")
		}
		g.policyler(depodan(t, g.Ortam))
		if q := g.uygulanir(ilk); !q.Bos {
			t.Fatal("ikinci uygulama hiçbir şey yazmamalı")
		}
	}

	// Yeni bir kuyruk: policy ve izin genişler. İkinci commit ikisini de geri almadan kuyruğu siler.
	genislet := func(t, k m) {
		c := sec(t, "policies", "consumers")
		c["pattern"] = strings.Replace(c["pattern"].(string), "(core|", "(deneme|core|", 1)
		i := sec(k, "kullanicilar", "core")["izin"].(m)
		i["read"] = strings.Replace(i["read"].(string), "$", "$|^deneme\\.core$", 1)
	}
	kuyruklar := l{yeniKuyruk("deneme.core"), yeniKuyruk("deneme.core.dlq")}
	baglar := l{yeniBag("core.events", "deneme.core", "core.deneme.*"), yeniBag("dlx", "deneme.core.dlq", "deneme.core")}
	ekli := depoKopyasi(t, commit2, func(t, k m) {
		genislet(t, k)
		ekle(t, "queues", kuyruklar...)
		ekle(t, "bindings", baglar...)
	})
	silen := depoKopyasi(t, strings.Repeat("3", 40), func(t, k m) {
		genislet(t, k)
		t["silinecek"] = m{"queues": l{"deneme.core", "deneme.core.dlq"}, "bindings": baglar}
	})
	plan := iletiler(s.uygulanir(ekli))
	for _, b := range []string{"kuyruk eklenir: deneme.core\n", "policy genişler: consumers; yeni uyduğu: deneme.core\n", "izin genişler: core (a); yeni yazdığı: bugün yok; yeni okuduğu: deneme.core\n"} {
		if !strings.Contains(plan, b) {
			t.Errorf("planda yok: %q\n%s", b, plan)
		}
	}
	d, err := oku(ekli.Dizin, Sandbox)
	if err != nil {
		t.Fatal(err)
	}
	s.policyler(d)

	// Eski tanımlara dönmek hiçbir şeyi silmez ya da daraltmaz; motor durur.
	s.durur(ilk, "tanımda olmayan kuyruk: 2")
	s.durur(ilk, "policy consumers: yeni desen eskisinin eşlediği her adı eşlemiyor")
	if q, err := s.Drift(t.Context(), ilk); err != nil || q.Bos || strings.Contains(iletiler(q), "deneme") {
		t.Errorf("drift sapmayı adını vermeden göstermeli: %v\n%s", err, iletiler(q))
	}

	// Mesajı olan kuyruk silinmez; boşalınca silinir. Mesaj onaydan hemen sonra gelir: broker'ın sayısı o an hâlâ sıfırdır.
	onay := s.planla(silen)
	s.mesajKoy("deneme.core")
	if err := s.Uygula(t.Context(), silen, onay); err == nil || !strings.Contains(err.Error(), "mesaj ya da tüketici var: deneme.core") {
		t.Fatalf("mesajı olan kuyruk silinmemeli: %v", err)
	}
	s.durur(silen, "silinecek kuyrukta mesaj ya da tüketici var: deneme.core")
	s.ctl("", "purge_queue", "-p", "skylab", "deneme.core")
	bekle(t, func() bool { _, err := s.Planla(t.Context(), silen); return err == nil })
	s.uygulanir(silen)

	// Elle eklenen ya da değişen her şeyde durur ve dokunmaz.
	elle := func(tanimlar m) {
		t.Helper()
		b, err := json.Marshal(tanimlar)
		if err != nil {
			t.Fatal(err)
		}
		p.ctl(string(b), "import_definitions", "/dev/stdin", "--format", "json")
	}
	elle(m{"queues": l{yeniKuyruk("elle.acilan")}})
	bekle(t, func() bool {
		return strings.Contains(err2(p.Planla(t.Context(), ilk)), "tanımda olmayan kuyruk: 1 elle.acilan")
	})
	p.ctl("", "delete_queue", "-p", "skylab", "elle.acilan")
	p.ctl("", "set_policy", "-p", "skylab", "--apply-to", "queues", "dlq", `\.dlq$`, `{"max-length": 7}`)
	p.durur(ilk, "policy dlq: canlıdaki özellikleri tanımdakinden farklı")
	p.ctl("", "set_operator_policy", "-p", "skylab", "--apply-to", "queues", "sinir", `.*`, `{"max-length": 7}`)
	p.durur(ilk, "tanımda olmayan çalışma parametresi: 1")
	p.ctl("", "add_user", "yabanci", rand.Text())
	p.durur(ilk, "tanımda olmayan kullanıcı: 1 yabanci")

	// Broker'ın dışa verdiği tanımda parola özeti vardır; motorun diske yazdığında yoktur.
	if out := p.ctl("", "export_definitions", "-", "--format", "json"); !bytes.Contains(out, []byte("password_hash")) {
		t.Error("denetim boşa: broker parola özetini vermiyor")
	}
	yedekler, err := filepath.Glob(filepath.Join(durum, yedekOnEki+"*"))
	if err != nil || len(yedekler) < 4 {
		t.Errorf("her yazımdan önce bir kopya olmalı: %d, %v", len(yedekler), err)
	}
	for _, y := range yedekler {
		f, err := os.Open(y)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(f)
		f.Close()
		if bytes.Contains(b, []byte("password")) || !slices.Contains(strings.Fields(string(b)), `"yonetici",`) {
			t.Errorf("%s: parola özeti taşımamalı ve tanımları taşımalı", filepath.Base(y))
		}
	}
}

func bekle(t *testing.T, f func() bool) {
	t.Helper()
	for range 30 {
		if f() {
			return
		}
		kos(t.Context(), []string{"sleep", "1"}, nil, io.Discard, io.Discard)
	}
	t.Fatal("beklenen durum gelmedi")
}
