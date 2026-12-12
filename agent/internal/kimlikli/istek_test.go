package kimlikli

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type aktarim func(*http.Request) (*http.Response, error)

func (a aktarim) RoundTrip(r *http.Request) (*http.Response, error) { return a(r) }

type govde struct {
	io.Reader
	kapandi bool
}

func (g *govde) Close() error {
	g.kapandi = true
	return nil
}

func TestYonlendirme(t *testing.T) {
	for kod := 300; kod < 400; kod++ {
		var sayi int
		g := &govde{Reader: strings.NewReader("ham-govde")}
		h := &http.Client{Transport: aktarim(func(*http.Request) (*http.Response, error) {
			sayi++
			return &http.Response{StatusCode: kod, Body: g, Header: http.Header{"Location": {"/hedef"}}}, nil
		})}
		r, _ := http.NewRequest(http.MethodGet, "http://ornek.invalid/", nil)
		res, err := Gonder(h, r)
		if err != nil || !g.kapandi || sayi != 1 || res.StatusCode != kod || res.Header.Get("Location") != "" {
			t.Fatalf("%d yönlendirmesi güvenle durdurulmadı", kod)
		}
		b, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || len(b) != 0 {
			t.Fatalf("%d yanıt gövdesi aktarıldı", kod)
		}
	}
}

func TestIstekHatasi(t *testing.T) {
	for _, hata := range []error{context.Canceled, context.DeadlineExceeded, io.ErrUnexpectedEOF} {
		h := &http.Client{Transport: aktarim(func(*http.Request) (*http.Response, error) { return nil, hata })}
		r, _ := http.NewRequest(http.MethodGet, "http://ornek.invalid/", nil)
		if _, err := Gonder(h, r); !errors.Is(err, hata) {
			t.Fatalf("istek hatası korunmadı: %v", err)
		}
	}
	h := &http.Client{Transport: aktarim(func(*http.Request) (*http.Response, error) { return nil, nil })}
	r, _ := http.NewRequest(http.MethodGet, "http://ornek.invalid/", nil)
	if _, err := Gonder(h, r); err == nil {
		t.Fatal("yanıt vermeyen taşıyıcı kabul edildi")
	}
}

// Eski taşıyıcılar yalnız CancelRequest üzerinden iptal alır.
type bekleyen chan struct{}

func (b bekleyen) CancelRequest(*http.Request) { close(b) }

func (b bekleyen) RoundTrip(*http.Request) (*http.Response, error) {
	select {
	case <-b:
		return nil, context.Canceled
	case <-time.After(time.Second):
		return nil, io.ErrUnexpectedEOF
	}
}

func TestZamanAsimi(t *testing.T) {
	b := make(bekleyen)
	h := &http.Client{Transport: b, Timeout: 10 * time.Millisecond}
	r, _ := http.NewRequest(http.MethodGet, "http://ornek.invalid/", nil)
	if _, err := Gonder(h, r); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("zaman aşımı korunmadı: %v", err)
	}
	select {
	case <-b:
	default:
		t.Fatal("taşıyıcıya iptal ulaşmadı")
	}
}
