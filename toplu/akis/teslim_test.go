package akis

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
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

// İstek sonucu belirsizse yazım tekrarlanmaz. PR açmak için tek başına
// HTTP başarı kodu veya bir numara yeterli değildir.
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
		{"eski", "12:10:00Z", "12:09:59Z"},
		{"gelecek", "12:10:00Z", "12:10:01Z"},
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

func (y *bellekteYayin) durmali(t *testing.T, yazilan ...string) {
	t.Helper()
	sonuc, err := y.calistir(t)
	if err == nil || sonuc != "" || !slices.Equal(y.yazilan, yazilan) || strings.Contains(err.Error(), "gizli") {
		t.Fatalf("beklenmeyen yazım veya sonuç, yazımlar %v", y.yazilan)
	}
}

func TestTeslimTekSefer(t *testing.T) {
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
		})
	}
	t.Run("kayıt sırasında plan eskidi", func(t *testing.T) {
		y := yeniProva()
		y.yanitiBoz = func(*http.Response) error { y.an = y.an.Add(politika.EnUzunPlanOmru); return nil }
		y.durmali(t, "kayıt")
	})
}

func TestTeslimYanitSinirlari(t *testing.T) {
	t.Run("ikinci Link sayfalama bildiriyor", func(t *testing.T) {
		y := yeniProva()
		y.yanitiBoz = func(r *http.Response) error {
			if r.Request.Method == "GET" {
				r.Header.Add("Link", "")
				r.Header.Add("Link", `<`+provaKaydi+`/statuses?page=2>; rel="next"`)
			}
			return nil
		}
		y.durmali(t, "kayıt")
	})
	t.Run("aynı saniyede istekten önce açılmış kayıt", func(t *testing.T) {
		y := yeniProva()
		y.an = y.an.Add(350 * time.Millisecond)
		y.yanitiBoz = func(r *http.Response) error {
			if r.Request.Method != "POST" {
				t.Fatal("istekten eski kayıt kabul edildi")
			}
			govdeyiDegistir(t, r, func(s string) string { return strings.Replace(s, "12:10:00Z", "12:10:00.100Z", 1) })
			return nil
		}
		y.durmali(t, "kayıt")
	})
}

func TestMakineDurumlari(t *testing.T) {
	t.Run("aynı saniye ve kuyruk", func(t *testing.T) {
		y := yeniProva()
		y.an = y.an.Add(350 * time.Millisecond)
		y.yanitiBoz = func(r *http.Response) error {
			if r.Request.Method == "GET" {
				govdeyiDegistir(t, r, func(s string) string {
					d := durumYaniti{ID: 100, Kayit: provaKaydi, DagitimDurumu: y.durumlar[0]}
					d.Durum, d.Aciklama = "queued", ""
					b, err := json.Marshal(d)
					if err != nil {
						t.Fatal(err)
					}
					return strings.TrimSuffix(s, "]") + "," + string(b) + "]"
				})
			}
			return nil
		}
		if sonuc, err := y.calistir(t); err != nil || sonuc != "GEÇTİ" {
			t.Fatalf("sıralı durumlar reddedildi: %v", err)
		}
	})
	t.Run("okunabilir rapor makine durumu değildir", func(t *testing.T) {
		y := yeniProva()
		y.durumlar[0].Aciklama = rapor.DurumAciklamasi(rapor.Yeni("hazirlik", "", rapor.Gecti, "hazırlık tamam"))
		y.durmali(t, "kayıt")
	})
	t.Run("imza denetimi sırasında hazırlık geri çekildi", func(t *testing.T) {
		y := yeniProva()
		y.imzaSonrasi = func(*yayinPR) { y.durumlar[0].Durum = "failure" }
		y.durmali(t, "kayıt", "PR")
	})

	kuyruk := func(d []durumYaniti) durumYaniti {
		q := d[0]
		q.ID, q.Durum, q.Aciklama = 110, "queued", "kilit: BEKLE — ortak kilit bekleniyor"
		return q
	}
	t.Run("terfiden sonra kilit bekleyip bitirdi", func(t *testing.T) {
		y := yeniProva()
		y.yanitiBoz = func(r *http.Response) error {
			if y.bildirim != nil && r.Request.Method == "GET" {
				durumlariDegistir(t, r, func(d []durumYaniti) []durumYaniti { return slices.Insert(d, 1, kuyruk(d)) })
			}
			return nil
		}
		if sonuc, err := y.calistir(t); err != nil || sonuc != "GEÇTİ" {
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
		})
	}
}

func TestBildirimTekSefer(t *testing.T) {
	for ad, boz := range map[string]func(*http.Response) error{
		"ağ kesintisi": func(*http.Response) error { return errors.New("gizli") },
		"yönlendirme":  func(r *http.Response) error { r.StatusCode = 308; return nil },
		"yanlış açıklama": func(r *http.Response) error {
			govdeyiDegistir(t, r, func(s string) string { return strings.Replace(s, "terfi tamam", "hazırlık tamam", 1) })
			return nil
		},
	} {
		t.Run(ad, func(t *testing.T) {
			y := yeniProva()
			y.yanitiBoz = func(r *http.Response) error {
				if y.bildirim == nil {
					return nil
				}
				if r.Request.Method != "POST" {
					t.Fatal("belirsiz bildirimden sonra başarı arandı")
				}
				return boz(r)
			}
			y.durmali(t, "kayıt", "PR", "squash", "bildir")
		})
	}
}

func TestTeslimIptal(t *testing.T) {
	for _, asama := range []string{"kayıt", "bildir"} {
		t.Run(asama, func(t *testing.T) {
			g, y := istek(), yeniProva()
			ctx, iptal := context.WithCancel(t.Context())
			defer iptal()
			y.yanitiBoz = func(r *http.Response) error {
				if ctx.Err() != nil {
					t.Fatal("iptalden sonra istek yapıldı")
				}
				if y.yazilan[len(y.yazilan)-1] == asama && r.Request.Method == "POST" {
					iptal()
				}
				return nil
			}
			sonuc, err := yayinProvasi(ctx, g, okuma(ornek), hazir(t, g), y.onay, y.yetkili, y)
			if err == nil || sonuc != "" || y.yazilan[len(y.yazilan)-1] != asama {
				t.Fatal("iptalden sonra yazım sürdü")
			}
		})
	}
}
