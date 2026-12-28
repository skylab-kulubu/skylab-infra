package rabbitmq

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

const (
	parolaOzeti = "PAROLA-OZETI-GORUNMEMELI"
	kapA        = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	commit1     = "1111111111111111111111111111111111111111"
	commit2     = "2222222222222222222222222222222222222222"
)

// sahte bellekte duran bir broker'dır: motorun koşabildiği docker komutlarını bilir, başka komutta testi düşürür.
type sahte struct {
	t        *testing.T
	ortam    string
	durum    m                        // dışa verilen tanımlar
	basladi  int                      // artarsa broker yeniden başlamıştır
	dolu     map[string]time.Duration // mesajı olan kuyruk → sayısının görüneceği an
	bozuk    map[string]m             // kuyruk → list_queues satırında değişen alanlar
	gecen    time.Duration            // motorun beklediği süre
	yazimlar []string                 // yazan komutlar
	yazinca  func(tur string)         // yazan komuttan sonra
	hata     map[string]error         // komut → hata
}

func yeniSahte(t *testing.T, ortam string) *sahte {
	s := &sahte{t: t, ortam: ortam, dolu: map[string]time.Duration{}, hata: map[string]error{}, durum: m{
		"rabbit_version":    "4.3.6",
		"global_parameters": l{m{"name": "cluster_name", "value": "ornek"}},
		"vhosts":            l{m{"name": "/", "metadata": m{}}, m{"name": "skylab", "metadata": m{"default_queue_type": "quorum"}}},
		"parameters":        l{}, "policies": l{}, "exchanges": l{}, "queues": l{}, "bindings": l{},
		"users": l{}, "permissions": l{}, "topic_permissions": l{},
	}}
	s.kullanici("yonetici", "administrator")
	ekle(s.durum, "permissions", m{"user": "yonetici", "vhost": "skylab", "configure": ".*", "write": ".*", "read": ".*"})
	for _, k := range []string{"core_a", "core_b"} {
		s.kullanici(k)
	}
	if ortam == Production {
		s.kullanici("skymail_a")
		s.kullanici("skymail_b")
	}
	return s
}

func (s *sahte) kullanici(ad string, etiketler ...any) {
	ekle(s.durum, "users", m{"name": ad, "password_hash": parolaOzeti, "hashing_algorithm": "rabbit_password_hashing_sha256", "limits": m{}, "tags": append(l{}, etiketler...)})
}

func kopya(v any) any {
	b, _ := json.Marshal(v)
	var y any
	_ = json.Unmarshal(b, &y)
	return y
}

func (s *sahte) kos(_ context.Context, argv []string, girdi io.Reader, cikti, hata io.Writer) error {
	komut := strings.Join(argv, " ")
	yazar := func(tur string) error {
		s.yazimlar = append(s.yazimlar, tur)
		if err := s.hata[tur]; err != nil {
			fmt.Fprint(hata, "broker reddetti")
			return err
		}
		return nil
	}
	sonra := func(tur string) {
		if s.yazinca != nil {
			s.yazinca(tur)
		}
	}
	switch {
	case strings.HasPrefix(komut, "docker ps "):
		fmt.Fprintf(cikti, "%s sky-lab-%s-rabbitmq-abc123\n%s sky-lab-baska-rabbitmq-abc123\n%s sky-lab-%s-rabbitmq-yedek-abc123\n",
			kapA, s.ortam, strings.Repeat("b", 64), strings.Repeat("c", 64), s.ortam)
	case strings.HasPrefix(komut, "docker inspect ") && argv[len(argv)-1] == kapA:
		fmt.Fprintln(cikti, time.Date(2026, 1, 1, 0, 0, s.basladi, 0, time.UTC).Format(time.RFC3339Nano))
	case komut == "docker exec -u rabbitmq "+kapA+" rabbitmqctl -q --timeout 45 export_definitions - --format json":
		if err := s.hata["export"]; err != nil {
			fmt.Fprint(hata, parolaOzeti)
			return err
		}
		return json.NewEncoder(cikti).Encode(s.durum)
	case komut == "docker exec -u rabbitmq -i "+kapA+" rabbitmqctl -q --timeout 45 import_definitions /dev/stdin --format json":
		if err := yazar("import"); err != nil {
			return err
		}
		var y m
		if err := json.NewDecoder(girdi).Decode(&y); err != nil {
			s.t.Fatalf("içe alınan yük bozuk: %v", err)
		}
		s.iceAl(y)
		sonra("import")
	case strings.HasPrefix(komut, "docker exec -u rabbitmq "+kapA+" rabbitmqctl -q --timeout 45 list_queues -p skylab --formatter json name state messages consumers"):
		var k l
		for _, q := range s.durum["queues"].(l) {
			ad := q.(m)["name"].(string)
			n := 0
			if an, var_ := s.dolu[ad]; var_ && s.gecen >= an {
				n = 1
			}
			satir := m{"name": ad, "state": "running", "messages": n, "consumers": 0}
			maps.Copy(satir, s.bozuk[ad])
			k = append(k, satir)
		}
		return json.NewEncoder(cikti).Encode(k)
	case strings.HasPrefix(komut, "docker exec -u rabbitmq "+kapA+" rabbitmqctl -q --timeout 45 delete_queue -p skylab "):
		if err := yazar("kuyruk-sil"); err != nil {
			return err
		}
		s.sil("queues", func(q m) bool { return q["name"] == argv[len(argv)-1] })
		sonra("kuyruk-sil")
	case strings.HasPrefix(komut, "docker exec -u rabbitmq "+kapA+" rabbitmqctl -q --timeout 45 eval "):
		x := regexp.MustCompile(`^rabbit_binding:remove\(\{binding, rabbit_misc:r\(<<"skylab">>, exchange, <<"([a-z.-]+)">>\), <<"([^"\\]*)">>, rabbit_misc:r\(<<"skylab">>, queue, <<"([a-z.-]+)">>\), \[\]\}, <<"skylab-deployer">>\)\.$`).FindStringSubmatch(argv[len(argv)-1])
		if x == nil {
			s.t.Fatalf("beklenmeyen eval: %s", komut)
		}
		if err := yazar("bag-sil"); err != nil {
			return err
		}
		s.sil("bindings", func(b m) bool { return b["source"] == x[1] && b["routing_key"] == x[2] && b["destination"] == x[3] })
		sonra("bag-sil")
		fmt.Fprintln(cikti, "ok")
	default:
		// Yeniden başlatan, güncelleyen ya da durduran hiçbir komut motorda yoktur.
		s.t.Fatalf("motorun koşmaması gereken komut: %s", komut)
	}
	return nil
}

func (s *sahte) sil(liste string, f func(m) bool) {
	s.durum[liste] = slices.DeleteFunc(s.durum[liste].(l), func(x any) bool { return f(x.(m)) })
}

// iceAl RabbitMQ gibi davranır: policy ve izin üzerine yazılır, var olan kuyruk ve exchange'e dokunulmaz, bağ eklenir.
func (s *sahte) iceAl(y m) {
	alanlar := map[string][]string{
		"exchanges": {"name"}, "queues": {"name"}, "bindings": {"source", "destination", "routing_key"},
		"policies": {"name"}, "permissions": {"user", "vhost"}, "topic_permissions": {"user", "vhost", "exchange"},
	}
	for liste, yeniler := range y {
		alan, var_ := alanlar[liste]
		if !var_ {
			s.t.Fatalf("motor %s içe alamaz", liste)
		}
		for _, x := range yeniler.(l) {
			ayni := func(z any) bool {
				return !slices.ContainsFunc(alan, func(a string) bool { return z.(m)[a] != x.(m)[a] })
			}
			i := slices.IndexFunc(s.durum[liste].(l), ayni)
			switch {
			case i < 0:
				ekle(s.durum, liste, kopya(x))
			case liste != "exchanges" && liste != "queues":
				s.durum[liste].(l)[i] = kopya(x)
			}
		}
	}
}

// duzen bir ortamın yazmaya açık motorunu ve sahte broker'ını kurar.
type duzen struct {
	*Motor
	s      *sahte
	depo   string
	gunluk bytes.Buffer
}

func kur(t *testing.T, ortam, dz, durum string) *duzen {
	t.Helper()
	yonetim := filepath.Join(t.TempDir(), "yerel.json")
	if err := os.WriteFile(yonetim, []byte(`{"yonetim_kullanicilari": ["yonetici"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := yeniSahte(t, ortam)
	d := &duzen{s: s, depo: dz}
	d.Motor = &Motor{Ortam: ortam, Durum: durum, YonetimDosyasi: yonetim, Yaz: true, Kapi: func(context.Context) error { return nil }, Komut: s.kos,
		Gunluk: func(f string, a ...any) { fmt.Fprintf(&d.gunluk, f+"\n", a...) }, uyku: func(d time.Duration) { s.gecen += d }}
	return d
}

func (d *duzen) girdi(commit string) motor.Girdi { return motor.Girdi{Commit: commit, Dizin: d.depo} }

func (d *duzen) planla(t *testing.T) motor.Plan {
	t.Helper()
	p, err := d.Planla(t.Context(), d.girdi(commit1))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// durdu planın bu nedenle durduğunu ve nedenini satırlarında söylediğini doğrular.
func (d *duzen) durdu(t *testing.T, beklenen string) motor.Plan {
	t.Helper()
	p := d.planla(t)
	if !p.Durdu || p.Bos || !strings.HasPrefix(iletiler(p), "KALDI motor durdu; aşağıdakilerin hiçbiri uygulanmaz\n") || !strings.Contains(iletiler(p), beklenen) {
		t.Fatalf("plan %q diyerek durmalı: durdu %v, boş %v\n%s", beklenen, p.Durdu, p.Bos, iletiler(p))
	}
	return p
}

func (d *duzen) uygula(t *testing.T, commit string) error {
	t.Helper()
	return d.Uygula(t.Context(), d.girdi(commit), d.planla(t))
}

// uygulanmis tanımları uygulanmış bir broker verir; sonra depo yeni haliyle değiştirilir.
func uygulanmis(t *testing.T, degistir ...func(t, k m)) *duzen {
	t.Helper()
	d := kur(t, Sandbox, depo(t), t.TempDir())
	if err := d.uygula(t, commit1); err != nil {
		t.Fatal(err)
	}
	d.s.yazimlar = nil
	d.depo = depo(t, degistir...)
	return d
}

func iletiler(p motor.Plan) string {
	var b strings.Builder
	for _, s := range p.Satirlar {
		b.WriteString(string(s.Sonuc) + " " + s.Ileti + "\n")
	}
	return b.String()
}

func TestBosBrokerdaUygulaSonraPlanBos(t *testing.T) {
	d := kur(t, Sandbox, depo(t), t.TempDir())
	p := d.planla(t)
	if p.Bos || len(d.s.yazimlar) > 0 {
		t.Fatalf("plan dolu olmalı ve hiçbir şey yazmamalı: %+v, %v", p.Bos, d.s.yazimlar)
	}
	for _, b := range []string{"exchange eklenir: core.events", "kuyruk eklenir: skymail.core.dlq", "bağ eklenir: core.events → skymail.core [KK.ornek-sandbox.[her]]",
		"policy eklenir: consumers; uyduğu: skymail.core", "izin eklenir: core (a); yazar: core.events; okur: bugün yok", "konu izni eklenir: core (b) core.events"} {
		if !strings.Contains(iletiler(p), "BİLGİ "+b+"\n") {
			t.Errorf("satır yok: %q\n%s", b, iletiler(p))
		}
	}
	if err := d.uygula(t, commit1); err != nil {
		t.Fatal(err)
	}
	if p := d.planla(t); !p.Bos {
		t.Errorf("uygulamadan sonra plan boş olmalı:\n%s", iletiler(p))
	}
	if p, err := d.Drift(t.Context(), d.girdi(commit1)); err != nil || !p.Bos {
		t.Errorf("uygulamadan sonra drift boş olmalı: %v", err)
	}
	if want := []string{"import", "import", "import"}; !slices.Equal(d.s.yazimlar, want) {
		t.Errorf("yazımlar %v, %v olmalı", d.s.yazimlar, want)
	}
}

func TestVhostKuyrukTuruUstAlanda(t *testing.T) {
	d := uygulanmis(t)
	v := sec(d.s.durum, "vhosts", "skylab")
	v["metadata"], v["default_queue_type"] = m{}, "quorum"
	if !d.planla(t).Bos {
		t.Error("tür üst alanda da okunmalı")
	}
}

func TestPlanAyniBaytlar(t *testing.T) {
	d := kur(t, Production, depo(t), t.TempDir())
	ayni := func() {
		t.Helper()
		p := d.planla(t)
		for ad, liste := range d.s.durum {
			if x, var_ := liste.(l); var_ && len(x) > 1 {
				slices.Reverse(x)
			} else if var_ && p.Durdu && ad != "global_parameters" && ad != "topic_permissions" {
				t.Errorf("%s: sırası değişecek kadar nesne yok", ad)
			}
		}
		if q := d.planla(t); p.Ozet() != q.Ozet() {
			t.Errorf("aynı durum aynı planı vermeli (durdu %v)", p.Durdu)
		}
	}
	ayni()
	// Durmuş planda nedenler de özete girer.
	d = uygulanmis(t)
	for _, ad := range []string{"bir", "iki"} {
		ekle(d.s.durum, "vhosts", m{"name": ad})
		ekle(d.s.durum, "queues", yeniKuyruk(ad))
		ekle(d.s.durum, "exchanges", yeniExchange(ad))
		ekle(d.s.durum, "bindings", yeniBag("core.events", ad, ad))
		ekle(d.s.durum, "parameters", m{"vhost": "skylab", "component": "shovel", "name": ad, "value": m{}})
	}
	ekle(d.s.durum, "policies", m{"vhost": "skylab", "name": "bir", "pattern": ".*", "apply-to": "all", "priority": 99, "definition": m{"max-length": 1}})
	if n := strings.Count(iletiler(d.durdu(t, "tanımda olmayan policy: 1")), "geçerli policy değişir"); n < 2 {
		t.Errorf("birden çok nesnenin policy'si değişmeli: %d", n)
	}
	ayni()
}

// Yalnız ekler ve genişletir: var olan nesnenin farkı ya da fazla nesne hiçbir şey yazdırmaz.
func TestFarktaDurur(t *testing.T) {
	const yabanci = "yabanci.nesne"
	canli := func(f func(d m)) func(*duzen) { return func(d *duzen) { f(d.s.durum) } }
	dosya := func(f func(t, k m)) func(*duzen) { return func(d *duzen) { d.depo = depo(d.s.t, f) } }
	for ad, x := range map[string]struct {
		boz      func(d *duzen)
		beklenen string
	}{
		"fazla kuyruk":   {canli(func(d m) { ekle(d, "queues", yeniKuyruk(yabanci)) }), "tanımda olmayan kuyruk: 1"},
		"fazla exchange": {canli(func(d m) { ekle(d, "exchanges", yeniExchange(yabanci)) }), "tanımda olmayan exchange: 1"},
		"fazla bağ":      {canli(func(d m) { ekle(d, "bindings", yeniBag("core.events", "unrouted", yabanci)) }), "tanımda olmayan bağ: 1"},
		"fazla policy": {canli(func(d m) {
			ekle(d, "policies", m{"vhost": "skylab", "name": yabanci, "pattern": "^x$", "apply-to": "queues", "priority": 0, "definition": m{"max-length": 1}})
		}), "tanımda olmayan policy: 1"},
		"fazla vhost":     {canli(func(d m) { ekle(d, "vhosts", m{"name": yabanci}) }), "tanımda olmayan vhost: 1"},
		"fazla kullanıcı": {func(d *duzen) { d.s.kullanici(yabanci) }, "tanımda olmayan kullanıcı: 1"},
		"fazla konu izni": {canli(func(d m) {
			ekle(d, "topic_permissions", m{"user": "core_a", "vhost": "skylab", "exchange": yabanci, "write": ".*", "read": ".*"})
		}), "tanımda olmayan izin: 1"},
		"başka vhost'ta izin": {canli(func(d m) {
			ekle(d, "permissions", m{"user": "core_a", "vhost": "/", "configure": "", "write": "", "read": ""})
		}), "tanımda olmayan izin: 1"},
		"operator policy": {canli(func(d m) {
			ekle(d, "parameters", m{"vhost": "skylab", "component": "operator_policy", "name": yabanci, "value": m{"uri": parolaOzeti}})
		}), "tanımda olmayan çalışma parametresi: 1"},
		"kuyruk özelliği":        {canli(func(d m) { sec(d, "queues", "skymail.core")["arguments"].(m)["x-delivery-limit"] = 6 }), "kuyruk skymail.core: canlıdaki özellikleri"},
		"exchange özelliği":      {canli(func(d m) { sec(d, "exchanges", "core.events")["type"] = "fanout" }), "exchange core.events: canlıdaki özellikleri"},
		"policy tanımı":          {canli(func(d m) { sec(d, "policies", "consumers")["definition"].(m)["max-length"] = 1 }), "policy consumers: canlıdaki özellikleri"},
		"policy önceliği":        {canli(func(d m) { sec(d, "policies", "consumers")["priority"] = 1 }), "policy consumers: canlıdaki özellikleri"},
		"vhost yok":              {canli(func(d m) { d["vhosts"] = l{} }), "vhost yok"},
		"vhost kuyruk türü":      {canli(func(d m) { sec(d, "vhosts", "skylab")["metadata"] = m{"default_queue_type": "classic"} }), "varsayılan kuyruk türü"},
		"yönetim etiketi":        {canli(func(d m) { sec(d, "users", "core_a")["tags"] = l{"administrator"} }), "core (a): servis girişinin yönetim etiketi var"},
		"nesne açma izni":        {canli(func(d m) { d["permissions"].(l)[1].(m)["configure"] = ".*" }), "nesne açma izni"},
		"policy daralır":         {dosya(func(t, _ m) { sec(t, "policies", "consumers")["pattern"] = `^skymail\.[a-z]+$` }), "policy consumers: yeni desen"},
		"policy çözülemez":       {canli(func(d m) { sec(d, "policies", "consumers")["pattern"] = `^(?!x)[a-z]+\.[a-z]+$` }), "policy consumers: yeni desen"},
		"policy başka anlaşılır": {canli(func(d m) { sec(d, "policies", "consumers")["pattern"] = `^skymail\.core{0}$` }), "policy consumers: yeni desen"},
		"izin daralır":           {dosya(func(_, k m) { sec(k, "kullanicilar", "core")["izin"].(m)["write"] = "^$" }), "core (a) yazma izni daralıyor"},
		"konu izni daralır":      {dosya(func(_, k m) { sec(k, "kullanicilar", "core")["konu_izinleri"].(l)[0].(m)["write"] = `^core\.member\.` }), "core.events yazma konusu daralıyor"},
		"konu izni kaldırılır":   {dosya(func(_, k m) { sec(k, "kullanicilar", "core")["konu_izinleri"] = l{} }), "tanımda olmayan izin: 2"},
		"konu izni sonradan":     {canli(func(d m) { d["topic_permissions"] = l{} }), "eklemek erişimi daraltır"},
		"dosyadan çıkan bağ":     {dosya(func(t, _ m) { t["bindings"] = t["bindings"].(l)[:3] }), "tanımda olmayan bağ: 1"},
		"dosyadan çıkan servis":  {dosya(func(_, k m) { k["kullanicilar"] = k["kullanicilar"].(l)[1:] }), "tanımda olmayan kullanıcı: 2"},
		"var olana policy": {dosya(func(t, _ m) {
			ekle(t, "policies", m{"vhost": "skylab", "name": "yeni", "pattern": `^unrouted$`, "apply-to": "queues", "priority": 0, "definition": m{"max-length": 1}})
		}), "var olan unrouted üzerinde geçerli policy değişir"},
		"genişleyen policy var olanı kapsar": {dosya(func(t, _ m) {
			sec(t, "policies", "consumers")["pattern"] = `^((core|skymail)\.[a-z]+|unrouted)$`
		}), "var olan unrouted üzerinde geçerli policy değişir"},
	} {
		t.Run(ad, func(t *testing.T) {
			d := uygulanmis(t)
			d.s.t = t
			x.boz(d)
			p := d.durdu(t, x.beklenen)
			for _, onay := range []motor.Plan{p, {Motor: d.Ad(), Bos: true}} {
				if err := d.Uygula(t.Context(), d.girdi(commit1), onay); !errors.Is(err, motor.ErrDurdu) {
					t.Errorf("Uygula ErrDurdu dönmeli: %v", err)
				}
			}
			if len(d.s.yazimlar) > 0 {
				t.Errorf("hiçbir şey yazılmamalı: %v", d.s.yazimlar)
			}
			if q, err := d.Drift(t.Context(), d.girdi(commit1)); err != nil || q.Ozet() != p.Ozet() {
				t.Errorf("drift aynı farkı göstermeli: %v", err)
			}
			// Broker'da bulunan adlar yalnız sunucu günlüğünde.
			if strings.Contains(iletiler(p), yabanci) || strings.Contains(iletiler(p), rapor.GizliIleti) {
				t.Errorf("public satır: %s", iletiler(p))
			}
			if strings.HasPrefix(ad, "fazla") && !strings.Contains(d.gunluk.String(), yabanci) {
				t.Errorf("yabancı ad sunucu günlüğünde olmalı: %s", d.gunluk.String())
			}
			if strings.Contains(string(p.Ham)+d.gunluk.String(), parolaOzeti) {
				t.Error("parametrenin değeri okunmamalı")
			}
		})
	}
}

func err2(_ motor.Plan, err error) string { return fmt.Sprint(err) }

func TestEklerVeGenisletir(t *testing.T) {
	d := uygulanmis(t, func(t, k m) {
		ekle(t, "exchanges", yeniExchange("forms.events"))
		ekle(t, "queues", yeniKuyruk("forms.core"))
		ekle(t, "bindings", yeniBag("core.events", "forms.core", "core.erasure.requested"))
		sec(t, "policies", "consumers")["pattern"] = `^(core|skymail|forms)\.[a-z]+$`
		c := sec(k, "kullanicilar", "core")
		c["izin"].(m)["write"] = `^(core|forms)\.events$`
		c["izin"].(m)["read"] = `^forms\.core$`
		ekle(c, "konu_izinleri", m{"exchange": "forms.events", "write": `^forms\.`, "read": "^$"})
	})
	p := d.planla(t)
	want := `BİLGİ exchange eklenir: forms.events
BİLGİ kuyruk eklenir: forms.core
BİLGİ bağ eklenir: core.events → forms.core [core.erasure.requested]
BİLGİ policy genişler: consumers; yeni uyduğu: forms.core
BİLGİ izin genişler: core (a); yeni yazdığı: forms.events; yeni okuduğu: forms.core
BİLGİ konu izni eklenir: core (a) forms.events
BİLGİ izin genişler: core (b); yeni yazdığı: forms.events; yeni okuduğu: forms.core
BİLGİ konu izni eklenir: core (b) forms.events
`
	if iletiler(p) != want {
		t.Errorf("satırlar:\n%s", iletiler(p))
	}
	if !strings.Contains(string(p.Ham), `"onceki"`) || !strings.Contains(string(p.Ham), `^(core|skymail)\\.[a-z]+$`) {
		t.Error("onaylanan plan desenin eski halini de taşımalı")
	}
	if err := d.uygula(t, commit2); err != nil {
		t.Fatal(err)
	}
	if !d.planla(t).Bos {
		t.Error("uygulamadan sonra plan boş olmalı")
	}
}

func TestAcilmamisKullaniciBekler(t *testing.T) {
	d := kur(t, Production, depo(t), t.TempDir())
	d.s.sil("users", func(k m) bool { return k["name"] == "skymail_b" })
	if s := iletiler(d.planla(t)); !strings.HasPrefix(s, "BEKLE broker'da henüz açılmamış girişin izinleri bekliyor: skymail (b)\n") || strings.Contains(s, "izin eklenir: skymail (b)") {
		t.Errorf("satırlar:\n%s", s)
	}
}

// Silme yalnız silinecek listesinde adı geçen nesneye uygulanır.
func TestSilme(t *testing.T) {
	cikar := func(t m) {
		t["queues"] = slices.DeleteFunc(t["queues"].(l), func(q any) bool { return q.(m)["name"] == "skymail.core.dlq" })
		t["bindings"] = slices.DeleteFunc(t["bindings"].(l), func(b any) bool { return b.(m)["destination"] == "skymail.core.dlq" })
	}
	eski := yeniBag("dlx", "skymail.core.dlq", "skymail.core")

	t.Run("yalnız dosyadan çıkarmak silmez", func(t *testing.T) {
		d := uygulanmis(t, func(t, _ m) { cikar(t) })
		d.durdu(t, "tanımda olmayan kuyruk: 1\n")
		if !strings.Contains(d.gunluk.String(), "tanımda olmayan kuyruk: 1 skymail.core.dlq") {
			t.Errorf("adı sunucu günlüğünde olmalı: %s", d.gunluk.String())
		}
	})
	t.Run("kuyruğun bağı da yazılmalı", func(t *testing.T) {
		d := uygulanmis(t, func(t, _ m) { cikar(t); t["silinecek"].(m)["queues"] = l{"skymail.core.dlq"} })
		d.durdu(t, "tanımda olmayan bağ: 1")
	})
	silinecek := func(t, _ m) {
		cikar(t)
		t["silinecek"] = m{"queues": l{"skymail.core.dlq"}, "bindings": l{eski}}
	}
	t.Run("boş olduğu kesin olmayan kuyrukta durur", func(t *testing.T) {
		for ad, boz := range map[string]func(s *sahte){
			"mesaj":              func(s *sahte) { s.dolu["skymail.core.dlq"] = 0 },
			"tüketici":           func(s *sahte) { s.bozuk = map[string]m{"skymail.core.dlq": {"consumers": 1}} },
			"çalışmıyor":         func(s *sahte) { s.bozuk = map[string]m{"skymail.core.dlq": {"state": "minority"}} },
			"mesaj ölçülmedi":    func(s *sahte) { s.bozuk = map[string]m{"skymail.core.dlq": {"messages": ""}} },
			"tüketici ölçülmedi": func(s *sahte) { s.bozuk = map[string]m{"skymail.core.dlq": {"consumers": nil}} },
			"listede yok":        func(s *sahte) { s.bozuk = map[string]m{"skymail.core.dlq": {"name": "baska"}} },
		} {
			d := uygulanmis(t, silinecek)
			boz(d.s)
			if p := d.durdu(t, "silinecek kuyruk boş değil ya da ölçülemiyor: skymail.core.dlq"); !errors.Is(d.Uygula(t.Context(), d.girdi(commit1), p), motor.ErrDurdu) || len(d.s.yazimlar) > 0 {
				t.Errorf("%s: hiçbir şey silinmemeli: %v", ad, d.s.yazimlar)
			}
		}
	})
	t.Run("biri doluysa ailenin hiçbiri silinmez", func(t *testing.T) {
		d := uygulanmis(t, func(t, k m) {
			t["queues"] = t["queues"].(l)[:1]
			t["silinecek"] = m{"queues": l{"skymail.core", "skymail.core.dlq"}, "bindings": t["bindings"].(l)[1:]}
			t["bindings"] = t["bindings"].(l)[:1]
		})
		d.s.dolu["skymail.core.dlq"] = d.s.gecen + 5*time.Second
		if err := d.uygula(t, commit1); err == nil || errors.Is(err, motor.ErrDurdu) || slices.Contains(d.s.yazimlar, "kuyruk-sil") {
			t.Errorf("iki kuyruk da kalmalı: %v, %v", err, d.s.yazimlar)
		}
	})
	t.Run("sayısı geç görünen mesajda durur", func(t *testing.T) {
		// Broker sayıyı beş saniyede bir tazeler: onaydan sonra gelen mesaj ilk sayımda görünmez.
		d := uygulanmis(t, silinecek)
		d.s.dolu["skymail.core.dlq"] = d.s.gecen + 5*time.Second
		if err := d.uygula(t, commit1); err == nil || errors.Is(err, motor.ErrDurdu) || slices.Contains(d.s.yazimlar, "kuyruk-sil") {
			t.Errorf("kuyruk silinmemeli; bağları silindiği için ErrDurdu değil: %v, %v", err, d.s.yazimlar)
		}
	})
	t.Run("yazılan silinir, ikinci kez aranmaz", func(t *testing.T) {
		d := uygulanmis(t, silinecek)
		if s := iletiler(d.planla(t)); !strings.Contains(s, "bağ SİLİNİR: dlx → skymail.core.dlq [skymail.core]") || !strings.Contains(s, "kuyruk SİLİNİR: skymail.core.dlq") {
			t.Errorf("satırlar:\n%s", s)
		}
		if err := d.uygula(t, commit1); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(d.s.yazimlar, []string{"bag-sil", "kuyruk-sil"}) || !d.planla(t).Bos {
			t.Errorf("yazımlar: %v", d.s.yazimlar)
		}
	})
}

// Production'a yazmak için aynı commit'in sandbox'a başarıyla uygulanmış olması gerekir.
func TestProductionSandboxuBekler(t *testing.T) {
	durum, dz := t.TempDir(), depo(t)
	s, p := kur(t, Sandbox, dz, durum), kur(t, Production, dz, durum)
	durmali := func(ne, commit string) {
		t.Helper()
		if err := p.uygula(t, commit); !errors.Is(err, motor.ErrDurdu) || !strings.Contains(err.Error(), "sandbox'a başarıyla uygulanmadı") || len(p.s.yazimlar) > 0 {
			t.Fatalf("%s: production durmalı: %v, %v", ne, err, p.s.yazimlar)
		}
	}
	durmali("sandbox hiç uygulanmadı", commit1)

	s.s.hata["import"] = errors.New("exit status 1")
	if err := s.uygula(t, commit1); err == nil {
		t.Fatal("sandbox düşmeli")
	}
	durmali("sandbox düştü", commit1)

	delete(s.s.hata, "import")
	if err := s.uygula(t, commit1); err != nil {
		t.Fatal(err)
	}
	durmali("başka commit", commit2)

	// Aynı commit, başka içerik olamaz; yine de tanımların özeti de karşılaştırılır.
	p.depo = depo(t, func(t, _ m) { ekle(t, "queues", yeniKuyruk("core.yeni")) })
	durmali("başka tanımlar", commit1)
	p.depo = dz

	// Yeniden uygulanan sandbox yarım kalırsa eski kayıt geçmez.
	s.s.sil("queues", func(m) bool { return true })
	s.s.hata["import"] = errors.New("exit status 1")
	if err := s.uygula(t, commit1); err == nil {
		t.Fatal("sandbox düşmeli")
	}
	durmali("yeniden uygulanan sandbox düştü", commit1)

	delete(s.s.hata, "import")
	if err := s.uygula(t, commit1); err != nil {
		t.Fatal(err)
	}
	if err := p.uygula(t, commit1); err != nil {
		t.Fatal(err)
	}
	if !p.planla(t).Bos {
		t.Error("uygulamadan sonra plan boş olmalı")
	}
	// Kural "bu commit sandbox'ta başarıyla uygulandı"dır: sandbox sonradan saparsa kendisi durur, kaydı geçerli kalır.
	ekle(s.s.durum, "queues", yeniKuyruk("elle.acilan"))
	if err := s.uygula(t, commit1); !errors.Is(err, motor.ErrDurdu) {
		t.Fatalf("sandbox durmalı: %v", err)
	}
	if err := p.uygula(t, commit1); err != nil {
		t.Fatal(err)
	}
	s.s.sil("queues", func(q m) bool { return q["name"] == "elle.acilan" })
	// Değişikliği olmayan commit de sandbox'ta kayda geçer.
	if err := s.uygula(t, commit2); err != nil {
		t.Fatal(err)
	}
	if err := p.uygula(t, commit2); err != nil {
		t.Fatal(err)
	}
}

func TestBrokerYenidenBaslarsaHata(t *testing.T) {
	durum := t.TempDir()
	d := kur(t, Sandbox, depo(t), durum)
	d.s.yazinca = func(string) { d.s.basladi++ }
	if err := d.uygula(t, commit1); err == nil || !strings.Contains(err.Error(), "broker yeniden başladı") {
		t.Errorf("hata olmalı: %v", err)
	}
	if _, err := os.Stat(filepath.Join(durum, sandboxKaydi)); !errors.Is(err, os.ErrNotExist) {
		t.Error("sandbox başarılı sayılmamalı")
	}
}

func TestCanliyaYansimazsaHata(t *testing.T) {
	d := kur(t, Sandbox, depo(t), t.TempDir())
	d.s.yazinca = func(string) { d.s.sil("queues", func(q m) bool { return q["name"] == "skymail.core" }) }
	if err := d.uygula(t, commit1); err == nil || !strings.Contains(err.Error(), "canlı durum tanımdaki gibi değil") {
		t.Errorf("hata olmalı: %v", err)
	}
}

// Uygulama sürerken broker'a elle bir şey eklenirse uygulama başarılı sayılmaz.
func TestUygularkenYabanciNesne(t *testing.T) {
	d := kur(t, Sandbox, depo(t), t.TempDir())
	d.s.yazinca = func(string) {
		d.s.sil("queues", func(q m) bool { return q["name"] == "yabanci" })
		ekle(d.s.durum, "queues", yeniKuyruk("yabanci"))
	}
	if err := d.uygula(t, commit1); err == nil || errors.Is(err, motor.ErrDurdu) || !strings.Contains(err.Error(), "tanımda olmayan kuyruk: 1 yabanci") {
		t.Errorf("hata olmalı: %v", err)
	}
}

// Satırları aynı olsa da başka bir sapma başka bir plandır.
func TestDurmaNedeniOzete(t *testing.T) {
	d := uygulanmis(t)
	ekle(d.s.durum, "queues", yeniKuyruk("bir"))
	p := d.durdu(t, "tanımda olmayan kuyruk: 1")
	sec(d.s.durum, "queues", "bir")["name"] = "iki"
	if q := d.durdu(t, "tanımda olmayan kuyruk: 1"); q.Ozet() == p.Ozet() {
		t.Error("yabancı nesnenin adı özete girmeli")
	}
}

// Motor kapalı gelir: yazma anahtarı ve kapı ayrıca verilmeden broker'a hiçbir şey gitmez.
func TestKapaliykenYazmaz(t *testing.T) {
	if y := Yeni(Production); y.Yaz || y.Kapi != nil {
		t.Error("Yeni kapalı motor vermeli")
	}
	for ad, boz := range map[string]func(d *duzen, onay *motor.Plan){
		"yazma kapalı":        func(d *duzen, _ *motor.Plan) { d.Yaz = false },
		"kapı verilmedi":      func(d *duzen, _ *motor.Plan) { d.Kapi = nil },
		"kapı bekletiyor":     func(d *duzen, _ *motor.Plan) { d.Kapi = func(context.Context) error { return errors.New("rotasyon") } },
		"onay başka plana":    func(_ *duzen, o *motor.Plan) { o.Ham = append(o.Ham, ' ') },
		"onaydan sonra fark":  func(d *duzen, _ *motor.Plan) { ekle(d.s.durum, "queues", yeniKuyruk("unrouted")) },
		"onaydan sonra durdu": func(d *duzen, _ *motor.Plan) { ekle(d.s.durum, "queues", yeniKuyruk("yabanci")) },
		"durum dizini yok":    func(d *duzen, _ *motor.Plan) { d.Durum = "" },
		"iki broker kabı":     func(d *duzen, _ *motor.Plan) { d.Komut = ikiKap(d.s) },
		"tanımlar okunamıyor": func(d *duzen, _ *motor.Plan) { d.s.hata["export"] = errors.New("exit status 1") },
	} {
		t.Run(ad, func(t *testing.T) {
			d := kur(t, Sandbox, depo(t), t.TempDir())
			p := d.planla(t)
			boz(d, &p)
			err := d.Uygula(t.Context(), d.girdi(commit1), p)
			if err == nil || len(d.s.yazimlar) > 0 {
				t.Errorf("yazmadan durmalı: %v, %v", err, d.s.yazimlar)
			}
			if strings.Contains(fmt.Sprint(err), parolaOzeti) {
				t.Error("okuma hatasının ayrıntısı hataya girmemeli")
			}
		})
	}
}

func ikiKap(s *sahte) Komut {
	return func(ctx context.Context, argv []string, girdi io.Reader, cikti, hata io.Writer) error {
		if argv[1] == "ps" {
			fmt.Fprintf(cikti, "%s sky-lab-sandbox-rabbitmq-abc123\n", strings.Repeat("d", 64))
		}
		return s.kos(ctx, argv, girdi, cikti, hata)
	}
}

// Broker'ın verdiği tanımlardaki parola özetleri plana, günlüğe, hataya ve diske girmez.
func TestParolaOzetiSizmaz(t *testing.T) {
	durum := t.TempDir()
	d := kur(t, Sandbox, depo(t), durum)
	p := d.planla(t)
	if err := d.uygula(t, commit1); err != nil {
		t.Fatal(err)
	}
	metin := string(p.Ham) + iletiler(p) + d.gunluk.String()
	d.s.durum["users"] = m{"bozuk": parolaOzeti}
	metin += err2(d.Planla(t.Context(), d.girdi(commit1)))
	dosyalar, _ := filepath.Glob(filepath.Join(durum, "*"))
	if len(dosyalar) != 2 {
		t.Errorf("durum dizininde yazmadan önceki tanımlar ve sandbox kaydı olmalı: %v", dosyalar)
	}
	for _, y := range dosyalar {
		b, err := os.ReadFile(y)
		if err != nil {
			t.Fatal(err)
		}
		metin += string(b)
		if fi, _ := os.Stat(y); fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: kipi 0600 olmalı", filepath.Base(y))
		}
	}
	if strings.Contains(metin, parolaOzeti) || strings.Contains(metin, "password") {
		t.Error("parola özeti sızdı")
	}
}

// Depodaki tanımların her satırı herkese açık özette okunur; hiçbiri süzgece takılıp gizlenmez.
func TestDepodakiTanimlarinSatirlari(t *testing.T) {
	for _, ortam := range Ortamlar {
		d := depodan(t, ortam)
		c := canli{Vhostlar: []canliVhost{{Ad: d.Vhost}}}
		c.Vhostlar[0].Bilgi.KuyrukTuru = kuyrukTuru
		for _, s := range d.Servisler {
			for _, g := range s.girisler() {
				c.Kullanicilar = append(c.Kullanicilar, canliKullanici{Ad: g})
			}
		}
		f := karsilastir(d, c, nil)
		if len(f.nedenler) > 0 || len(f.bekleyen) > 0 {
			t.Fatalf("boş broker'a uygulanabilmeli: %v", f.nedenler)
		}
		for _, s := range f.satirlar {
			if err := rapor.Temiz(s); err != nil {
				t.Errorf("%s: %v", s, err)
			}
		}
	}
}

// Kapalı ortam her planda görünür; yalnız iki tanım dosyasından birini değiştiren commit onu durmuş sayar.
func TestKapali(t *testing.T) {
	commit := strings.Repeat("c", 40)
	for degisen, durdu := range map[string]bool{"": false, "rabbitmq/README.md": false, "rabbitmq/topology.json": true, "rabbitmq/users.json": true} {
		k := &Kapali{Ortam: Production, SonDegisim: func(_ context.Context, c, yol string) (string, error) {
			if c == commit && yol == degisen {
				return commit, nil
			}
			return strings.Repeat("d", 40), nil
		}}
		p, err := k.Planla(t.Context(), motor.Girdi{Commit: commit})
		if err != nil || !p.Kapali || p.Durdu != durdu || p.Bos == durdu || !strings.Contains(iletiler(p), "kapalı; ") || k.Ad() != "rabbitmq-production" {
			t.Errorf("%q: %+v %v", degisen, p, err)
		}
		if err := k.Uygula(t.Context(), motor.Girdi{Commit: commit}, p); !errors.Is(err, motor.ErrDurdu) {
			t.Errorf("kapalı motor uygulamamalı: %v", err)
		}
	}
	k := &Kapali{Ortam: Sandbox, SonDegisim: func(context.Context, string, string) (string, error) { return "", errors.New("yok") }}
	if _, err := k.Planla(t.Context(), motor.Girdi{Commit: commit}); err == nil {
		t.Error("okunamayan geçmiş değişmemiş sayılmamalı")
	}
	// Onaydan sonra sormaz; onaylanan plandaki yanıtı kullanır.
	for _, durdu := range []bool{false, true} {
		p, err := k.Planla(t.Context(), motor.Girdi{Commit: commit, Onayli: map[string]bool{k.Ad(): durdu}})
		if err != nil || p.Durdu != durdu || p.Bos == durdu {
			t.Errorf("onaydan sonra: %+v %v", p, err)
		}
	}
}

// Depodaki servislerin hiçbirinin girişi açılmamışken de her biri özette yazar.
func TestBekleyenGirislerGorunur(t *testing.T) {
	d := depodan(t, Production)
	p, err := Yeni(Production).plan(karsilastir(d, canli{Vhostlar: []canliVhost{{Ad: d.Vhost, KuyrukTuru: kuyrukTuru}}, topoloji: d.Topoloji}, nil))
	if err != nil || p.Durdu || len(d.Servisler) < 5 {
		t.Fatalf("%+v %v", p, err)
	}
	for _, x := range d.Servisler {
		if !strings.Contains(iletiler(p), "BEKLE broker'da henüz açılmamış girişin izinleri bekliyor: "+x.Ad+" (a), "+x.Ad+" (b)\n") {
			t.Errorf("%s görünmüyor:\n%s", x.Ad, iletiler(p))
		}
	}
}

// Uzun özet kesilir ama silmeler hiç kesilmez ve en baştadır.
func TestOzetteSilmelerKesilmez(t *testing.T) {
	d := depodan(t, Production)
	c := canli{Vhostlar: []canliVhost{{Ad: d.Vhost, KuyrukTuru: kuyrukTuru}}, topoloji: d.Topoloji}
	// Bütün kuyruklar ve bağlar silinecek, bir o kadar da yeni kuyruk eklenecek.
	bos := tanim{Vhost: d.Vhost, Topoloji: topoloji{Exchanges: d.Topoloji.Exchanges}, Silinecek: silinecek{Baglar: d.Topoloji.Baglar}}
	c.Policyler = nil
	for _, q := range d.Topoloji.Kuyruklar {
		bos.Silinecek.Kuyruklar = append(bos.Silinecek.Kuyruklar, q.Ad)
		q.Ad = "yeni." + q.Ad
		bos.Topoloji.Kuyruklar = append(bos.Topoloji.Kuyruklar, q)
	}
	f := karsilastir(bos, c, nil)
	p, err := Yeni(Production).plan(f)
	if err != nil || p.Durdu {
		t.Fatalf("durmamalı: %v %v", err, f.nedenler)
	}
	silme := len(d.Topoloji.Kuyruklar) + len(d.Topoloji.Baglar)
	if len(p.Satirlar) != silme+enCokSatir+1 {
		t.Fatalf("%d satır, %d olmalı", len(p.Satirlar), silme+enCokSatir+1)
	}
	for i, s := range p.Satirlar {
		if strings.Contains(s.Ileti, "SİLİNİR") != (i < silme) {
			t.Errorf("%d. satır: %s", i, s.Ileti)
		}
	}
	if son := p.Satirlar[len(p.Satirlar)-1].Ileti; son != fmt.Sprintf("%d satır daha; tamamı sunucudaki planda", len(d.Topoloji.Kuyruklar)-enCokSatir) {
		t.Errorf("son satır: %s", son)
	}
}

func TestYonetimDosyasi(t *testing.T) {
	d := kur(t, Sandbox, depo(t), t.TempDir())
	if err := os.Chmod(d.YonetimDosyasi, 0o666); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Planla(t.Context(), d.girdi(commit1)); err == nil {
		t.Error("herkesin yazabildiği dosya reddedilmeli")
	}
	d.YonetimDosyasi += ".yok"
	d.durdu(t, "tanımda olmayan kullanıcı: 1") // dosya yoksa yönetim kullanıcısı tanınmaz
}
