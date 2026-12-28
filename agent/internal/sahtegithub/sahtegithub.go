// Package sahtegithub yayın ajanının testlerindeki sahte GitHub'dır: GET yanıtlarını gerçek API'nin alan adlarıyla
// (ajanın tiplerinden bağımsız) verir, yapıt arşivini imzalı adres gibi başka bir yola yönlendirir ve yazım
// çağrılarını (GET dışı her istek; kurulum token'ı üretimi hariç) sayar. Yalnız testler içe aktarır.
package sahtegithub

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Sunucu sahte GitHub'dır.
type Sunucu struct {
	*httptest.Server
	t *testing.T

	mu sync.Mutex
	// Yanit: yol (sorgusuz) → GET yanıtı. Yoksa 404.
	Yanit map[string]any
	// Kod: yol → GET'te dönülecek HTTP kodu (ör. 500; geçici hata denemesi).
	Kod map[string]int
	// Dagitimlar: ortam → GET /repos/…/deployments?environment= yanıtı.
	Dagitimlar map[string][]any
	// Commitler: GET /repos/…/commits?sha=main listesi (sayfa başına 100).
	Commitler []any
	// Zip: yapıt kimliği → arşiv baytları.
	Zip map[int64][]byte
	// Arsiv: commit → depo arşivi (tar.gz) baytları (GET /repos/…/tarball/{sha}).
	Arsiv map[string][]byte
	// Jeton: beklenen kurulum token'ı (boşsa denetlenmez).
	Jeton string
	// TokenYaniti: POST /app/installations/{id}/access_tokens yanıtı; nil ise 404.
	TokenYaniti func(govde map[string]any) (int, any)

	// Yazimlar: GET dışı istekler ("POST /yol"), kurulum token'ı üretimi hariç; YazimGovdeleri gövdeleri.
	Yazimlar       []string
	YazimGovdeleri []string
	// TokenIstekleri: kurulum token'ı üretim isteklerinin gövdeleri.
	TokenIstekleri []map[string]any
	// IndirmeKimlikli: imzalı adrese Authorization başlığıyla gelinen istek sayısı (0 olmalı).
	IndirmeKimlikli int
}

// Yeni sahte GitHub'ı başlatır; test bitince kapanır.
func Yeni(t *testing.T) *Sunucu {
	t.Helper()
	s := &Sunucu{t: t, Yanit: map[string]any{}, Kod: map[string]int{}, Dagitimlar: map[string][]any{}, Zip: map[int64][]byte{},
		Arsiv: map[string][]byte{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.isle))
	t.Cleanup(s.Close)
	return s
}

// YazimSayisi GET dışı (token üretimi hariç) istek sayısıdır.
func (s *Sunucu) YazimSayisi() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.Yazimlar)
}

func (s *Sunucu) isle(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	yol := r.URL.Path
	if strings.HasPrefix(yol, "/indir-arsiv/") {
		if r.Header.Get("Authorization") != "" {
			s.IndirmeKimlikli++
		}
		b, ok := s.Arsiv[strings.TrimPrefix(yol, "/indir-arsiv/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
		return
	}
	if strings.HasPrefix(yol, "/indir/") {
		if r.Header.Get("Authorization") != "" {
			s.IndirmeKimlikli++
		}
		id, _ := strconv.ParseInt(strings.TrimPrefix(yol, "/indir/"), 10, 64)
		b, ok := s.Zip[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
		return
	}
	if r.Method == http.MethodPost && strings.HasPrefix(yol, "/app/installations/") && strings.HasSuffix(yol, "/access_tokens") {
		var g map[string]any
		_ = json.NewDecoder(r.Body).Decode(&g)
		s.TokenIstekleri = append(s.TokenIstekleri, g)
		if s.TokenYaniti == nil {
			http.NotFound(w, r)
			return
		}
		kod, y := s.TokenYaniti(g)
		w.WriteHeader(kod)
		_ = json.NewEncoder(w).Encode(y)
		return
	}
	if s.Jeton != "" && r.Header.Get("Authorization") != "Bearer "+s.Jeton {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodGet {
		g, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		s.Yazimlar = append(s.Yazimlar, r.Method+" "+yol)
		s.YazimGovdeleri = append(s.YazimGovdeleri, string(g))
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
		}
		_, _ = w.Write([]byte("{}"))
		return
	}
	if k, ok := s.Kod[yol]; ok {
		w.WriteHeader(k)
		return
	}
	switch {
	case strings.HasSuffix(yol, "/deployments") && r.URL.Query().Has("environment"):
		d := s.Dagitimlar[r.URL.Query().Get("environment")]
		if d == nil {
			d = []any{}
		}
		_ = json.NewEncoder(w).Encode(d)
		return
	case strings.HasSuffix(yol, "/commits"):
		sayfa, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if sayfa < 1 {
			sayfa = 1
		}
		bas, son := (sayfa-1)*100, sayfa*100
		if bas > len(s.Commitler) {
			bas = len(s.Commitler)
		}
		if son > len(s.Commitler) {
			son = len(s.Commitler)
		}
		_ = json.NewEncoder(w).Encode(s.Commitler[bas:son])
		return
	case strings.Contains(yol, "/tarball/"):
		w.Header().Set("Location", s.URL+"/indir-arsiv/"+yol[strings.LastIndex(yol, "/")+1:])
		w.WriteHeader(http.StatusFound)
		return
	case strings.HasSuffix(yol, "/zip") && strings.Contains(yol, "/actions/artifacts/"):
		id := strings.TrimSuffix(yol[strings.LastIndex(yol, "/artifacts/")+len("/artifacts/"):], "/zip")
		w.Header().Set("Location", s.URL+"/indir/"+id)
		w.WriteHeader(http.StatusFound)
		return
	}
	y, ok := s.Yanit[yol]
	if !ok {
		http.NotFound(w, r)
		return
	}
	_ = json.NewEncoder(w).Encode(y)
}

// Zip dosya adı → içerik eşlemesinden bir zip arşivi kurar (sıra: verilen adlar).
func Zip(t *testing.T, adlar []string, icerik map[string][]byte) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, ad := range adlar {
		f, err := z.Create(ad)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(icerik[ad]); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// Commit commit listesi satırıdır.
func Commit(sha string, ebeveynler ...string) map[string]any {
	var p []any
	for _, e := range ebeveynler {
		p = append(p, map[string]any{"sha": e})
	}
	if p == nil {
		p = []any{}
	}
	return map[string]any{"sha": sha, "parents": p}
}

// SHA sayıdan 40 haneli sahte commit kimliği üretir.
func SHA(n int) string { return fmt.Sprintf("%040x", n) }
