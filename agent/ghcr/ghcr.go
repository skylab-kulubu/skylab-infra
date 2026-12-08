// Package ghcr, bir imaj etiketinin GHCR'daki dizin özetini kimliksiz okur. Ürün imajları herkese açıktır; ajan
// GHCR'a giriş yapmaz. Kayıt defterinin verdiği kısa ömürlü okuma belirteci yalnız o isteğin başlığında kullanılır.
package ghcr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Kabul edilen bildirim türleri: çok platformlu dizin önce (özet dizinin özetidir).
const kabul = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, " +
	"application/vnd.docker.distribution.manifest.v2+json, application/vnd.oci.image.manifest.v1+json"

var reOzet = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Istemci GHCR okuyucusudur. Taban testte değişir.
type Istemci struct {
	Taban string
	HTTP  *http.Client
}

// Ozet imajın (ghcr.io/<sahip>/<ad>) etiketinin dizin özetidir.
func (i *Istemci) Ozet(ctx context.Context, imaj, etiket string) (string, error) {
	ad, ok := strings.CutPrefix(imaj, "ghcr.io/")
	if !ok || ad == "" {
		return "", errors.New("imaj ghcr.io'da değil")
	}
	taban := i.Taban
	if taban == "" {
		taban = "https://ghcr.io"
	}
	h := i.HTTP
	if h == nil {
		h = &http.Client{Timeout: 20 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, taban+"/token?scope="+url.QueryEscape("repository:"+ad+":pull"), nil)
	if err != nil {
		return "", err
	}
	res, err := h.Do(req)
	if err != nil {
		return "", fmt.Errorf("GHCR belirteci alınamadı")
	}
	var b struct {
		Token string `json:"token"`
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&b)
	res.Body.Close()
	if err != nil || res.StatusCode != http.StatusOK || b.Token == "" {
		return "", fmt.Errorf("GHCR belirteci alınamadı (HTTP %d)", res.StatusCode)
	}
	req, err = http.NewRequestWithContext(ctx, http.MethodHead, taban+"/v2/"+ad+"/manifests/"+url.PathEscape(etiket), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+b.Token)
	req.Header.Set("Accept", kabul)
	res, err = h.Do(req)
	if err != nil {
		return "", fmt.Errorf("GHCR okunamadı")
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GHCR %s:%s okunamadı (HTTP %d)", ad, etiket, res.StatusCode)
	}
	o := res.Header.Get("Docker-Content-Digest")
	if !reOzet.MatchString(o) {
		return "", errors.New("GHCR özet başlığı biçimsiz")
	}
	return o, nil
}
