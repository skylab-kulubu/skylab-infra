package openbao

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestOpenBaoYonlendirmeIzlemez(t *testing.T) {
	var ikinci atomic.Int32
	hedef := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		ikinci.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer hedef.Close()
	for _, kod := range []int{301, 302, 303, 307, 308} {
		t.Run(fmt.Sprint(kod), func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", hedef.URL+"/hedef")
				if r.URL.Path == "/v1/kv/data/bozuk" {
					w.Header().Set("Location", "/hedef%zz")
				}
				w.WriteHeader(kod)
				fmt.Fprint(w, "ham-govde")
			}))
			defer s.Close()
			for _, h := range []*http.Client{nil, s.Client()} {
				i := &Istemci{Adres: s.URL, HTTP: h}
				ctx, tok := t.Context(), SabitToken("deneme")
				_, giris := i.Giris(ctx, "rol", "deneme")
				_, oku := i.KVOku(ctx, tok, "kv", "kayit")
				_, bozuk := i.KVOku(ctx, tok, "kv", "bozuk")
				i.Iptal(ctx, tok)
				for _, err := range []error{giris, oku, bozuk} {
					if err == nil || strings.Contains(err.Error(), "ham-govde") || strings.Contains(err.Error(), "/hedef") {
						t.Error("yönlendirme kabul edildi veya hata metninde yanıt bilgisi var")
					}
				}
				if ikinci.Load() != 0 || (h != nil && h.CheckRedirect != nil) {
					t.Error("ikinci uç çağrıldı veya paylaşılan istemci değiştirildi")
				}
			}
		})
	}
}

func TestGirisVeOkuma(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/auth/approle/login":
			var g map[string]string
			_ = json.NewDecoder(r.Body).Decode(&g)
			if g["role_id"] != "rol" || g["secret_id"] != "sir-123" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"auth":{"client_token":"hvs.gizlitoken"}}`))
		case "/v1/kv/ops/data/deployer/dokploy":
			if r.Header.Get("X-Vault-Token") != "hvs.gizlitoken" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte(`{"data":{"data":{"value":"dokploy-gizli"},"metadata":{"version":3}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer s.Close()
	i := &Istemci{Adres: s.URL}
	ctx := context.Background()
	tok, err := i.Giris(ctx, "rol", "sir-123")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{fmt.Sprintf("%v", tok), fmt.Sprintf("%+v", tok), fmt.Sprintf("%#v", tok)} {
		if strings.Contains(m, "gizlitoken") {
			t.Fatalf("token basıldı: %q", m)
		}
	}
	v, err := i.KVAlan(ctx, tok, "kv/ops", "deployer/dokploy", "value")
	if err != nil || v != "dokploy-gizli" {
		t.Fatalf("%q %v", v, err)
	}
	if _, err := i.KVAlan(ctx, tok, "kv/ops", "deployer/dokploy", "yok"); err == nil || strings.Contains(err.Error(), "dokploy-gizli") {
		t.Fatalf("eksik alan: %v", err)
	}
	if _, err := i.Giris(ctx, "rol", "yanlis"); err == nil || strings.Contains(err.Error(), "yanlis") {
		t.Fatalf("yanlış kimlik: %v", err)
	}
}

func TestKimlikDosyalari(t *testing.T) {
	d := t.TempDir()
	if _, _, err := Kimlik(""); err == nil {
		t.Fatal("dizinsiz kimlik")
	}
	_ = os.WriteFile(filepath.Join(d, "role_id"), []byte("rol\n"), 0o600)
	if _, _, err := Kimlik(d); err == nil {
		t.Fatal("secret_id yokken geçti")
	}
	_ = os.WriteFile(filepath.Join(d, "secret_id"), []byte("sir\n"), 0o600)
	r, s, err := Kimlik(d)
	if err != nil || r != "rol" || s != "sir" {
		t.Fatalf("%q %q %v", r, s, err)
	}
}
