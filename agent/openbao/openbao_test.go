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
	"testing"
)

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
