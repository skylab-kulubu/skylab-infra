// Package kimlikli, Dokploy ve OpenBao isteklerinin doğrulanan adreste kalmasını sağlar.
package kimlikli

import "net/http"

type aktarici struct{ http.RoundTripper }

func (a aktarici) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := a.RoundTripper.RoundTrip(r)
	if err == nil && res != nil && res.StatusCode >= 300 && res.StatusCode < 400 {
		// net/http, CheckRedirect çağrısından önce Location değerini ayrıştırır ve
		// geçersizse hataya ekler. Vekile ve istemcilere yalnız durum kodu ulaşsın.
		if res.Body != nil {
			res.Body.Close()
		}
		res.Header = make(http.Header)
		res.Trailer = nil
		res.Body = http.NoBody
		res.ContentLength = 0
	}
	return res, err
}

// CancelRequest eski taşıyıcılara istemcinin zaman aşımını iletir.
func (a aktarici) CancelRequest(r *http.Request) {
	if c, ok := a.RoundTripper.(interface{ CancelRequest(*http.Request) }); ok {
		c.CancelRequest(r)
	}
}

// Gonder, paylaşılan istemcinin ayarlarını değiştirmeden yönlendirmeleri durdurur.
func Gonder(h *http.Client, r *http.Request) (*http.Response, error) {
	k := *h
	if k.Transport == nil {
		k.Transport = http.DefaultTransport
	}
	k.Transport = aktarici{k.Transport}
	return k.Do(r)
}
