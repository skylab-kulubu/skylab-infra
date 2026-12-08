// Package github, yayın ajanının GitHub ile konuştuğu katmandır: App kimliğiyle bir saatlik kurulum token'ı alır
// (yalnız bellekte) ve platform deposunu okur. Hata iletileri yanıt gövdesi, token ya da başlık taşımaz; yalnız
// yöntem, yol ve HTTP kodu. Ağ hatası ayrıntısı (adres, bağlantı noktası) iç günlükte kalabilir; GitHub'a giden
// özetlere yalnız HataSinifi gider.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// Varsayılan uç ve sınırlar.
const (
	VarsayilanTaban = "https://api.github.com"
	enCokGovde      = 8 << 20
	istekSuresi     = 30 * time.Second
)

// JetonKaynagi her istekte geçerli bir kurulum token'ı verir (Uygulama; testte sabit).
type JetonKaynagi interface {
	Jeton(ctx context.Context) (string, error)
}

// SabitJeton testler ve elle denemeler içindir.
type SabitJeton string

// Jeton sabit değeri döner.
func (s SabitJeton) Jeton(context.Context) (string, error) { return string(s), nil }

// HTTPHatasi beklenmeyen bir HTTP kodudur. Gövde taşımaz.
type HTTPHatasi struct {
	Yontem string
	Yol    string
	Kod    int
}

func (h *HTTPHatasi) Error() string { return fmt.Sprintf("%s %s: HTTP %d", h.Yontem, h.Yol, h.Kod) }

// YokMu hatanın kaynağın olmadığını (404) söyleyip söylemediğidir; başka her hata geçicidir (yeniden denenir).
func YokMu(err error) bool {
	var h *HTTPHatasi
	return errors.As(err, &h) && h.Kod == http.StatusNotFound
}

// GittiMi hatanın kaynağın kalıcı olarak gittiğini (410; ör. süresi dolmuş yapıt) söyleyip söylemediğidir.
func GittiMi(err error) bool {
	var h *HTTPHatasi
	return errors.As(err, &h) && h.Kod == http.StatusGone
}

// HataSinifi bir hatanın, public depoya yazılabilecek sabit sınıfıdır: adres, yol, gövde ya da değer taşımaz.
func HataSinifi(err error) string {
	var h *HTTPHatasi
	switch {
	case err == nil:
		return "yok"
	case errors.As(err, &h):
		switch {
		case h.Kod == http.StatusTooManyRequests:
			return "github-sinir"
		case h.Kod == http.StatusUnauthorized || h.Kod == http.StatusForbidden:
			return "github-yetki"
		case h.Kod == http.StatusNotFound || h.Kod == http.StatusGone:
			return "github-yok"
		case h.Kod >= 500:
			return "github-sunucu"
		default:
			return "github-istek"
		}
	case errors.Is(err, context.DeadlineExceeded):
		return "zaman-asimi"
	case errors.Is(err, ErrYapitBicimi):
		return "yapit-bicimi"
	}
	var ne net.Error
	if errors.As(err, &ne) {
		if ne.Timeout() {
			return "zaman-asimi"
		}
		return "ag"
	}
	return "diger"
}

// Istemci platform deposunu okuyan istemcidir.
type Istemci struct {
	Taban string
	HTTP  *http.Client
	Jeton JetonKaynagi
	// Sahip ve Depo okunan depodur (politika.Sahip / politika.Depo).
	Sahip string
	Depo  string
}

func (i *Istemci) taban() string {
	if i.Taban == "" {
		return VarsayilanTaban
	}
	return strings.TrimSuffix(i.Taban, "/")
}

func (i *Istemci) http() *http.Client {
	if i.HTTP != nil {
		return i.HTTP
	}
	return &http.Client{Timeout: istekSuresi}
}

func (i *Istemci) depoYolu() string { return "/repos/" + i.Sahip + "/" + i.Depo }

// istek kimlikli bir istek kurar. Yanıtı çağıran kapatır.
func (i *Istemci) istek(ctx context.Context, yontem, yol string, govde io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, yontem, i.taban()+yol, govde)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "skylab-deployer")
	if i.Jeton != nil {
		j, err := i.Jeton.Jeton(ctx)
		if err != nil {
			return nil, fmt.Errorf("kurulum token'ı: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+j)
	}
	if govde != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

// al yolu GET ile okur ve JSON'u v'ye çözer. Yalnız 200 kabul edilir.
func (i *Istemci) al(ctx context.Context, yol string, v any) error {
	req, err := i.istek(ctx, http.MethodGet, yol, nil)
	if err != nil {
		return err
	}
	res, err := i.http().Do(req)
	if err != nil {
		return fmt.Errorf("GET %s: %w", yolAdi(yol), err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, enCokGovde))
		return &HTTPHatasi{Yontem: http.MethodGet, Yol: yolAdi(yol), Kod: res.StatusCode}
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, enCokGovde)).Decode(v); err != nil {
		return fmt.Errorf("GET %s: yanıt çözülemedi: %w", yolAdi(yol), err)
	}
	return nil
}

// yolAdi hata iletisindeki yoldur: sorgu dizesi atılır (sayfa, süzgeç değerleri günlüğe gerekmez).
func yolAdi(yol string) string {
	if k := strings.IndexByte(yol, '?'); k >= 0 {
		return yol[:k]
	}
	return yol
}
