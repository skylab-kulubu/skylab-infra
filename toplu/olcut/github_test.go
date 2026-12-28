package olcut

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

type sahte struct {
	*testing.T
	kayitlar []map[string]any
	durumlar map[int64][]map[string]any
	yayinlar map[string]map[string]any // dal → yayın PR'ı
	prlar    map[string]string         // no → birleşme anı
	issuelar []map[string]any
	yazilan  []string
}

func bot(ad string) map[string]any { return map[string]any{"login": ad, "type": "Bot", "id": 1} }

func (s *sahte) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	cevap := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	if r.Header.Get("Authorization") != "Bearer belirtec" {
		s.Error("belirteç gönderilmedi")
	}
	const depo = "/repos/" + politika.TamDepo
	const urun = "/repos/" + politika.Sahip + "/skymail-frontend/pulls"
	q := r.URL.Query()
	var id int64
	switch {
	case r.Method != http.MethodGet:
		b, _ := io.ReadAll(r.Body)
		s.yazilan = append(s.yazilan, r.Method+" "+strings.TrimPrefix(r.URL.Path, depo)+" "+string(b))
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
		}
		cevap(map[string]any{})
	case r.URL.Path == depo+"/deployments":
		if q.Get("task") != "deploy:toplu" {
			s.Errorf("süzgeç %q", q.Get("task"))
		}
		cevap(sayfala(s.kayitlar, q.Get("page")))
	case r.URL.Path == depo+"/issues":
		if q.Get("creator") != issueYazan || q.Get("state") != "all" {
			s.Errorf("issue süzgeci %q", r.URL.RawQuery)
		}
		cevap(sayfala(s.issuelar, q.Get("page")))
	case r.URL.Path == urun:
		l := []any{}
		if p := s.yayinlar[strings.TrimPrefix(q.Get("head"), politika.Sahip+":")]; p != nil {
			l = append(l, p)
		}
		cevap(l)
	case strings.HasPrefix(r.URL.Path, urun+"/"):
		no := strings.TrimPrefix(r.URL.Path, urun+"/")
		cevap(map[string]any{"number": json.Number(no), "merged_at": s.prlar[no], "base": map[string]any{"ref": "main"}})
	default:
		if n, _ := fmt.Sscanf(r.URL.Path, depo+"/deployments/%d/statuses", &id); n != 1 {
			s.Errorf("beklenmeyen istek %s", r.URL.Path)
		}
		cevap(s.durumlar[id])
	}
}

func sayfala(l []map[string]any, sayfa string) []map[string]any {
	n := 0
	fmt.Sscan(sayfa, &n)
	bas := min((n-1)*sayfaBoyu, len(l))
	return append([]map[string]any{}, l[bas:min(bas+sayfaBoyu, len(l))]...)
}

func (s *sahte) istemci() *Istemci {
	srv := httptest.NewServer(s)
	s.Cleanup(srv.Close)
	i := Yeni("belirtec")
	i.Taban = srv.URL
	return i
}

// ekle en yeni kaydı listenin başına koyar. durumlar eskiden yeniye "yazan|durum|açıklama" satırlarıdır, dakikada bir.
func (s *sahte) ekle(id int64, acilis time.Time, durumlar ...string) map[string]any {
	d := map[string]any{"id": id, "environment": "production", "task": "deploy:toplu", "creator": bot(politika.YayinBot), "created_at": acilis,
		"payload": map[string]any{"surum": 1, "kosu": id * 10, "deneme": 1}}
	s.kayitlar = append([]map[string]any{d}, s.kayitlar...)
	for i, x := range durumlar {
		p := strings.SplitN(x, "|", 3)
		s.durumlar[id] = append([]map[string]any{{"creator": bot(p[0]), "state": p[1], "description": p[2],
			"created_at": acilis.Add(time.Duration(i+1) * time.Minute)}}, s.durumlar[id]...)
	}
	return d
}

func (s *sahte) yayinla(id int64, baslik, kaynak string, nolar ...int) map[string]any {
	dal := fmt.Sprintf("release/toplu-%d-1-1", id*10)
	g := "Kaynak " + kaynak + " (main), ağaç x; önceki production y.\n\n"
	for _, n := range nolar {
		g += fmt.Sprintf("- #%d\n", n)
	}
	p := map[string]any{"number": 1000 + id, "title": baslik, "body": g + "\nGöç yok.\n", "merged_at": "2026-12-22T08:00:00Z",
		"user": bot(politika.YayinBot), "base": map[string]any{"ref": "production"}, "head": map[string]any{"ref": dal}}
	s.yayinlar[dal] = p
	return p
}

func yeniSahte(t *testing.T) *sahte {
	return &sahte{T: t, durumlar: map[int64][]map[string]any{}, yayinlar: map[string]map[string]any{},
		prlar: map[string]string{"7": "2026-12-22T07:00:00Z", "8": "2026-12-22T07:30:00Z"}}
}

const (
	hazirDurumu = politika.AjanBot + "|in_progress|" + github.HazirlikTamam
	terfiDurumu = politika.YayinBot + "|in_progress|" + github.TerfiTamam
)

func ajanSonucu(durum, neden string) string {
	s := rapor.Kaldi
	if durum == "success" {
		s = rapor.Gecti
	}
	return politika.AjanBot + "|" + durum + "|" + rapor.DurumAciklamasi(rapor.Yeni("yayin", "", s, neden))
}

func TestOku(t *testing.T) {
	s := yeniSahte(t)
	bas := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	s.ekle(1, bas.AddDate(-1, 0, 0), hazirDurumu, terfiDurumu, ajanSonucu("success", "eski"))
	s.ekle(2, bas, politika.YayinBot+"|failure|toplu yayın durdu, production dalı değişmedi") // Gölge.
	s.ekle(3, bas)["creator"] = map[string]any{"login": "biri", "type": "User"}
	s.ekle(4, bas, hazirDurumu, politika.YayinBot+"|failure|toplu yayın durdu, production dalı ilerledi, sunucuya bildirilmedi",
		ajanSonucu("failure", "toplu yayın durdu"))
	s.yayinla(4, "Yayın: main (aaaaaaa) production'a — skymail-frontend #7 (toplu 40)", kaynakA, 7)
	s.ekle(5, bas, hazirDurumu, "biri|success|x", terfiDurumu, politika.AjanBot+"|queued|x", ajanSonucu("success", "1 ürün yayında ve doğrulandı"))
	s.yayinla(5, "Yayın: main (aaaaaaa) production'a — skymail-frontend #7 #8 (toplu 50)", kaynakA, 7, 8)
	s.ekle(6, bas, hazirDurumu, terfiDurumu)
	s.yayinla(6, "Geri alma: main (bbbbbbb) production'a — skymail-frontend #8 (toplu 60)", kaynakB, 8)
	s.ekle(7, bas, hazirDurumu)
	// Terfi bildirilmeden kapanan kayıt, ajan başarı yazsa da hattın dağıtımı değildir.
	s.ekle(8, bas, hazirDurumu, politika.YayinBot+"|in_progress|başka", ajanSonucu("success", "elle kurtarıldı (tamamlandi)"))

	l, err := s.istemci().Oku(context.Background(), bas.AddDate(0, 0, 7))
	if err != nil {
		t.Fatal(err)
	}
	var ozet []string
	for _, k := range l {
		ozet = append(ozet, fmt.Sprintf("%d hal=%d geri=%v terfi=%d sonuc=%d pr=%d", k.ID, k.Hal, k.GeriAl, dakika(k.Terfi, bas), dakika(k.Sonuc, bas), len(k.PRlar)))
	}
	bekle := []string{
		fmt.Sprintf("8 hal=%d geri=false terfi=0 sonuc=3 pr=0", Durdu),
		fmt.Sprintf("7 hal=%d geri=false terfi=0 sonuc=0 pr=0", Surec),
		fmt.Sprintf("6 hal=%d geri=true terfi=2 sonuc=0 pr=0", Surec),
		fmt.Sprintf("5 hal=%d geri=false terfi=3 sonuc=5 pr=2", Yayinda),
		fmt.Sprintf("4 hal=%d geri=false terfi=0 sonuc=2 pr=1", Durdu),
	}
	if strings.Join(ozet, "\n") != strings.Join(bekle, "\n") {
		t.Errorf("okunan:\n%s\nbeklenen:\n%s", strings.Join(ozet, "\n"), strings.Join(bekle, "\n"))
	}
	if l[3].Kaynak != kaynakA || !l[3].PRlar[1].Birlesme.Equal(time.Date(2026, 12, 22, 7, 30, 0, 0, time.UTC)) {
		t.Errorf("kaynak ya da birleşme anı yanlış: %+v", l[3])
	}
}

func dakika(t, bas time.Time) int {
	if t.IsZero() {
		return 0
	}
	return int(t.Sub(bas).Minutes())
}

func TestSonucHalleri(t *testing.T) {
	for _, x := range []struct {
		durum, neden string
		hal          Hal
	}{
		{"success", "1 ürün yayında ve doğrulandı", Yayinda},
		{"success", "elle kurtarıldı (" + gunluk.KurtarmaTamamlandi + ")", ElleTamamlandi},
		{"failure", "elle kurtarıldı (" + gunluk.KurtarmaGeriDonuldu + ")", ElleGeriDonuldu},
		{"failure", "geri alındı; neden: site sağlıklı değil", GeriDondu},
		{"failure", "geri dönüş tamamlanamadı: süre doldu; yayın yarım kaldı, kurtarma gerekir", Kirik},
		{"failure", "hazırlığın ya da planın süresi doldu; terfi edilen imaj sunucuya yazılmadı", Kirik},
	} {
		// Eski ajanların GitHub'da duran kayıtları da sayılır: yazdıkları metin burada elle tutulur, bugünkü koddan üretilmez.
		eski := politika.AjanBot + "|" + x.durum + "|yayin: " + map[string]string{"success": "GEÇTİ", "failure": "KALDI"}[x.durum] + " — " + x.neden
		for ad, durum := range map[string]string{"eski": eski, "bugünkü": ajanSonucu(x.durum, x.neden)} {
			s := yeniSahte(t)
			s.ekle(1, time.Now().Add(-time.Hour), hazirDurumu, terfiDurumu, durum)
			s.yayinla(1, "Yayın: main (aaaaaaa) production'a", kaynakA, 7)
			l, err := s.istemci().Oku(context.Background(), time.Now())
			if err != nil || len(l) != 1 || l[0].Hal != x.hal {
				t.Errorf("%s kayıt, %s %q: %+v, %v", ad, x.durum, x.neden, l, err)
			}
		}
	}
}

// Anlaşılamayan kayıt atlanmaz, hesap durur.
func TestOkuDurur(t *testing.T) {
	simdi := time.Now()
	for ad, boz := range map[string]func(*sahte, map[string]any, map[string]any){
		"PR yok":               func(s *sahte, _, _ map[string]any) { clear(s.yayinlar) },
		"PR birleşmemiş":       func(_ *sahte, _, p map[string]any) { p["merged_at"] = nil },
		"PR başkasının":        func(_ *sahte, _, p map[string]any) { p["user"] = map[string]any{"login": "biri", "type": "User"} },
		"başlık yabancı":       func(_ *sahte, _, p map[string]any) { p["title"] = "x" },
		"kaynak yok":           func(_ *sahte, _, p map[string]any) { p["body"] = "- #7\n" },
		"liste yok":            func(_ *sahte, _, p map[string]any) { p["body"] = "Kaynak " + kaynakA + " (main)" },
		"yük bozuk":            func(_ *sahte, d, _ map[string]any) { d["payload"] = "x" },
		"PR main'de yok":       func(s *sahte, _, _ map[string]any) { delete(s.prlar, "7") },
		"sayfa sınırı":         func(s *sahte, d, _ map[string]any) { s.kayitlar = tekrar(d, enCokSayfa*sayfaBoyu) },
		"terfi metni değişmiş": func(s *sahte, _, _ map[string]any) { s.durumlar[1][1]["description"] = "terfi bitti" },
		"durum okunamadı":      func(s *sahte, _, _ map[string]any) { s.durumlar[1][0]["created_at"] = "x" },
	} {
		s := yeniSahte(t)
		d := s.ekle(1, simdi.Add(-time.Hour), hazirDurumu, terfiDurumu, ajanSonucu("success", "x"))
		boz(s, d, s.yayinla(1, "Yayın: main (aaaaaaa) production'a", kaynakA, 7))
		if l, err := s.istemci().Oku(context.Background(), simdi); err == nil {
			t.Errorf("%s: hata beklenirdi, %+v", ad, l)
		}
	}
}

func tekrar(d map[string]any, n int) (l []map[string]any) {
	baska := map[string]any{"environment": "plan", "task": "plan", "created_at": d["created_at"]}
	for range n {
		l = append(l, baska)
	}
	return l
}

func TestIkinciSayfa(t *testing.T) {
	s := yeniSahte(t)
	simdi := time.Now()
	d := s.ekle(1, simdi.Add(-time.Hour), hazirDurumu)
	s.kayitlar = append(tekrar(d, sayfaBoyu), d)
	if l, err := s.istemci().Oku(context.Background(), simdi); err != nil || len(l) != 1 {
		t.Errorf("%+v, %v", l, err)
	}
}

func TestYaz(t *testing.T) {
	metin := isaret + "\nyeni"
	bizim := map[string]any{"number": 12, "body": isaret + "\neski", "user": bot(issueYazan)}
	for ad, x := range map[string]struct {
		issuelar []map[string]any
		bekle    string
	}{
		"yok":        {nil, "POST /issues "},
		"var":        {[]map[string]any{{"number": 3, "body": "başka", "user": bot(issueYazan)}, bizim}, "PATCH /issues/12 "},
		"kapatılmış": {[]map[string]any{{"number": 12, "state": "closed", "body": isaret, "user": bot(issueYazan)}}, "PATCH /issues/12 "},
		"yabancı":    {[]map[string]any{{"number": 4, "body": isaret, "user": map[string]any{"login": "biri", "type": "User"}}}, "POST /issues "},
		"başka bot":  {[]map[string]any{{"number": 6, "body": isaret, "user": bot("biri[bot]")}}, "POST /issues "},
		"PR":         {[]map[string]any{{"number": 5, "body": isaret, "user": bot(issueYazan), "pull_request": map[string]any{}}}, "POST /issues "},
		"2. sayfa":   {append(tekrar(map[string]any{"created_at": time.Now()}, sayfaBoyu), bizim), "PATCH /issues/12 "},
	} {
		s := yeniSahte(t)
		s.issuelar = x.issuelar
		if err := s.istemci().Yaz(context.Background(), metin); err != nil {
			t.Fatalf("%s: %v", ad, err)
		}
		if len(s.yazilan) != 1 || !strings.HasPrefix(s.yazilan[0], x.bekle) || !strings.Contains(s.yazilan[0], "yeni") ||
			strings.HasPrefix(x.bekle, "PATCH") != strings.Contains(s.yazilan[0], `"state":"open"`) {
			t.Errorf("%s: %q", ad, s.yazilan)
		}
	}
}

// Kayıtları yazan kodun metinleri değişirse ölçüm sessizce yanlış çıkmasın.
func TestYazanKodlaAyniMetinler(t *testing.T) {
	for dosya, metinler := range map[string][]string{
		"../../agent/ajan/canli.go":    {`urunGeriAlindi = "` + geriAlindi + `"`, `return "` + elleKurtarildi + `" + sonuc + ")"`, `rapor.Yeni(metin.adim, "", rapor.Kaldi, neden)`},
		"../../agent/ajan/ayar.go":     {`m.adim, m.kontrol, m.posta = "yayin", `},
		"../../agent/uygula/uygula.go": {`neden := "` + geriAlindi + `"`},
		"../akis/yayin.go": {`ne := "Yayın"`, `ne = "Geri alma"`, `"%s: main (`, `"- #%d\n"`, `"Kaynak %s (main), `,
			`"release/toplu-%d-%d-%d"`, `Gorev: "deploy:toplu"`},
	} {
		b, err := os.ReadFile(dosya)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range metinler {
			if !strings.Contains(string(b), m) {
				t.Errorf("%s içinde %s yok", dosya, m)
			}
		}
	}
	for _, u := range urunler {
		if _, ok := politika.UrunBul(u); !ok {
			t.Errorf("%s ajanın kataloğunda yok", u)
		}
	}
}
