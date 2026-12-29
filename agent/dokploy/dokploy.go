// Package dokploy, yayın ajanının Dokploy API istemcisidir: bir uygulamanın imaj alanını, kayıt defteri kimliğini ve
// son dağıtımının durumunu okur (bu dosya, yalnız GET); canlı kipte imaj alanını yazar ve dağıtım ister (yazma.go).
// Dokploy API'si sunucunun içinde (127.0.0.1) dinler; dışarıya açık değildir.
package dokploy

import (
	"bytes"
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

	"github.com/skylab-kulubu/skylab-infra/agent/internal/kimlikli"
)

const enCokGovde = 32 << 20

// Istemci Dokploy API istemcisidir. Anahtar her istekte çağrılır (OpenBao'dan bellekte tutulan anahtar; taze doğruysa
// önbelleği atlayıp yeniden okur); hiçbir hata iletisine girmez. Anahtar gece döndüğü için 401 ya da 403 alan istek
// anahtarı tazeleyip bir kez yeniden denenir.
type Istemci struct {
	Taban   string
	Anahtar func(ctx context.Context, taze bool) (string, error)
	HTTP    *http.Client
}

// HTTPHatasi beklenmeyen bir HTTP kodudur (gövde taşımaz).
type HTTPHatasi struct {
	Uc  string
	Kod int
}

func (h *HTTPHatasi) Error() string { return fmt.Sprintf("Dokploy %s: HTTP %d", h.Uc, h.Kod) }

func (i *Istemci) al(ctx context.Context, uc string, sorgu url.Values, v any) error {
	return i.iste(ctx, http.MethodGet, uc, sorgu, nil, v)
}

// iste bir isteği gönderir. Dokploy anahtarı reddederse (401, 403) istek hiç işlenmemiştir: anahtar tazelenip bir kez
// yeniden denenir. Başka hiçbir hatada istek yinelenmez.
func (i *Istemci) iste(ctx context.Context, yontem, uc string, sorgu url.Values, govde []byte, v any) error {
	err := i.iste1(ctx, yontem, uc, sorgu, govde, v, false)
	var h *HTTPHatasi
	if errors.As(err, &h) && (h.Kod == http.StatusUnauthorized || h.Kod == http.StatusForbidden) {
		err = i.iste1(ctx, yontem, uc, sorgu, govde, v, true)
	}
	return err
}

func (i *Istemci) iste1(ctx context.Context, yontem, uc string, sorgu url.Values, govde []byte, v any, taze bool) error {
	adres := strings.TrimSuffix(i.Taban, "/") + "/api/" + uc
	if len(sorgu) > 0 {
		adres += "?" + sorgu.Encode()
	}
	var g io.Reader
	if govde != nil {
		g = bytes.NewReader(govde)
	}
	req, err := http.NewRequestWithContext(ctx, yontem, adres, g)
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
	if govde != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	h := i.HTTP
	if h == nil {
		h = &http.Client{Timeout: 60 * time.Second}
	}
	res, err := kimlikli.Gonder(h, req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("Dokploy %s: %w", uc, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, enCokGovde))
		return &HTTPHatasi{Uc: uc, Kod: res.StatusCode}
	}
	if v == nil {
		// Yazımın yanıtı okunmaz: sonuç geri okumayla doğrulanır.
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, enCokGovde))
		return nil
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

// Dokploy 0.30.7 project.all yanıtında uygulamanın görünen adı vardır. Swarm servis
// adı (appName) yalnız application.one ile doğrulanabilir. Ortam adları projeler arasında ortaktır.
type ortam struct {
	ID          string `json:"environmentId"`
	ProjeID     string `json:"projectId"`
	Varsayilan  bool   `json:"isDefault"`
	Uygulamalar []struct {
		ID string `json:"applicationId"`
		Ad string `json:"name"`
	} `json:"applications"`
}

var reKimlik = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// productionOrtami yalnız yayın ajanının hedeflediği projenin tek varsayılan ortamını seçer.
func (i *Istemci) productionOrtami(ctx context.Context) (*ortam, error) {
	var projeler []struct {
		ID       string  `json:"projectId"`
		Ad       string  `json:"name"`
		Ortamlar []ortam `json:"environments"`
	}
	if err := i.al(ctx, "project.all", nil, &projeler); err != nil {
		return nil, err
	}
	var projeID string
	var hedef *ortam
	// Yalnız seçilen ortamın ayrıntılarını okuruz. Listedeki başka bir proje
	// veya ortam aynı kimlikleri sahipleniyorsa seçim belirsizdir.
	projeSayisi, ortamSayisi, uygulamaSayisi := map[string]int{}, map[string]int{}, map[string]int{}
	for _, p := range projeler {
		projeSayisi[p.ID]++
		for _, o := range p.Ortamlar {
			ortamSayisi[o.ID]++
			for _, a := range o.Uygulamalar {
				uygulamaSayisi[a.ID]++
			}
		}
		if p.Ad != "SKY LAB Production" {
			continue
		}
		if projeID != "" || !reKimlik.MatchString(p.ID) {
			return nil, errors.New("Dokploy production projesi doğrulanamadı")
		}
		projeID = p.ID
		for j := range p.Ortamlar {
			o := &p.Ortamlar[j]
			if !o.Varsayilan {
				continue
			}
			if hedef != nil || !reKimlik.MatchString(o.ID) || (o.ProjeID != "" && o.ProjeID != p.ID) {
				return nil, errors.New("Dokploy varsayılan ortamı doğrulanamadı")
			}
			hedef = o
		}
	}
	if hedef == nil || projeSayisi[projeID] != 1 || ortamSayisi[hedef.ID] != 1 {
		return nil, errors.New("Dokploy production projesi veya varsayılan ortamı doğrulanamadı")
	}
	for _, a := range hedef.Uygulamalar {
		if !reKimlik.MatchString(a.ID) || uygulamaSayisi[a.ID] != 1 || strings.TrimSpace(a.Ad) == "" {
			return nil, errors.New("Dokploy uygulama listesi doğrulanamadı")
		}
	}
	return hedef, nil
}

// UygulamaBul her denetimde listeyi yeniler. Uygulama silinip aynı adla tekrar
// kurulabilir. Kimliği, ortamı ve görünen adı listeyle tutan tek ayrıntıyı kullanır.
func (i *Istemci) UygulamaBul(ctx context.Context, appName string) (Uygulama, error) {
	o, err := i.productionOrtami(ctx)
	if err != nil {
		return Uygulama{}, err
	}
	var bulunan Uygulama
	for _, kayit := range o.Uygulamalar {
		a, err := i.Uygulama(ctx, kayit.ID)
		if err != nil {
			// Okunamayan bir kayıtta da aranan ad olabilir.
			return Uygulama{}, err
		}
		if a.ID != kayit.ID || a.gorunenAd != kayit.Ad || a.ortamID != o.ID || strings.TrimSpace(a.Ad) == "" {
			return Uygulama{}, errors.New("Dokploy uygulama ayrıntısı listeyle uyuşmuyor")
		}
		if a.Ad != appName {
			continue
		}
		if bulunan.ID != "" || !a.yerel {
			return Uygulama{}, errors.New("Dokploy uygulaması tek bir yerel servisle eşleşmedi")
		}
		bulunan = a
	}
	if bulunan.ID == "" {
		return Uygulama{}, errors.New("Dokploy uygulaması bulunamadı")
	}
	return bulunan, nil
}

// UygulamaKimligi katalogdaki Swarm servis adının güncel Dokploy kimliğini verir.
func (i *Istemci) UygulamaKimligi(ctx context.Context, appName string) (string, error) {
	a, err := i.UygulamaBul(ctx, appName)
	return a.ID, err
}

// Uygulama bir Dokploy uygulamasının ajanın baktığı alanlarıdır. Ortam değişkenleri ve sırlar okunmaz (yanıt
// çözülürken atılır).
type Uygulama struct {
	ID     string
	Ad     string
	Imaj   string
	Kaynak string
	// KimlikVar: kayıt defteri kullanıcı adı, adresi ya da kayıt defteri bağı dolu. GHCR anonim çekilir; dolu olmamalı.
	KimlikVar          bool
	gorunenAd, ortamID string
	yerel              bool
}

// Uygulama uygulamayı okur (application.one).
func (i *Istemci) Uygulama(ctx context.Context, id string) (Uygulama, error) {
	var v struct {
		ID          string          `json:"applicationId"`
		Ad          string          `json:"appName"`
		GorunenAd   string          `json:"name"`
		OrtamID     string          `json:"environmentId"`
		SunucuID    json.RawMessage `json:"serverId"`
		Imaj        *string         `json:"dockerImage"`
		Kaynak      *string         `json:"sourceType"`
		Kullanici   *string         `json:"username"`
		KayitAdresi *string         `json:"registryUrl"`
		KayitID     *string         `json:"registryId"`
	}
	if err := i.al(ctx, "application.one", url.Values{"applicationId": {id}}, &v); err != nil {
		return Uygulama{}, err
	}
	dolu := func(s *string) bool { return s != nil && *s != "" }
	// Yerel Swarm'da serverId açıkça null gelir. Eksik alandan yerellik çıkarılamaz.
	u := Uygulama{ID: v.ID, Ad: v.Ad, gorunenAd: v.GorunenAd, ortamID: v.OrtamID, yerel: string(v.SunucuID) == "null",
		KimlikVar: dolu(v.Kullanici) || dolu(v.KayitAdresi) || dolu(v.KayitID)}
	if v.Imaj != nil {
		u.Imaj = *v.Imaj
	}
	if v.Kaynak != nil {
		u.Kaynak = *v.Kaynak
	}
	return u, nil
}

// OrtamdaMi uygulamanın Dokploy'da kayıtlı ortamında ad'ın değerinin tam olarak beklenen olduğunu söyler: sonraki dağıtım
// kayıttakini uygular. Değerin kendisi hiçbir yere taşınmaz. yokken, ad yazılı değilse ya da boşsa verilecek yanıttır.
func (i *Istemci) OrtamdaMi(ctx context.Context, id, ad, beklenen string, yokken bool) (bool, error) {
	var v struct {
		ID    string  `json:"applicationId"`
		Ortam *string `json:"env"`
	}
	if err := i.al(ctx, "application.one", url.Values{"applicationId": {id}}, &v); err != nil {
		return false, err
	}
	if v.ID != id {
		return false, errors.New("Dokploy uygulama ayrıntısı istenenle uyuşmuyor")
	}
	if v.Ortam == nil {
		return yokken, nil
	}
	re := regexp.MustCompile(`^\s*(?:export\s+)?` + regexp.QuoteMeta(ad) + `\s*=\s*(.*?)\s*$`)
	deger := ""
	for _, satir := range strings.Split(*v.Ortam, "\n") {
		if m := re.FindStringSubmatch(satir); m != nil {
			deger = m[1] // aynı ad iki kez varsa sonuncusu geçerlidir
		}
	}
	if n := len(deger); n >= 2 && (deger[0] == '"' || deger[0] == '\'') && deger[n-1] == deger[0] {
		deger = deger[1 : n-1]
	}
	if deger == "" {
		return yokken, nil
	}
	return deger == beklenen, nil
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
