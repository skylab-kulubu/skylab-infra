package rabbitmq

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const depoKoku = "../../.."

var bekleme = map[string]string{"10s": "10000", "1m": "60000", "10m": "600000", "1h": "3600000"}

func depodan(t *testing.T, ortam string) tanim {
	t.Helper()
	d, err := oku(depoKoku, ortam)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (t topoloji) kuyrukVar(ad string) bool {
	return slices.ContainsFunc(t.Kuyruklar, func(q kuyruk) bool { return q.Ad == ad })
}

func (t topoloji) bagVar(kaynak, hedef, anahtar string) bool {
	return slices.ContainsFunc(t.Baglar, func(b bag) bool { return b.Kaynak == kaynak && b.Hedef == hedef && b.Anahtar == anahtar })
}

// Kuyruk düzeni (rabbitmq/README.md): bir tüketici kuyruğunun ölü mektubu ve bekleme kuyrukları eksikse mesaj hata vermeden
// kaybolur. Broker bunu denetlemez, bu test denetler.
func TestDepodakiKuyrukDuzeni(t *testing.T) {
	for _, ortam := range Ortamlar {
		d := depodan(t, ortam).Topoloji
		for _, q := range d.Kuyruklar {
			policyAdi, err := etkin(d.Policyler, nesne{neyeKuyruk, q.Ad})
			if err != nil {
				t.Fatal(err)
			}
			a := func(k string) string {
				s, _ := q.Argumanlar[k].(string)
				return s
			}
			ana, sure, beklemeKuyrugu := strings.Cut(q.Ad, ".retry.")
			beklenen := ""
			switch {
			case q.Ad == "unrouted":
				beklenen = "unrouted"
			case strings.HasSuffix(q.Ad, ".dlq"):
				beklenen = "dlq"
				if len(q.Argumanlar) != 1 || !d.kuyrukVar(strings.TrimSuffix(q.Ad, ".dlq")) {
					t.Errorf("%s: ölü mektup kuyruğu argümansız olmalı ve ana kuyruğu bulunmalı", q.Ad)
				}
			case beklemeKuyrugu:
				beklenen = "retries"
				x := a("x-dead-letter-exchange")
				if ttl, _ := q.Argumanlar["x-message-ttl"].(json.Number); bekleme[sure] == "" || ttl.String() != bekleme[sure] {
					t.Errorf("%s: bekleme süresi addaki süreyle aynı olmalı", q.Ad)
				}
				if !strings.HasSuffix(x, ".retry") || a("x-dead-letter-routing-key") != ana || a("x-dead-letter-strategy") != "at-least-once" ||
					!d.bagVar(x, ana, ana) || !d.bagVar(x, q.Ad, q.Ad) {
					t.Errorf("%s: süre dolunca %s kuyruğuna dönmüyor", q.Ad, ana)
				}
			default:
				beklenen = "consumers"
				if n, _ := q.Argumanlar["x-delivery-limit"].(json.Number); n != "5" || a("x-dead-letter-exchange") != "dlx" || a("x-dead-letter-routing-key") != q.Ad ||
					a("x-dead-letter-strategy") != "at-least-once" || a("x-overflow") != "reject-publish" {
					t.Errorf("%s: tüketici kuyruğunun kendi argümanları eksik", q.Ad)
				}
				if !d.kuyrukVar(q.Ad+".dlq") || !d.bagVar("dlx", q.Ad+".dlq", q.Ad) {
					t.Errorf("%s: ölü mektup kuyruğu ya da bağı yok", q.Ad)
				}
			}
			if policyAdi != beklenen {
				t.Errorf("%s: policy %q, %q olmalı", q.Ad, policyAdi, beklenen)
			}
		}
		for _, x := range d.Exchanges {
			ad, err := etkin(d.Policyler, nesne{neyeExchange, x.Ad})
			if olay := strings.HasSuffix(x.Ad, ".events"); err != nil || olay != (ad == "events") || (olay && x.Tur != "topic") {
				t.Errorf("%s: olay exchange'leri topic olmalı ve yalnız onlar events policy'sini almalı (%q, %v)", x.Ad, ad, err)
			}
		}
	}
}

// Her izin bir nesneye açılır, her servis yalnız kendi kuyruğunu okur, ortak yazılan exchange'de herkesin konu izni olur.
func TestDepodakiIzinler(t *testing.T) {
	d := depodan(t, Production)
	hedefler := func(desen string) []string {
		re := regexp.MustCompile(desen)
		var l []string
		for _, n := range d.Topoloji.nesneler() {
			if re.MatchString(n.Ad) && !slices.Contains(l, n.Ad) {
				l = append(l, n.Ad)
			}
		}
		return l
	}
	okuyan, yazan := map[string]string{}, map[string][]servis{}
	for _, s := range d.Servisler {
		iz := s.Izinler[0]
		for tur, desen := range map[string]string{"yazma": iz.Yaz, "okuma": iz.Oku} {
			if desen != hicbiri && len(hedefler(desen)) == 0 {
				t.Errorf("%s: %s izni hiçbir nesneye uymuyor", s.Ad, tur)
			}
		}
		for _, q := range hedefler(iz.Oku) {
			if okuyan[q] != "" {
				t.Errorf("%s kuyruğunu iki servis okuyor: %s, %s", q, okuyan[q], s.Ad)
			}
			okuyan[q] = s.Ad
		}
		for _, x := range hedefler(iz.Yaz) {
			yazan[x] = append(yazan[x], s)
		}
	}
	for x, l := range yazan {
		for _, s := range l {
			konulu := slices.ContainsFunc(s.Konular, func(k konuIzni) bool { return k.Exchange == x })
			if (len(l) > 1 || strings.HasSuffix(x, ".events")) && !konulu {
				t.Errorf("%s, %s exchange'ine konu izni olmadan yazıyor", s.Ad, x)
			}
		}
	}
}

// Depo herkese açık: tanımlar yalnız nesne ve servis adları taşır. Sunucu uygulaması adı, adres, giriş adı, parola yok.
func TestDepodaIcBilgiYok(t *testing.T) {
	yasak := regexp.MustCompile(`(?i)sky-lab-|://|@|_[ab]"|parola|password|secret|token|admin|[0-9]{1,3}(\.[0-9]{1,3}){3}`)
	for _, ad := range []string{"topology.json", "users.json"} {
		b, err := os.ReadFile(filepath.Join(depoKoku, Dizin, ad))
		if err != nil {
			t.Fatal(err)
		}
		for i, satir := range strings.Split(string(b), "\n") {
			if x := yasak.FindString(strings.ReplaceAll(satir, "KK.EVENT.ADMIN.", "")); x != "" {
				t.Errorf("%s:%d: %q bu dosyada olmamalı", ad, i+1, x)
			}
		}
	}
}
