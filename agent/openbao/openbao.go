// Package openbao, yayın ajanının OpenBao'dan sır okumasıdır: kendi AppRole kimliğiyle giriş yapar, kısa ömürlü
// token'la yalnız okur. Sırlar (GitHub App anahtarı, Dokploy anahtarı) yalnız bellekte tutulur; diske, ortama ya da
// günlüğe yazılmaz. AppRole kimliği systemd'nin LoadCredential'ıyla dosya olarak gelir (kurulum bilet 07).
package openbao

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/internal/kimlikli"
)

// Istemci OpenBao istemcisidir.
type Istemci struct {
	Adres string
	HTTP  *http.Client
}

// Token kısa ömürlü OpenBao token'ıdır; basıldığında değerini yazmaz.
type Token struct{ deger *string }

func (Token) String() string   { return "[gizli]" }
func (Token) GoString() string { return "[gizli]" }

// SabitToken bir dizeden token kurar: yalnız testler ve CI'daki geçici OpenBao içindir (sunucuda token yalnız
// Giris'ten gelir).
func SabitToken(s string) Token { return Token{deger: &s} }

// Basliga token'ı isteğin X-Vault-Token başlığına koyar (ajanın yerel vekili OpenTofu'nun isteklerine ekler; değer
// başka hiçbir yere çıkmaz). Boş token'da false döner.
func (t Token) Basliga(r *http.Request) bool {
	if t.deger == nil || *t.deger == "" {
		return false
	}
	r.Header.Set("X-Vault-Token", *t.deger)
	return true
}

func (i *Istemci) istek(ctx context.Context, yontem, yol string, govde []byte, tok Token) (*http.Response, error) {
	var r io.Reader
	if govde != nil {
		r = bytes.NewReader(govde)
	}
	req, err := http.NewRequestWithContext(ctx, yontem, strings.TrimSuffix(i.Adres, "/")+yol, r)
	if err != nil {
		return nil, err
	}
	if tok.deger != nil {
		req.Header.Set("X-Vault-Token", *tok.deger)
	}
	if govde != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	h := i.HTTP
	if h == nil {
		h = &http.Client{Timeout: 15 * time.Second}
	}
	res, err := kimlikli.Gonder(h, req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("OpenBao: %w", err)
	}
	return res, nil
}

// Giris AppRole ile giriş yapar. role_id ve secret_id yalnız istek gövdesinde gider.
func (i *Istemci) Giris(ctx context.Context, roleID, secretID string) (Token, error) {
	g, _ := json.Marshal(map[string]string{"role_id": roleID, "secret_id": secretID})
	res, err := i.istek(ctx, http.MethodPost, "/v1/auth/approle/login", g, Token{})
	if err != nil {
		return Token{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Token{}, fmt.Errorf("OpenBao AppRole girişi: HTTP %d", res.StatusCode)
	}
	var v struct {
		Auth struct {
			ClientToken string `json:"client_token"`
		} `json:"auth"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&v); err != nil || v.Auth.ClientToken == "" {
		return Token{}, errors.New("OpenBao AppRole girişi: yanıtta token yok")
	}
	t := v.Auth.ClientToken
	return Token{deger: &t}, nil
}

// KVOku KV v2 kaydının verisini (data.data) ham JSON olarak okur.
func (i *Istemci) KVOku(ctx context.Context, tok Token, mount, yol string) ([]byte, error) {
	res, err := i.istek(ctx, http.MethodGet, "/v1/"+strings.Trim(mount, "/")+"/data/"+strings.Trim(yol, "/"), nil, tok)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("OpenBao %s/%s: HTTP %d", mount, yol, res.StatusCode)
	}
	var v struct {
		Data struct {
			Data json.RawMessage `json:"data"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&v); err != nil || len(v.Data.Data) == 0 {
		return nil, fmt.Errorf("OpenBao %s/%s: veri yok", mount, yol)
	}
	return v.Data.Data, nil
}

// KVAlan KV kaydının tek bir dize alanını okur.
func (i *Istemci) KVAlan(ctx context.Context, tok Token, mount, yol, alan string) (string, error) {
	ham, err := i.KVOku(ctx, tok, mount, yol)
	if err != nil {
		return "", err
	}
	var m map[string]any
	if err := json.Unmarshal(ham, &m); err != nil {
		return "", fmt.Errorf("OpenBao %s/%s: nesne değil", mount, yol)
	}
	s, _ := m[alan].(string)
	if s == "" {
		return "", fmt.Errorf("OpenBao %s/%s: %s alanı yok", mount, yol, alan)
	}
	return s, nil
}

// Iptal token'ı süresinden önce bırakır (ajan dururken).
func (i *Istemci) Iptal(ctx context.Context, tok Token) {
	if tok.deger == nil {
		return
	}
	if res, err := i.istek(ctx, http.MethodPost, "/v1/auth/token/revoke-self", nil, tok); err == nil {
		res.Body.Close()
	}
}

// Kimlik systemd LoadCredential dizininden ($CREDENTIALS_DIRECTORY) role_id ve secret_id dosyalarını okur.
func Kimlik(dizin string) (roleID, secretID string, err error) {
	if dizin == "" {
		return "", "", errors.New("CREDENTIALS_DIRECTORY yok (AppRole kimliği LoadCredential ile gelmeli)")
	}
	oku := func(ad string) (string, error) {
		b, err := os.ReadFile(filepath.Join(dizin, ad))
		if err != nil {
			return "", fmt.Errorf("AppRole %s okunamadı", ad)
		}
		s := strings.TrimSpace(string(b))
		if s == "" {
			return "", fmt.Errorf("AppRole %s boş", ad)
		}
		return s, nil
	}
	if roleID, err = oku("role_id"); err != nil {
		return "", "", err
	}
	if secretID, err = oku("secret_id"); err != nil {
		return "", "", err
	}
	return roleID, secretID, nil
}
