package akis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/toplu/imaj"
)

func govdeyiDegistir(t *testing.T, r *http.Response, degistir func(string) string) {
	t.Helper()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	s := degistir(string(b))
	if s == string(b) {
		t.Fatal("prova yanıtı değişmedi")
	}
	r.Body, r.ContentLength = io.NopCloser(strings.NewReader(s)), int64(len(s))
}

func durumlariDegistir(t *testing.T, r *http.Response, degistir func([]durumYaniti) []durumYaniti) {
	t.Helper()
	govdeyiDegistir(t, r, func(s string) string {
		var d []durumYaniti
		if err := json.Unmarshal([]byte(s), &d); err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(degistir(d))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	})
}

// PR açmak için tek başına HTTP başarı kodu veya bir numara yeterli değildir.
func TestKayitYaniti(t *testing.T) {
	for _, v := range []struct{ ad, once, sonra string }{
		{"kimlik yok", `"id":86`, `"id":0`},
		{"iki kimlik", `"id":86`, `"id":87,"id":86`},
		{"büyük harfli alan", `"id":86`, `"ID":86`},
		{"farklı kayıt adresi", `/deployments/86"`, `/deployments/87"`},
		{"başka durum adresi", "/86/statuses", "/87/statuses"},
		{"başka oluşturucu", "skylab-release[bot]", "skylab-deployer[bot]"},
		{"oluşturucu kimliği", `"id":11`, `"id":0`},
		{"bot değil", `"type":"Bot"`, `"type":"User"`},
		{"başka ref", `"ref":"1`, `"ref":"0`},
		{"başka SHA", `"sha":"1`, `"sha":"0`},
		{"başka ortam", `"production"`, `"production-keycloak"`},
		{"başka görev", `"deploy:toplu"`, `"deploy"`},
		{"yük fazla alan", `"surum":1`, `"surum":1,"fazla":0`},
		{"yük çift alan", `"deneme":2`, `"deneme":1,"deneme":2`},
		{"başka deneme", `"deneme":2`, `"deneme":1`},
		{"başka koşu", `"kosu":312`, `"kosu":313`},
		{"başka özet", `"plan_sha256":"`, `"plan_sha256":"0`},
		{"eski", "12:10:00Z", "12:08:59Z"},
		{"gelecek", "12:10:00Z", "12:11:01Z"},
		{"ikinci nesne", `/statuses"}`, `/statuses"}{}`},
	} {
		t.Run(v.ad, func(t *testing.T) {
			y := yeniProva()
			y.yanitiBoz = func(r *http.Response) error {
				govdeyiDegistir(t, r, func(s string) string { return strings.Replace(s, v.once, v.sonra, 1) })
				return nil
			}
			y.durmali(t, "kayıt")
		})
	}
}

func (y *bellekteYayin) durmali(t *testing.T, yazilan ...string) error {
	t.Helper()
	_, err := y.calistir(t)
	if err == nil || !slices.Equal(y.yazilan, yazilan) || strings.Contains(err.Error(), "gizli") {
		t.Fatalf("beklenmeyen yazım veya sonuç, yazımlar %v: %v", y.yazilan, err)
	}
	return err
}

// Yanıtı belirsiz kayıt isteği yinelenmez ve o kaydın üstünde iş yapılmaz.
func TestKayitTekSefer(t *testing.T) {
	for ad, boz := range map[string]func(*http.Response) error{
		"başarı ama oluşturulmadı": func(r *http.Response) error { r.StatusCode = 200; return nil },
		"kabul edildi":             func(r *http.Response) error { r.StatusCode = 202; return nil },
		"yönlendirme":              func(r *http.Response) error { r.StatusCode = 307; return nil },
		"izlenen yönlendirme":      func(r *http.Response) error { r.Request.Response = &http.Response{StatusCode: 307}; return nil },
		"başka hedef":              func(r *http.Response) error { r.Request.URL.Host = "example.invalid"; return nil },
		"belirsiz gönderim":        func(*http.Response) error { return errors.New("gizli") },
		"süre aşımı":               func(*http.Response) error { return context.DeadlineExceeded },
		"büyük yanıt": func(r *http.Response) error {
			govdeyiDegistir(t, r, func(s string) string { return s + strings.Repeat(" ", enBuyukYanit) })
			r.ContentLength = -1
			return nil
		},
		"kesik yanıt": func(r *http.Response) error { r.ContentLength++; return nil },
	} {
		t.Run(ad, func(t *testing.T) {
			y := yeniProva()
			y.yanitiBoz = boz
			y.durmali(t, "kayıt")
			if len(y.toparlanan) > 0 {
				t.Fatalf("numarası bilinmeyen kayda yazıldı: %v", y.toparlanan)
			}
		})
	}
	t.Run("kayıt sırasında plan eskidi", func(t *testing.T) {
		y := yeniProva()
		y.yanitiBoz = func(r *http.Response) error {
			if r.Request.Method == "POST" && len(y.toparlanan) == 0 {
				y.an = y.an.Add(politika.EnUzunPlanOmru)
			}
			return nil
		}
		y.durmali(t, "kayıt")
	})
}

// Okuma yinelenebilir: tek bir kötü yanıt yayını durdurmaz, düzelmeyen yanıt süre dolunca durdurur.
func TestDurumOkumasiYinelenir(t *testing.T) {
	for ad, boz := range map[string]func(*http.Response) error{
		"ağ kesintisi":  func(*http.Response) error { return errors.New("gizli") },
		"sunucu hatası": func(r *http.Response) error { r.StatusCode = 502; return nil },
		"ikinci sayfa": func(r *http.Response) error {
			r.Header.Add("Link", "")
			r.Header.Add("Link", `<`+provaKaydi+`/statuses?page=2>; rel="next"`)
			return nil
		},
	} {
		for _, kalici := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s kalıcı=%t", ad, kalici), func(t *testing.T) {
				y := yeniProva()
				n := 0
				y.yanitiBoz = func(r *http.Response) error {
					if r.Request.Method != "GET" {
						return nil
					}
					if n++; kalici || n%2 == 1 {
						return boz(r)
					}
					return nil
				}
				if kalici {
					y.durmali(t, "kayıt")
				} else if _, err := y.calistir(t); err != nil {
					t.Fatalf("geçici okuma hatası yayını durdurdu: %v", err)
				}
			})
		}
	}
}

func TestMakineDurumlari(t *testing.T) {
	t.Run("okunabilir rapor makine durumu değildir", func(t *testing.T) {
		y := yeniProva()
		y.hazirlik.Aciklama = rapor.DurumAciklamasi(rapor.Yeni("hazirlik", "", rapor.Gecti, "hazırlık tamam"))
		y.durmali(t, "kayıt")
	})
	t.Run("liste bir an eskiyi gösterdi", func(t *testing.T) {
		y := yeniProva()
		y.kilitte = true
		once, sonra := 0, 0
		y.yanitiBoz = func(r *http.Response) error {
			if r.Request.Method != "GET" {
				return nil
			}
			// Hazırlıktan sonra bir okumada yalnız bekleme, bildirimden sonra bir okumada yalnız hazırlık görünür.
			if y.bildirim == nil {
				if once++; once == 2 {
					durumlariDegistir(t, r, func(d []durumYaniti) []durumYaniti { return d[1:] })
				}
			} else if sonra++; sonra == 1 {
				durumlariDegistir(t, r, func(d []durumYaniti) []durumYaniti { return d[2:] })
			}
			return nil
		}
		if _, err := y.calistir(t); err != nil || once < 4 || sonra < 2 {
			t.Fatalf("gecikmeli liste hata sayıldı: %v", err)
		}
	})
	t.Run("hazırlığı iki ayrı ajan yazdı", func(t *testing.T) {
		y := yeniProva()
		y.kilitte = true
		y.yanitiBoz = func(r *http.Response) error {
			if r.Request.Method == "GET" {
				durumlariDegistir(t, r, func(d []durumYaniti) []durumYaniti { d[1].Olusturan.ID++; return d })
			}
			return nil
		}
		y.durmali(t, "kayıt")
	})

	kuyruk := func(d []durumYaniti) durumYaniti {
		q := d[0]
		q.ID, q.Durum, q.Aciklama = 110, "queued", "kilit: BEKLE — ortak kilit bekleniyor"
		return q
	}
	t.Run("terfiden sonra kilit bekleyip bitirdi", func(t *testing.T) {
		y := yeniProva()
		y.sonucGec = time.Hour
		y.yanitiBoz = func(r *http.Response) error {
			if y.bildirim != nil && r.Request.Method == "GET" {
				durumlariDegistir(t, r, func(d []durumYaniti) []durumYaniti {
					q := kuyruk(d)
					q.Olusturan, q.Olusturma = ajanBot, y.bildirim.Olusturma
					return slices.Insert(d, len(d)-2, q)
				})
			}
			return nil
		}
		if _, err := y.calistir(t); err != nil {
			t.Fatalf("kilit beklemesi hata sayıldı: %v", err)
		}
	})
	for ad, boz := range map[string]func([]durumYaniti) []durumYaniti{
		"iki bekleme": func(d []durumYaniti) []durumYaniti {
			q := kuyruk(d)
			q.ID++
			return slices.Insert(d, 1, q, kuyruk(d))
		},
		"beklemeyi başkası yazdı": func(d []durumYaniti) []durumYaniti {
			q := kuyruk(d)
			q.Olusturan = d[1].Olusturan
			return slices.Insert(d, 1, q)
		},
		"sonuçtan sonra bekleme": func(d []durumYaniti) []durumYaniti { return slices.Insert(d, 0, kuyruk(d)) },
		"terfi kayıp":            func(d []durumYaniti) []durumYaniti { return []durumYaniti{d[0], d[2]} },
		"önce başarı":            func(d []durumYaniti) []durumYaniti { d[0], d[1] = d[1], d[0]; return d },
		"ikinci başarı":          func(d []durumYaniti) []durumYaniti { return append(d, d[0]) },
		"kimlik tekrarı":         func(d []durumYaniti) []durumYaniti { d[0].ID = d[1].ID; return d },
		"başka ajan":             func(d []durumYaniti) []durumYaniti { d[0].Olusturan.ID++; return d },
		"başka kayıt":            func(d []durumYaniti) []durumYaniti { d[0].Kayit += "/başka"; return d },
		"başka ortam":            func(d []durumYaniti) []durumYaniti { d[0].Ortam = "başka"; return d },
		"başka adres":            func(d []durumYaniti) []durumYaniti { d[0].URL = provaKaydi + "/statuses/102"; return d },
		"terfi değişti":          func(d []durumYaniti) []durumYaniti { d[1].ID++; return d },
		"hazırlık değişti":       func(d []durumYaniti) []durumYaniti { d[2].ID++; return d },
		"başarı eskide":          func(d []durumYaniti) []durumYaniti { d[0].Olusturma = d[0].Olusturma.Add(-time.Second); return d },
	} {
		t.Run(ad, func(t *testing.T) {
			y := yeniProva()
			y.yanitiBoz = func(r *http.Response) error {
				if y.bildirim != nil && r.Request.Method == "GET" {
					durumlariDegistir(t, r, boz)
				}
				return nil
			}
			y.durmali(t, "kayıt", "PR", "squash", "bildir")
			if slices.Contains(y.toparlanan, "kayıt") {
				t.Fatal("terfi bildirildikten sonra kaydı ajan kapatır")
			}
		})
	}
}

// Yanıtı gelmeyen bildirim önce listede aranır. Yazılmışsa bir daha yazılmaz, yazılmamışsa yinelenir.
func TestBildirimYanitsiz(t *testing.T) {
	for ad, boz := range map[string]func(*http.Response) error{
		"ağ kesintisi": func(*http.Response) error { return errors.New("gizli") },
		"yönlendirme":  func(r *http.Response) error { r.StatusCode = 308; return nil },
	} {
		t.Run(ad, func(t *testing.T) {
			y := yeniProva()
			y.yanitiBoz = func(r *http.Response) error {
				if y.bildirim != nil && r.Request.Method == "POST" {
					return boz(r)
				}
				return nil
			}
			if s, err := y.calistir(t); err != nil || s.Evre != EvreYayinda || !slices.Equal(y.yazilan, []string{"kayıt", "PR", "squash", "bildir", "sürüm"}) {
				t.Fatalf("yazılmış bildirim bulunamadı, %v: %v", y.yazilan, err)
			}
		})
	}
	t.Run("GitHub'a ulaşmadı", func(t *testing.T) {
		y := yeniProva()
		y.bildirimiYut = 2
		if _, err := y.calistir(t); err != nil || !slices.Equal(y.yazilan, []string{"kayıt", "PR", "squash", "bildir", "bildir", "bildir", "sürüm"}) {
			t.Fatalf("%v: %v", y.yazilan, err)
		}
	})
	t.Run("listede başkasının bildirimi var", func(t *testing.T) {
		y := yeniProva()
		y.yanitiBoz = func(r *http.Response) error {
			switch {
			case y.bildirim == nil:
				return nil
			case r.Request.Method == "POST":
				return errors.New("gizli")
			}
			durumlariDegistir(t, r, func(d []durumYaniti) []durumYaniti { d[1].Olusturan.ID++; return d })
			return nil
		}
		y.durmali(t, "kayıt", "PR", "squash", "bildir")
	})
	t.Run("başka metin yazıldı", func(t *testing.T) {
		y := yeniProva()
		y.yanitiBoz = func(r *http.Response) error {
			if y.bildirim != nil && r.Request.Method == "POST" {
				govdeyiDegistir(t, r, func(s string) string { return strings.Replace(s, "terfi tamam", "hazırlık tamam", 1) })
			}
			return nil
		}
		y.durmali(t, "kayıt", "PR", "squash", "bildir")
	})
}

// İptal edilen koşu yeni yazım yapmaz. Ajana terfi bildirilmediyse kaydı yine de kapatır.
func TestYayinIptal(t *testing.T) {
	for asama, kapanir := range map[string]bool{"kayıt": true, "PR": true, "squash": true, "bildir": false} {
		t.Run(asama, func(t *testing.T) {
			g, y := gercekIstek(), yeniProva()
			ctx, iptal := context.WithCancel(t.Context())
			defer iptal()
			c := hazir(t, g)
			_, err := Yayinla(ctx, g, okuma(ornek), c.Plan, c.Ozet, c.KanitOzeti, iptalci{y, asama, iptal})
			if err == nil || y.yazilan[len(y.yazilan)-1] != asama || slices.Contains(y.toparlanan, "kayıt") != kapanir {
				t.Fatalf("yazılan %v, toparlanan %v: %v", y.yazilan, y.toparlanan, err)
			}
		})
	}
}

// iptalci belirtilen yazımdan sonraki ilk beklemede ya da okumada koşuyu iptal eder.
type iptalci struct {
	*bellekteYayin
	asama string
	iptal func()
}

func (i iptalci) dene() {
	if n := len(i.yazilan); n > 0 && i.yazilan[n-1] == i.asama {
		i.iptal()
	}
}

func (i iptalci) DurumlariOku(ctx context.Context, id int64) (*http.Response, error) {
	i.dene()
	return i.bellekteYayin.DurumlariOku(ctx, id)
}

func (i iptalci) PRDurumu(ctx context.Context, no int) (YayinPR, error) {
	i.dene()
	return i.bellekteYayin.PRDurumu(ctx, no)
}

func (i iptalci) Kosular(ctx context.Context, sha string) ([]imaj.Kosu, error) {
	i.dene()
	return i.bellekteYayin.Kosular(ctx, sha)
}
