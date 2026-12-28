package rabbitmq

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const ornekTopoloji = `{
  "ortam_degiskenleri": {"sandbox": {"keycloak_realm": "ornek-sandbox"}, "production": {"keycloak_realm": "ornek"}},
  "vhosts": [{"name": "skylab", "metadata": {"default_queue_type": "quorum"}}],
  "exchanges": [
    {"name": "unrouted", "vhost": "skylab", "type": "fanout", "durable": true, "auto_delete": false, "internal": false, "arguments": {}},
    {"name": "dlx", "vhost": "skylab", "type": "direct", "durable": true, "auto_delete": false, "internal": false, "arguments": {}},
    {"name": "core.events", "vhost": "skylab", "type": "topic", "durable": true, "auto_delete": false, "internal": false, "arguments": {}}
  ],
  "queues": [
    {"name": "unrouted", "vhost": "skylab", "durable": true, "auto_delete": false, "arguments": {"x-queue-type": "quorum"}},
    {"name": "skymail.core", "vhost": "skylab", "durable": true, "auto_delete": false, "arguments": {"x-queue-type": "quorum", "x-delivery-limit": 5, "x-dead-letter-exchange": "dlx", "x-dead-letter-routing-key": "skymail.core", "x-dead-letter-strategy": "at-least-once", "x-overflow": "reject-publish"}},
    {"name": "skymail.core.dlq", "vhost": "skylab", "durable": true, "auto_delete": false, "arguments": {"x-queue-type": "quorum"}}
  ],
  "bindings": [
    {"source": "unrouted", "vhost": "skylab", "destination": "unrouted", "destination_type": "queue", "routing_key": "", "arguments": {}},
    {"source": "dlx", "vhost": "skylab", "destination": "skymail.core.dlq", "destination_type": "queue", "routing_key": "skymail.core", "arguments": {}},
    {"source": "core.events", "vhost": "skylab", "destination": "skymail.core", "destination_type": "queue", "routing_key": "core.member.*", "arguments": {}},
    {"source": "core.events", "vhost": "skylab", "destination": "skymail.core", "destination_type": "queue", "routing_key": "KK.{keycloak_realm}.*", "arguments": {}}
  ],
  "policies": [
    {"vhost": "skylab", "name": "events", "pattern": "^[a-z]+\\.events$", "apply-to": "exchanges", "priority": 0, "definition": {"alternate-exchange": "unrouted"}},
    {"vhost": "skylab", "name": "consumers", "pattern": "^(core|skymail)\\.[a-z]+$", "apply-to": "queues", "priority": 0, "definition": {"delivery-limit": 5, "max-length": 50000}}
  ],
  "silinecek": {"bindings": [], "queues": []}
}`

const ornekKullanicilar = `{
  "vhost": "skylab",
  "kullanicilar": [
    {"ad": "core", "ortamlar": ["sandbox", "production"], "izin": {"write": "^core\\.events$", "read": "^$"},
     "konu_izinleri": [{"exchange": "core.events", "write": "^core\\.", "read": "^$"}]},
    {"ad": "skymail", "ortamlar": ["production"], "izin": {"write": "^$", "read": "^skymail\\.core$"}, "konu_izinleri": []}
  ]
}`

// m ve l, testlerde JSON kurarken okunur kalsın diye.
type (
	m = map[string]any
	l = []any
)

// depo örnek tanımları değiştirip bir commit içeriği gibi diske yazar.
func depo(t *testing.T, degistir ...func(topoloji, kullanicilar m)) string {
	t.Helper()
	var td, kd m
	for s, v := range map[string]*m{ornekTopoloji: &td, ornekKullanicilar: &kd} {
		if err := json.Unmarshal([]byte(s), v); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range degistir {
		f(td, kd)
	}
	dz := t.TempDir()
	if err := os.Mkdir(filepath.Join(dz, Dizin), 0o755); err != nil {
		t.Fatal(err)
	}
	for ad, v := range map[string]m{"topology.json": td, "users.json": kd} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dz, Dizin, ad), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dz
}

// ekle tanım listesine nesne ekler.
func ekle(d m, liste string, x ...any) { d[liste] = append(d[liste].(l), x...) }

// sec adıyla (name ya da ad) listedeki nesneyi verir.
func sec(d m, liste, ad string) m {
	for _, x := range d[liste].(l) {
		if x := x.(m); x["name"] == ad || x["ad"] == ad {
			return x
		}
	}
	panic("örnekte yok: " + ad)
}

func yeniKuyruk(ad string) m {
	return m{"name": ad, "vhost": "skylab", "durable": true, "auto_delete": false, "arguments": m{"x-queue-type": "quorum"}}
}

func yeniExchange(ad string) m {
	return m{"name": ad, "vhost": "skylab", "type": "topic", "durable": true, "auto_delete": false, "internal": false, "arguments": m{}}
}

func yeniBag(kaynak, hedef, anahtar string) m {
	return m{"source": kaynak, "vhost": "skylab", "destination": hedef, "destination_type": "queue", "routing_key": anahtar, "arguments": m{}}
}

func TestOku(t *testing.T) {
	dz := depo(t)
	s, err := oku(dz, Sandbox)
	if err != nil {
		t.Fatal(err)
	}
	p, err := oku(dz, Production)
	if err != nil {
		t.Fatal(err)
	}
	if a, b := s.Topoloji.Baglar[3].Anahtar, p.Topoloji.Baglar[3].Anahtar; a != "KK.ornek-sandbox.*" || b != "KK.ornek.*" {
		t.Errorf("realm ortama göre doldurulmalı: %q, %q", a, b)
	}
	if len(s.Servisler) != 1 || len(p.Servisler) != 2 {
		t.Errorf("servisler ortama göre süzülmeli: sandbox %d, production %d", len(s.Servisler), len(p.Servisler))
	}
	// İki giriş adı da aynı izni alır; hiçbiri broker'da nesne açamaz.
	iz := p.Servisler[0].Izinler
	if len(iz) != 2 || iz[0].Kullanici != "core_a" || iz[1].Kullanici != "core_b" || iz[0].Yaz != iz[1].Yaz || iz[0].Ac != "^$" || iz[1].Ac != "^$" {
		t.Errorf("core izinleri: %+v", iz)
	}
	if _, err := oku(dz, "baska"); err == nil {
		t.Error("bilinmeyen ortam reddedilmeli")
	}
}

// Bozuk ya da kural dışı tanım hiçbir broker'a bakılmadan reddedilir.
func TestOkuReddeder(t *testing.T) {
	arguman := func(d m, kuyruk string) m { return sec(d, "queues", kuyruk)["arguments"].(m) }
	for ad, d := range map[string]struct {
		degistir func(t, k m)
		beklenen string
	}{
		"parola alanı":                  {func(_, k m) { sec(k, "kullanicilar", "core")["password"] = "x" }, "unknown field"},
		"nesne açma izni":               {func(_, k m) { sec(k, "kullanicilar", "core")["izin"].(m)["configure"] = ".*" }, "unknown field"},
		"açıklama alanı":                {func(t, _ m) { t["_aciklama"] = l{"x"} }, "unknown field"},
		"iki vhost":                     {func(t, _ m) { ekle(t, "vhosts", m{"name": "x", "metadata": m{"default_queue_type": "quorum"}}) }, "tam bir vhost"},
		"farklı vhost":                  {func(_, k m) { k["vhost"] = "baska" }, "vhost'u aynı"},
		"realm yok":                     {func(t, _ m) { delete(t["ortam_degiskenleri"].(m), "sandbox") }, "sandbox ortamının keycloak_realm"},
		"aynı kuyruk iki kez":           {func(t, _ m) { ekle(t, "queues", yeniKuyruk("unrouted")) }, "iki kez"},
		"aynı bağ iki kez":              {func(t, _ m) { ekle(t, "bindings", yeniBag("dlx", "skymail.core.dlq", "skymail.core")) }, "bağ iki kez"},
		"adda adres":                    {func(t, _ m) { ekle(t, "queues", yeniKuyruk("amqp://ornek")) }, "adı geçersiz"},
		"adda büyük harf":               {func(t, _ m) { ekle(t, "exchanges", yeniExchange("Core.x")) }, "adı geçersiz"},
		"klasik kuyruk":                 {func(t, _ m) { arguman(t, "unrouted")["x-queue-type"] = "classic" }, "quorum kuyruk"},
		"geçici kuyruk":                 {func(t, _ m) { sec(t, "queues", "unrouted")["durable"] = false }, "quorum kuyruk"},
		"olmayan exchange'e ölü mektup": {func(t, _ m) { arguman(t, "skymail.core")["x-dead-letter-exchange"] = "yok" }, "olmayan bir exchange"},
		"argümanda adres":               {func(t, _ m) { arguman(t, "skymail.core")["x-overflow"] = "http://ornek" }, "değeri geçersiz"},
		"argümanda ondalık":             {func(t, _ m) { arguman(t, "skymail.core")["x-delivery-limit"] = 5.5 }, "tamsayı"},
		"argümanlı exchange":            {func(t, _ m) { sec(t, "exchanges", "dlx")["arguments"] = m{"alternate-exchange": "unrouted"} }, "argümansız"},
		"kaynağı olmayan bağ":           {func(t, _ m) { ekle(t, "bindings", yeniBag("yok", "unrouted", "")) }, "tanımlı değil"},
		"hedefi olmayan bağ":            {func(t, _ m) { ekle(t, "bindings", yeniBag("dlx", "yok", "")) }, "tanımlı değil"},
		"bilinmeyen yer tutucu":         {func(t, _ m) { ekle(t, "bindings", yeniBag("dlx", "unrouted", "{baska}")) }, "yönlendirme anahtarı"},
		"desende sayılı yineleme":       {func(t, _ m) { sec(t, "policies", "events")["pattern"] = `^[a-z]{2,}\.events$` }, "deseni boş ya da geçersiz"},
		"desende özel grup":             {func(_, k m) { sec(k, "kullanicilar", "core")["izin"].(m)["write"] = `^(?:core)\.events$` }, "deseni boş ya da geçersiz"},
		"bozuk policy deseni":           {func(t, _ m) { sec(t, "policies", "events")["pattern"] = "(" }, "deseni boş ya da geçersiz"},
		"eşit öncelikte iki policy": {func(t, _ m) {
			ekle(t, "policies", m{"vhost": "skylab", "name": "iki", "pattern": "core$", "apply-to": "queues", "priority": 0, "definition": m{"max-length": 1}})
		}, "aynı öncelikte iki policy"},
		"hem tanımlı hem silinecek kuyruk": {func(t, _ m) { t["silinecek"].(m)["queues"] = l{"unrouted"} }, "hem tanımlı hem silinecek"},
		"özette görünmeyecek silme": {func(t, _ m) {
			t["silinecek"].(m)["bindings"] = l{yeniBag("core.events", "skymail.core", strings.Repeat("uzun.", 40))}
		}, "public plana sığmıyor"},
		"özette görünmeyecek kuyruk silme": {func(t, _ m) { t["silinecek"].(m)["queues"] = l{strings.Repeat("uzun-", 38) + "ad"} }, "public plana sığmıyor"},
		"hem tanımlı hem silinecek bağ": {func(t, _ m) {
			t["silinecek"].(m)["bindings"] = l{yeniBag("core.events", "skymail.core", "KK.{keycloak_realm}.*")}
		}, "hem tanımlı hem silinecek"},
		"aynı kullanıcı iki kez":     {func(_, k m) { ekle(k, "kullanicilar", sec(k, "kullanicilar", "core")) }, "iki kez"},
		"giriş adı yazılmış":         {func(_, k m) { sec(k, "kullanicilar", "core")["ad"] = "core_a" }, "kullanıcı adı geçersiz"},
		"bilinmeyen ortam":           {func(_, k m) { sec(k, "kullanicilar", "core")["ortamlar"] = l{"test"} }, "bilinmeyen ortam"},
		"ortamsız kullanıcı":         {func(_, k m) { sec(k, "kullanicilar", "core")["ortamlar"] = l{} }, "ortamlar boş"},
		"boş izin deseni":            {func(_, k m) { sec(k, "kullanicilar", "core")["izin"].(m)["read"] = "" }, "deseni boş"},
		"konu izni olmayan exchange": {func(_, k m) { sec(k, "kullanicilar", "core")["konu_izinleri"].(l)[0].(m)["exchange"] = "yok" }, "exchange'i tanımlı değil"},
	} {
		t.Run(ad, func(t *testing.T) {
			_, err := oku(depo(t, d.degistir), Production)
			if err == nil || !strings.Contains(err.Error(), d.beklenen) {
				t.Errorf("hata %q içermeli: %v", d.beklenen, err)
			}
		})
	}
}

func TestEtkin(t *testing.T) {
	p := []policy{
		{Ad: "genel", Desen: `\.core$`, Neye: neyeHepsi},
		{Ad: "ozel", Desen: `^skymail\.core$`, Neye: neyeKuyruk, Oncelik: 5},
	}
	for _, d := range []struct {
		n nesne
		b string
	}{{nesne{neyeKuyruk, "skymail.core"}, "ozel"}, {nesne{neyeKuyruk, "forms.core"}, "genel"}, {nesne{neyeExchange, "skymail.core"}, "genel"}, {nesne{neyeKuyruk, "unrouted"}, ""}} {
		if ad, err := etkin(p, d.n); err != nil || ad != d.b {
			t.Errorf("%v: %q, %v; %q olmalı", d.n, ad, err, d.b)
		}
	}
}
