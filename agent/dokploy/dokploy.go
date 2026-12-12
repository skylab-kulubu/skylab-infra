// Package dokploy, yayın ajanının Dokploy API'sini okuyan istemcisidir: bir uygulamanın imaj alanı, kayıt defteri
// kimliği ve son dağıtımının durumu. Dokploy API'si sunucunun içinde (127.0.0.1) dinler; dışarıya açık değildir.
// Bu paket yalnız okur (GET). İmaj alanını yazma ve dağıtım isteği canlı kipte gelir (bilet 13).
package dokploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const enCokGovde = 32 << 20

// Istemci Dokploy API istemcisidir. Anahtar her istekte çağrılır (OpenBao'dan bellekte tutulan anahtar; taze doğruysa
// önbelleği atlayıp yeniden okur); hiçbir hata iletisine girmez. Anahtar gece döndüğü için 401 ya da 403 alan istek
// anahtarı tazeleyip bir kez yeniden denenir.
type Istemci struct {
	Taban   string
	Anahtar func(ctx context.Context, taze bool) (string, error)
	HTTP    *http.Client

	mu        sync.Mutex
	kimlikler map[string]string
}

// HTTPHatasi beklenmeyen bir HTTP kodudur (gövde taşımaz).
type HTTPHatasi struct {
	Uc  string
	Kod int
}

func (h *HTTPHatasi) Error() string { return fmt.Sprintf("Dokploy %s: HTTP %d", h.Uc, h.Kod) }

func (i *Istemci) al(ctx context.Context, uc string, sorgu url.Values, v any) error {
	err := i.al1(ctx, uc, sorgu, v, false)
	var h *HTTPHatasi
	if errors.As(err, &h) && (h.Kod == http.StatusUnauthorized || h.Kod == http.StatusForbidden) {
		err = i.al1(ctx, uc, sorgu, v, true)
	}
	return err
}

func (i *Istemci) al1(ctx context.Context, uc string, sorgu url.Values, v any, taze bool) error {
	adres := strings.TrimSuffix(i.Taban, "/") + "/api/" + uc
	if len(sorgu) > 0 {
		adres += "?" + sorgu.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, adres, nil)
	if err != nil {
		return err
	}
	if i.Anahtar == nil {
		return errors.New("Dokploy anahtarı yok")
	}
	a, err := i.Anahtar(ctx, taze)
	if err != nil {
		return fmt.Errorf("Dokploy anahtarı: %w", err)
	}
	req.Header.Set("x-api-key", a)
	req.Header.Set("Accept", "application/json")
	h := i.HTTP
	if h == nil {
		h = &http.Client{Timeout: 60 * time.Second}
	}
	res, err := h.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("Dokploy %s: %v", uc, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, enCokGovde))
		return &HTTPHatasi{Uc: uc, Kod: res.StatusCode}
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, enCokGovde)).Decode(v); err != nil {
		return fmt.Errorf("Dokploy %s: yanıt çözülemedi", uc)
	}
	return nil
}

// Oku bir uçtan (GET) JSON okur ve v'ye çözer (salt okur ölçümler için; ör. project.all, application.one).
func (i *Istemci) Oku(ctx context.Context, uc string, sorgu url.Values, v any) error {
	return i.al(ctx, uc, sorgu, v)
}

// Ulasilabilir Dokploy API'sinin anahtarı kabul ettiğini denetler (project.all, 200).
func (i *Istemci) Ulasilabilir(ctx context.Context) error {
	var v any
	return i.al(ctx, "project.all", nil, &v)
}

// UygulamaKimligi appName'den applicationId'yi bulur. Dokploy'un proje listesi sürümden sürüme farklı iç içe
// biçimde gelir (projeler → ortamlar → uygulamalar); liste baştan sona taranır ve appName'i bu olan tek uygulama
// aranır. Hiç ya da birden çok çıkarsa hata.
func (i *Istemci) UygulamaKimligi(ctx context.Context, appName string) (string, error) {
	i.mu.Lock()
	id, ok := i.kimlikler[appName]
	i.mu.Unlock()
	if ok {
		return id, nil
	}
	var v any
	if err := i.al(ctx, "project.all", nil, &v); err != nil {
		return "", err
	}
	var bulunan []string
	var gez func(x any)
	gez = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			if ad, _ := t["appName"].(string); ad == appName {
				if id, _ := t["applicationId"].(string); id != "" {
					bulunan = append(bulunan, id)
				}
			}
			for _, d := range t {
				gez(d)
			}
		case []any:
			for _, d := range t {
				gez(d)
			}
		}
	}
	gez(v)
	if len(bulunan) != 1 {
		return "", fmt.Errorf("Dokploy'da %s adlı tek uygulama yok (%d)", appName, len(bulunan))
	}
	// Proje ağacı büyüktür (veritabanı servislerinin ayarları dahil); kimlik bir kez bulunup bellekte tutulur.
	i.mu.Lock()
	if i.kimlikler == nil {
		i.kimlikler = map[string]string{}
	}
	i.kimlikler[appName] = bulunan[0]
	i.mu.Unlock()
	return bulunan[0], nil
}

// Uygulama bir Dokploy uygulamasının ajanın baktığı alanlarıdır. Ortam değişkenleri ve sırlar okunmaz (yanıt
// çözülürken atılır).
type Uygulama struct {
	ID     string
	Ad     string
	Imaj   string
	Kaynak string
	// KimlikVar: kayıt defteri kullanıcı adı, adresi ya da kayıt defteri bağı dolu. GHCR anonim çekilir; dolu olmamalı.
	KimlikVar bool
}

// Uygulama uygulamayı okur (application.one).
func (i *Istemci) Uygulama(ctx context.Context, id string) (Uygulama, error) {
	var v struct {
		ID          string  `json:"applicationId"`
		Ad          string  `json:"appName"`
		Imaj        *string `json:"dockerImage"`
		Kaynak      *string `json:"sourceType"`
		Kullanici   *string `json:"username"`
		KayitAdresi *string `json:"registryUrl"`
		KayitID     *string `json:"registryId"`
	}
	if err := i.al(ctx, "application.one", url.Values{"applicationId": {id}}, &v); err != nil {
		return Uygulama{}, err
	}
	dolu := func(s *string) bool { return s != nil && *s != "" }
	u := Uygulama{ID: v.ID, Ad: v.Ad, KimlikVar: dolu(v.Kullanici) || dolu(v.KayitAdresi) || dolu(v.KayitID)}
	if v.Imaj != nil {
		u.Imaj = *v.Imaj
	}
	if v.Kaynak != nil {
		u.Kaynak = *v.Kaynak
	}
	return u, nil
}

// Dagitim Dokploy'daki bir dağıtım kaydıdır.
type Dagitim struct {
	Durum     string `json:"status"`
	Olusturma string `json:"createdAt"`
}

// SonDagitim uygulamanın en son dağıtım kaydıdır (yoksa ok false).
func (i *Istemci) SonDagitim(ctx context.Context, id string) (Dagitim, bool, error) {
	var d []Dagitim
	if err := i.al(ctx, "deployment.all", url.Values{"applicationId": {id}}, &d); err != nil {
		return Dagitim{}, false, err
	}
	if len(d) == 0 {
		return Dagitim{}, false, nil
	}
	son := d[0]
	for _, x := range d[1:] {
		if x.Olusturma > son.Olusturma {
			son = x
		}
	}
	return son, true, nil
}
