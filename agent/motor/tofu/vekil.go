package tofu

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/openbao"
)

// vekil, OpenTofu'nun OpenBao'ya ve Dokploy'a giden isteklerini ajanın içinde karşılayan yerel bir ara sunucudur.
// Neden: OpenTofu ve sağlayıcısı (üçüncü taraf kodu) gerçek kimlikleri hiç görmez. OpenTofu'ya yalnız bu koşuya
// özgü rastgele bir anahtar verilir; vekil o anahtarı tanır, isteği yalnız izinli yollar ve yöntemlerle geçirir ve
// gerçek kimliği kendisi ekler. Plan sırasında Dokploy'a yalnız okuma (GET) geçer: plan hiçbir şey yazamaz. OpenBao'ya
// yalnız bu kökün transit anahtarıyla veri anahtarı üretme ve çözme geçer; token her istekte taze alınır (kısa ömürlü
// AppRole token'ı uzun bir koşunun ortasında bitmez).
//
// Vekil yalnız 127.0.0.1'de dinler; istek koşuya özgü anahtarı taşımıyorsa reddedilir (aynı makinedeki başka bir
// süreç vekili kullanamaz).
type vekil struct {
	sunucu *http.Server
	dinle  net.Listener
	// Adres vekilin tabanıdır (http://127.0.0.1:<port>).
	Adres string
	// Anahtar koşuya özgü anahtardır; OpenTofu bunu gönderir.
	Anahtar string
	// Reddedilen istek sayısı (ör. plan sırasında yazma denemesi).
	reddedilen atomic.Int64
}

// kosuAnahtari koşuya özgü 32 baytlık rastgele anahtardır.
func kosuAnahtari() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// vekilBaslat verilen işleyiciyle bir vekil başlatır. isle, isteğin koşu anahtarını taşıdığı doğrulandıktan sonra
// çağrılır.
func vekilBaslat(baslik string, isle func(w http.ResponseWriter, r *http.Request, v *vekil)) (*vekil, error) {
	anahtar, err := kosuAnahtari()
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	v := &vekil{dinle: l, Adres: "http://" + l.Addr().String(), Anahtar: anahtar}
	v.sunucu = &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gelen := r.Header.Get(baslik)
			if subtle.ConstantTimeCompare([]byte(gelen), []byte(anahtar)) != 1 {
				v.reddedilen.Add(1)
				http.Error(w, "vekil: anahtar yok", http.StatusUnauthorized)
				return
			}
			r.Header.Del(baslik)
			isle(w, r, v)
		}),
	}
	go func() { _ = v.sunucu.Serve(l) }()
	return v, nil
}

// Kapat vekili kapatır.
func (v *vekil) Kapat() {
	ctx, iptal := context.WithTimeout(context.Background(), 5*time.Second)
	defer iptal()
	_ = v.sunucu.Shutdown(ctx)
}

// Reddedilen vekilin geri çevirdiği istek sayısıdır.
func (v *vekil) Reddedilen() int64 { return v.reddedilen.Load() }

const enCokVekilGovdesi = 4 << 20

// gonder isteği hedefe gönderir; ekle gerçek kimliği koyar. govde nil olabilir. Yönlendirme izlenmez.
func gonder(r *http.Request, hedef string, govde []byte, ekle func(*http.Request) error) (*http.Response, error) {
	u, err := url.Parse(strings.TrimSuffix(hedef, "/") + r.URL.Path)
	if err != nil {
		return nil, err
	}
	u.RawQuery = r.URL.RawQuery
	var g io.Reader
	if govde != nil {
		g = bytes.NewReader(govde)
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, u.String(), g)
	if err != nil {
		return nil, err
	}
	for _, b := range []string{"Content-Type", "Accept"} {
		if x := r.Header.Get(b); x != "" {
			req.Header.Set(b, x)
		}
	}
	if err := ekle(req); err != nil {
		return nil, err
	}
	h := &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	res, err := h.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, err
	}
	return res, nil
}

// yanitla hedefin yanıtını OpenTofu'ya aktarır (yalnız içerik türü başlığı ve gövde).
func yanitla(w http.ResponseWriter, res *http.Response) {
	defer res.Body.Close()
	if x := res.Header.Get("Content-Type"); x != "" {
		w.Header().Set("Content-Type", x)
	}
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(res.Body, 64<<20))
}

// govdeOku isteğin gövdesini sınırla okur.
func govdeOku(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, enCokVekilGovdesi+1))
	if err != nil {
		return nil, err
	}
	if len(b) > enCokVekilGovdesi {
		return nil, errors.New("gövde çok büyük")
	}
	return b, nil
}

// BaoGirisi OpenBao'ya ajanın kimliğiyle giriş yapar (kısa ömürlü token).
type BaoGirisi func(ctx context.Context) (openbao.Token, error)

// baoVekili OpenTofu'nun OpenBao anahtar sağlayıcısının isteklerini karşılar: yalnız bu kökün transit anahtarıyla
// veri anahtarı üretme (datakey/plaintext) ve çözme (decrypt), yalnız PUT ya da POST.
func baoVekili(baoAdresi, transitYolu, anahtar string, giris BaoGirisi, gunluk func(string, ...any)) (*vekil, error) {
	izinli := map[string]bool{
		"/v1/" + strings.Trim(transitYolu, "/") + "/datakey/plaintext/" + anahtar: true,
		"/v1/" + strings.Trim(transitYolu, "/") + "/decrypt/" + anahtar:           true,
	}
	// Token koşu boyunca kısa süre (iki dakika; AppRole token'ının ömrü beş dakika) bellekte tutulur, her istekte
	// yeni giriş açılmaz.
	var (
		tmu  sync.Mutex
		tok  openbao.Token
		alma time.Time
		dolu bool
	)
	tokenAl := func(ctx context.Context) (openbao.Token, error) {
		tmu.Lock()
		defer tmu.Unlock()
		if dolu && time.Since(alma) < 2*time.Minute {
			return tok, nil
		}
		t, err := giris(ctx)
		if err != nil {
			return openbao.Token{}, err
		}
		tok, alma, dolu = t, time.Now(), true
		return t, nil
	}
	return vekilBaslat("X-Vault-Token", func(w http.ResponseWriter, r *http.Request, v *vekil) {
		if (r.Method != http.MethodPut && r.Method != http.MethodPost) || !izinli[r.URL.Path] || r.URL.RawQuery != "" {
			v.reddedilen.Add(1)
			gunluk("OpenBao vekili reddetti: %s %s", r.Method, r.URL.Path)
			http.Error(w, "vekil: izinsiz istek", http.StatusForbidden)
			return
		}
		govde, err := govdeOku(r)
		if err != nil {
			http.Error(w, "vekil: gövde", http.StatusBadRequest)
			return
		}
		tok, err := tokenAl(r.Context())
		if err != nil {
			gunluk("OpenBao vekili: giriş: %v", err)
			http.Error(w, "vekil: OpenBao girişi", http.StatusBadGateway)
			return
		}
		res, err := gonder(r, baoAdresi, govde, func(q *http.Request) error {
			if !tok.Basliga(q) {
				return errors.New("token boş")
			}
			return nil
		})
		if err != nil {
			gunluk("OpenBao vekili: %v", err)
			http.Error(w, "vekil: OpenBao", http.StatusBadGateway)
			return
		}
		yanitla(w, res)
	})
}

// DokployAnahtari ajanın Dokploy API anahtarını verir (taze: önbelleği atlayıp OpenBao'dan yeniden oku).
type DokployAnahtari func(ctx context.Context, taze bool) (string, error)

// dokployVekili sağlayıcının Dokploy isteklerini karşılar: yalnız kökün izin listesindeki uçlar (/api/<uç>); planda
// (yalnizOkuma) yalnız okuma uçlarına GET, uygulamada ek olarak yazma uçları. Gerçek anahtar her istekte eklenir; 401 ya
// da 403 alan okuma anahtarı tazeleyip bir kez yeniden denenir (anahtar gece dönebilir).
func dokployVekili(dokployAdresi string, anahtar DokployAnahtari, okuma, yazma []string, yalnizOkuma bool, gunluk func(string, ...any)) (*vekil, error) {
	return vekilBaslat("x-api-key", func(w http.ResponseWriter, r *http.Request, v *vekil) {
		uc, uygun := strings.CutPrefix(r.URL.Path, "/api/")
		okumaIstegi := r.Method == http.MethodGet && slices.Contains(okuma, uc)
		yazmaIstegi := !yalnizOkuma && r.Method == http.MethodPost && slices.Contains(yazma, uc)
		if !uygun || strings.Contains(uc, "/") || (!okumaIstegi && !yazmaIstegi) {
			v.reddedilen.Add(1)
			gunluk("Dokploy vekili reddetti: %s %s", r.Method, r.URL.Path)
			http.Error(w, "vekil: izinsiz istek", http.StatusForbidden)
			return
		}
		govde, err := govdeOku(r)
		if err != nil {
			http.Error(w, "vekil: gövde", http.StatusBadRequest)
			return
		}
		for deneme := 0; ; deneme++ {
			k, err := anahtar(r.Context(), deneme > 0)
			if err != nil {
				gunluk("Dokploy vekili: anahtar: %v", err)
				http.Error(w, "vekil: anahtar", http.StatusBadGateway)
				return
			}
			res, err := gonder(r, dokployAdresi, govde, func(q *http.Request) error {
				q.Header.Set("x-api-key", k)
				return nil
			})
			if err != nil {
				gunluk("Dokploy vekili: %v", err)
				http.Error(w, "vekil: Dokploy", http.StatusBadGateway)
				return
			}
			if okumaIstegi && deneme == 0 && (res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden) {
				res.Body.Close()
				continue
			}
			yanitla(w, res)
			return
		}
	})
}
