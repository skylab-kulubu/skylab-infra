package github

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"
)

// Kimlik, ajanın GitHub App'inin (skylab-deployer) kimliğidir. OpenBao'daki kv/ops → deployer/github-app kaydından
// okunur (github-uygulamalari sihirbazı yazar: app_id, client_id, slug, private_key, installation_id). Özel anahtar
// yalnız bellekte durur; hiçbir metin çıktısına girmez.
type Kimlik struct {
	ClientID  string
	KurulumID int64
	anahtar   *rsa.PrivateKey
}

// String anahtarı asla basmaz.
func (k Kimlik) String() string { return fmt.Sprintf("App %s, kurulum %d", k.ClientID, k.KurulumID) }

// GoString %#v ile de anahtarı basmaz.
func (k Kimlik) GoString() string { return k.String() }

// KimlikAyristir OpenBao kaydının veri JSON'unu ayrıştırır. Hata iletisi alan adını söyler, değeri söylemez.
func KimlikAyristir(veri []byte) (Kimlik, error) {
	var k struct {
		ClientID string `json:"client_id"`
		Kurulum  string `json:"installation_id"`
		Anahtar  string `json:"private_key"`
	}
	if err := json.Unmarshal(veri, &k); err != nil {
		return Kimlik{}, errors.New("App kaydı JSON değil")
	}
	if k.ClientID == "" {
		return Kimlik{}, errors.New("App kaydında client_id yok")
	}
	id, err := strconv.ParseInt(k.Kurulum, 10, 64)
	if err != nil || id <= 0 {
		return Kimlik{}, errors.New("App kaydında installation_id geçerli değil")
	}
	a, err := anahtarAyristir([]byte(k.Anahtar))
	if err != nil {
		return Kimlik{}, err
	}
	return Kimlik{ClientID: k.ClientID, KurulumID: id, anahtar: a}, nil
}

// YeniKimlik testler ve kurulum denetimi içindir.
func YeniKimlik(clientID string, kurulumID int64, anahtar *rsa.PrivateKey) Kimlik {
	return Kimlik{ClientID: clientID, KurulumID: kurulumID, anahtar: anahtar}
}

func anahtarAyristir(p []byte) (*rsa.PrivateKey, error) {
	b, _ := pem.Decode(p)
	if b == nil {
		return nil, errors.New("App kaydında private_key PEM değil")
	}
	switch b.Type {
	case "RSA PRIVATE KEY":
		a, err := x509.ParsePKCS1PrivateKey(b.Bytes)
		if err != nil {
			return nil, errors.New("App kaydında private_key ayrıştırılamadı (PKCS#1)")
		}
		return a, nil
	case "PRIVATE KEY":
		a, err := x509.ParsePKCS8PrivateKey(b.Bytes)
		if err != nil {
			return nil, errors.New("App kaydında private_key ayrıştırılamadı (PKCS#8)")
		}
		r, ok := a.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("App kaydında private_key RSA değil")
		}
		return r, nil
	}
	return nil, errors.New("App kaydında private_key beklenmeyen PEM türü")
}

// Izinler kurulum token'ının izinleri (GitHub izin adı → read|write).
type Izinler map[string]string

// GolgeIzinleri gölge kipin (ajan yalnız hesaplar ve raporlar) izinleridir: hepsi okuma. Bu token'la GitHub'a hiçbir
// şey yazılamaz; gölge kipte yazımın sıfır olmasının ikinci güvencesi budur (birincisi kodun yazıcı bağlamaması).
func GolgeIzinleri() Izinler {
	return Izinler{"actions": "read", "contents": "read", "deployments": "read", "metadata": "read"}
}

// CanliIzinleri canlı kipin izinleridir: gölge kipin okumaları, dağıtım durumu ve check run yazma. İçeriğe, iş akışına ya
// da başka bir depoya yazma yoktur.
func CanliIzinleri() Izinler {
	return Izinler{"actions": "read", "checks": "write", "contents": "read", "deployments": "write", "metadata": "read"}
}

// Uygulama App JWT'siyle kurulum token'ı üretir ve süresi dolmadan yeniler. Token yalnız bellekte durur; diske, ortama
// ya da günlüğe yazılmaz. Token yalnız Depolar'a ve Izinler'e daraltılır (GitHub daha genişini veremez).
type Uygulama struct {
	Taban   string
	HTTP    *http.Client
	Kimlik  Kimlik
	Depolar []string
	Izinler Izinler
	Saat    func() time.Time

	mu sync.Mutex
	// jeton bir işaretçinin arkasındadır: Uygulama başka bir yapıya değer olarak konup o yapı %+v ile basılsa bile
	// fmt iç içe işaretçinin yalnız adresini yazar.
	jeton *gizli
	bitis time.Time
}

// gizli bir token'dır: fmt ile basıldığında değerini değil "[gizli]" yazar.
type gizli string

func (gizli) String() string   { return "[gizli]" }
func (gizli) GoString() string { return "[gizli]" }

// String Uygulama'yı basar; token ve anahtar yerine yalnız kimlik ve bitiş.
func (u *Uygulama) String() string {
	return fmt.Sprintf("Uygulama{%s, token bitişi %s}", u.Kimlik, u.bitis.Format(time.RFC3339))
}

// GoString %#v için de aynı.
func (u *Uygulama) GoString() string { return u.String() }

// yenilemePayi: token bitmeden bu kadar önce yenilenir (GitHub kurulum token'ı bir saat geçerlidir).
const yenilemePayi = 5 * time.Minute

func (u *Uygulama) simdi() time.Time {
	if u.Saat != nil {
		return u.Saat()
	}
	return time.Now()
}

// Jeton geçerli kurulum token'ını verir; yoksa ya da bitmek üzereyse yenisini üretir.
func (u *Uygulama) Jeton(ctx context.Context) (string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.jeton != nil && u.simdi().Add(yenilemePayi).Before(u.bitis) {
		return string(*u.jeton), nil
	}
	j, b, err := u.uret(ctx)
	if err != nil {
		return "", err
	}
	g := gizli(j)
	u.jeton, u.bitis = &g, b
	return j, nil
}

// Unut bellekteki token'ı bırakır (ajan dururken). GitHub'da iptal etmez: token bir saatte kendiliğinden biter.
func (u *Uygulama) Unut() {
	u.mu.Lock()
	u.jeton, u.bitis = nil, time.Time{}
	u.mu.Unlock()
}

// JWT, App'in kendini GitHub'a tanıttığı kısa ömürlü imzalı belgedir (RS256; iss = client_id; saat kayması için 60 sn
// geriden başlar; 9 dakika geçerli; GitHub en çok 10 dakika kabul eder). Yalnız kurulum token'ı istemekte kullanılır.
func (u *Uygulama) JWT() (string, error) {
	if u.Kimlik.anahtar == nil || u.Kimlik.ClientID == "" {
		return "", errors.New("App kimliği eksik")
	}
	now := u.simdi()
	bas, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	gov, _ := json.Marshal(map[string]any{"iat": now.Add(-60 * time.Second).Unix(), "exp": now.Add(9 * time.Minute).Unix(), "iss": u.Kimlik.ClientID})
	enc := base64.RawURLEncoding
	imzali := enc.EncodeToString(bas) + "." + enc.EncodeToString(gov)
	h := sha256.Sum256([]byte(imzali))
	imza, err := rsa.SignPKCS1v15(rand.Reader, u.Kimlik.anahtar, crypto.SHA256, h[:])
	if err != nil {
		return "", errors.New("App JWT'si imzalanamadı")
	}
	return imzali + "." + enc.EncodeToString(imza), nil
}

func (u *Uygulama) uret(ctx context.Context) (string, time.Time, error) {
	jwt, err := u.JWT()
	if err != nil {
		return "", time.Time{}, err
	}
	if len(u.Depolar) == 0 || len(u.Izinler) == 0 {
		return "", time.Time{}, errors.New("kurulum token'ı depo ve izinle daraltılmadan istenmez")
	}
	istek, _ := json.Marshal(map[string]any{"repositories": u.Depolar, "permissions": u.Izinler})
	taban := u.Taban
	if taban == "" {
		taban = VarsayilanTaban
	}
	yol := fmt.Sprintf("/app/installations/%d/access_tokens", u.Kimlik.KurulumID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, taban+yol, bytes.NewReader(istek))
	if err != nil {
		return "", time.Time{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "skylab-deployer")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+jwt)
	h := u.HTTP
	if h == nil {
		h = &http.Client{Timeout: istekSuresi}
	}
	res, err := h.Do(req)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("POST %s: %w", yol, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, enCokGovde))
		return "", time.Time{}, &HTTPHatasi{Yontem: http.MethodPost, Yol: yol, Kod: res.StatusCode}
	}
	var y struct {
		Token        string            `json:"token"`
		ExpiresAt    time.Time         `json:"expires_at"`
		Permissions  map[string]string `json:"permissions"`
		Repositories []struct {
			Name string `json:"name"`
		} `json:"repositories"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, enCokGovde)).Decode(&y); err != nil {
		return "", time.Time{}, fmt.Errorf("POST %s: yanıt çözülemedi", yol)
	}
	if y.Token == "" || y.ExpiresAt.IsZero() {
		return "", time.Time{}, fmt.Errorf("POST %s: yanıtta token ya da bitiş yok", yol)
	}
	// İzinler ve depolar bire bir istenenler olmalı (fazlası da eksiği de token'ı kullanılmaz kılar).
	if !maps.Equal(map[string]string(y.Permissions), map[string]string(u.Izinler)) {
		return "", time.Time{}, errors.New("kurulum token'ının izinleri istenenlerle aynı değil")
	}
	var depolar []string
	for _, r := range y.Repositories {
		depolar = append(depolar, r.Name)
	}
	slices.Sort(depolar)
	istenen := slices.Clone(u.Depolar)
	slices.Sort(istenen)
	if !slices.Equal(depolar, istenen) {
		return "", time.Time{}, errors.New("kurulum token'ının depoları istenenlerle aynı değil")
	}
	return y.Token, y.ExpiresAt, nil
}
