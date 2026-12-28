package github

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"time"
)

// Kisi bir GitHub hesabıdır.
type Kisi struct {
	Login string `json:"login"`
	ID    int64  `json:"id"`
	Tur   string `json:"type"`
}

// Dagitim bir Deployment kaydıdır. Yuk ham JSON'dur; ayrıştırması kayit paketindedir.
type Dagitim struct {
	ID        int64           `json:"id"`
	SHA       string          `json:"sha"`
	Ref       string          `json:"ref"`
	Gorev     string          `json:"task"`
	Ortam     string          `json:"environment"`
	Yuk       json.RawMessage `json:"payload"`
	Olusturan Kisi            `json:"creator"`
	Olusturma time.Time       `json:"created_at"`
}

// DagitimDurumu bir Deployment status'udur.
type DagitimDurumu struct {
	Durum     string    `json:"state"`
	Aciklama  string    `json:"description"`
	Olusturan Kisi      `json:"creator"`
	Olusturma time.Time `json:"created_at"`
}

// Depo bir deponun tam adıdır.
type Depo struct {
	TamAd string `json:"full_name"`
}

// Kosu bir iş akışı koşusu ya da koşunun bir denemesidir.
type Kosu struct {
	ID      int64     `json:"id"`
	Yol     string    `json:"path"`
	Olay    string    `json:"event"`
	Dal     string    `json:"head_branch"`
	SHA     string    `json:"head_sha"`
	Deneme  int       `json:"run_attempt"`
	Baslama time.Time `json:"run_started_at"`
	Depo    *Depo     `json:"repository"`
	BasDepo *Depo     `json:"head_repository"`
}

// Is bir koşu denemesinin işidir. GitHub işi, beklediği işler (needs) bitince oluşturur: ortam onayı bekleyen işin
// Olusturma'sı onay beklemesinin başladığı, Baslama'sı onaydan sonra koşmaya başladığı andır. Hiç koşmamış bir iş
// (reddedilmiş onay, atlanmış iş) de Baslama taşıyabilir; ama bir koşucuya (RunnerID) atanmamış ve adımı yoktur.
type Is struct {
	ID        int64      `json:"id"`
	Ad        string     `json:"name"`
	KosuID    int64      `json:"run_id"`
	Deneme    int        `json:"run_attempt"`
	Durum     string     `json:"status"`
	Sonuc     *string    `json:"conclusion"`
	Olusturma time.Time  `json:"created_at"`
	Baslama   *time.Time `json:"started_at"`
	Bitis     *time.Time `json:"completed_at"`
	RunnerID  *int64     `json:"runner_id"`
	Adimlar   []struct {
		Ad string `json:"name"`
	} `json:"steps"`
}

// Onay koşunun onay geçmişindeki bir satırdır (GET …/actions/runs/{id}/approvals).
type Onay struct {
	Durum    string `json:"state"`
	Kisi     Kisi   `json:"user"`
	Ortamlar []struct {
		Ad string `json:"name"`
	} `json:"environments"`
}

// ErrYapitBicimi yapıt arşivinin içeriği beklenen değil (zip değil, başka dosya, sınır). Kesin bir sonuçtur; ağ
// hataları ve HTTP kodları bunu taşımaz (geçicidir).
var ErrYapitBicimi = errors.New("yapıt arşivi biçimi")

// Yapit bir koşunun yapıtıdır (artifact).
type Yapit struct {
	ID          int64     `json:"id"`
	Ad          string    `json:"name"`
	Boyut       int64     `json:"size_in_bytes"`
	SuresiDoldu bool      `json:"expired"`
	Olusturma   time.Time `json:"created_at"`
	Kosu        struct {
		ID     int64  `json:"id"`
		BasSHA string `json:"head_sha"`
	} `json:"workflow_run"`
}

// Dagitimlar ortamın son Deployment kayıtlarını (en yeni önce, en çok 100) okur.
func (i *Istemci) Dagitimlar(ctx context.Context, ortam string) ([]Dagitim, error) {
	var d []Dagitim
	err := i.al(ctx, i.depoYolu()+"/deployments?per_page=100&environment="+url.QueryEscape(ortam), &d)
	return d, err
}

// DagitimSayfasi ortamın Deployment kayıtlarının 1'den başlayan sayfasıdır (sayfada en çok 100, en yeni önce).
func (i *Istemci) DagitimSayfasi(ctx context.Context, ortam string, sayfa int) ([]Dagitim, error) {
	var d []Dagitim
	err := i.al(ctx, fmt.Sprintf("%s/deployments?per_page=100&page=%d&environment=%s", i.depoYolu(), sayfa, url.QueryEscape(ortam)), &d)
	return d, err
}

// EnSonKosu iş akışının dal'daki, olay ile tetiklenmiş en yeni koşusunu okur (koşular oluşturulma sırasıyla, en yeni
// önce gelir; eski bir koşunun yeniden denenmesi yeni koşu açmaz). Koşu yoksa kimlik 0.
func (i *Istemci) EnSonKosu(ctx context.Context, isAkisiDosyasi, dal, olay string) (Kosu, error) {
	var p struct {
		Kosular []Kosu `json:"workflow_runs"`
	}
	yol := fmt.Sprintf("%s/actions/workflows/%s/runs?per_page=1&exclude_pull_requests=true&branch=%s&event=%s",
		i.depoYolu(), url.PathEscape(isAkisiDosyasi), url.QueryEscape(dal), url.QueryEscape(olay))
	if err := i.al(ctx, yol, &p); err != nil {
		return Kosu{}, err
	}
	if len(p.Kosular) == 0 {
		return Kosu{}, nil
	}
	return p.Kosular[0], nil
}

// DagitimDurumlari kaydın durumlarını (en yeni önce, en çok 100) okur.
func (i *Istemci) DagitimDurumlari(ctx context.Context, id int64) ([]DagitimDurumu, error) {
	var d []DagitimDurumu
	err := i.al(ctx, fmt.Sprintf("%s/deployments/%d/statuses?per_page=100", i.depoYolu(), id), &d)
	return d, err
}

// Kosu koşuyu (son denemesiyle) okur.
func (i *Istemci) Kosu(ctx context.Context, id int64) (Kosu, error) {
	var k Kosu
	err := i.al(ctx, fmt.Sprintf("%s/actions/runs/%d", i.depoYolu(), id), &k)
	return k, err
}

// KosuDenemesi koşunun n. denemesini okur.
func (i *Istemci) KosuDenemesi(ctx context.Context, id int64, n int) (Kosu, error) {
	var k Kosu
	err := i.al(ctx, fmt.Sprintf("%s/actions/runs/%d/attempts/%d", i.depoYolu(), id, n), &k)
	return k, err
}

// DenemeIsleri koşunun n. denemesinin işlerini okur (en çok 10 sayfa).
func (i *Istemci) DenemeIsleri(ctx context.Context, id int64, n int) ([]Is, error) {
	var hepsi []Is
	for s := 1; s <= 10; s++ {
		var p struct {
			Toplam int  `json:"total_count"`
			Isler  []Is `json:"jobs"`
		}
		if err := i.al(ctx, fmt.Sprintf("%s/actions/runs/%d/attempts/%d/jobs?per_page=100&page=%d", i.depoYolu(), id, n, s), &p); err != nil {
			return nil, err
		}
		hepsi = append(hepsi, p.Isler...)
		if len(p.Isler) < 100 || len(hepsi) >= p.Toplam {
			return hepsi, nil
		}
	}
	return nil, errors.New("iş listesi 10 sayfadan uzun")
}

// Onaylar koşunun onay geçmişini okur. Bu uç yalnız okur. Bekleyen bir dağıtımı API ile onaylayan uç
// (pending_deployments) bu istemcide yoktur ve hiçbir zaman çağrılmaz: onay yalnız onaylayıcının GitHub arayüzündeki
// tıklamasıdır.
func (i *Istemci) Onaylar(ctx context.Context, id int64) ([]Onay, error) {
	var o []Onay
	err := i.al(ctx, fmt.Sprintf("%s/actions/runs/%d/approvals", i.depoYolu(), id), &o)
	return o, err
}

// Yapitlar koşunun ad adlı yapıtlarını okur.
func (i *Istemci) Yapitlar(ctx context.Context, kosu int64, ad string) ([]Yapit, error) {
	var p struct {
		Yapitlar []Yapit `json:"artifacts"`
	}
	err := i.al(ctx, fmt.Sprintf("%s/actions/runs/%d/artifacts?per_page=100&name=%s", i.depoYolu(), kosu, url.QueryEscape(ad)), &p)
	return p.Yapitlar, err
}

// YapitDosyasi yapıt arşivini indirir ve içindeki tek dosyayı (ad) döner. GitHub arşivi imzalı, kısa ömürlü bir
// adrese yönlendirir: yönlendirme elle izlenir, o adrese Authorization gönderilmez ve adres hata iletisine girmez
// (imzayı taşır). Arşiv ya da dosya sinir baytı aşarsa, arşivde başka dosya varsa ya da dosya yoksa hata döner.
func (i *Istemci) YapitDosyasi(ctx context.Context, id int64, ad string, sinir int64) ([]byte, error) {
	yol := fmt.Sprintf("%s/actions/artifacts/%d/zip", i.depoYolu(), id)
	req, err := i.istek(ctx, http.MethodGet, yol, nil)
	if err != nil {
		return nil, err
	}
	h := *i.http()
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := h.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", yol, err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, enCokGovde))
	res.Body.Close()
	if res.StatusCode != http.StatusFound {
		return nil, &HTTPHatasi{Yontem: http.MethodGet, Yol: yol, Kod: res.StatusCode}
	}
	hedef, err := url.Parse(res.Header.Get("Location"))
	if err != nil || !i.yapitAdresiUygun(hedef) {
		return nil, fmt.Errorf("%w: yönlendirme adresi https değil", ErrYapitBicimi)
	}
	req2, err := http.NewRequestWithContext(ctx, http.MethodGet, hedef.String(), nil)
	if err != nil {
		return nil, errors.New("yapıt arşivi isteği kurulamadı")
	}
	req2.Header.Set("User-Agent", "skylab-deployer")
	res2, err := h.Do(req2)
	if err != nil {
		// *url.Error imzalı adresi taşır: yalnız alttaki hata.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("yapıt arşivi indirilemedi: %v", err)
	}
	defer res2.Body.Close()
	if res2.StatusCode != http.StatusOK {
		return nil, &HTTPHatasi{Yontem: http.MethodGet, Yol: "yapıt arşivi", Kod: res2.StatusCode}
	}
	arsiv, err := io.ReadAll(io.LimitReader(res2.Body, sinir+1))
	if err != nil {
		return nil, errors.New("yapıt arşivi okunamadı")
	}
	if int64(len(arsiv)) > sinir {
		return nil, fmt.Errorf("%w: arşiv sınırı aşıyor", ErrYapitBicimi)
	}
	return tekDosya(arsiv, ad, sinir)
}

// Arsiv bir commit'in depo içeriğini (tar.gz) indirir. GitHub arşivi kısa ömürlü bir adrese yönlendirir: yönlendirme
// elle izlenir, o adrese Authorization gönderilmez ve adres hata iletisine girmez. Arşiv sinir baytı aşarsa hata.
// İçeriği doğrulamak ve açmak çağıranın işidir (icerik paketi).
func (i *Istemci) Arsiv(ctx context.Context, sha string, sinir int64) ([]byte, error) {
	if !reSHA.MatchString(sha) {
		return nil, errors.New("commit tam SHA olmalı")
	}
	yol := fmt.Sprintf("%s/tarball/%s", i.depoYolu(), sha)
	req, err := i.istek(ctx, http.MethodGet, yol, nil)
	if err != nil {
		return nil, err
	}
	h := *i.http()
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := h.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", yolAdi(yol), err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, enCokGovde))
	res.Body.Close()
	if res.StatusCode != http.StatusFound {
		return nil, &HTTPHatasi{Yontem: http.MethodGet, Yol: yolAdi(yol), Kod: res.StatusCode}
	}
	hedef, err := url.Parse(res.Header.Get("Location"))
	if err != nil || !i.yapitAdresiUygun(hedef) {
		return nil, fmt.Errorf("%w: yönlendirme adresi https değil", ErrYapitBicimi)
	}
	req2, err := http.NewRequestWithContext(ctx, http.MethodGet, hedef.String(), nil)
	if err != nil {
		return nil, errors.New("arşiv isteği kurulamadı")
	}
	req2.Header.Set("User-Agent", "skylab-deployer")
	res2, err := h.Do(req2)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("arşiv indirilemedi: %v", err)
	}
	defer res2.Body.Close()
	if res2.StatusCode != http.StatusOK {
		return nil, &HTTPHatasi{Yontem: http.MethodGet, Yol: "depo arşivi", Kod: res2.StatusCode}
	}
	b, err := io.ReadAll(io.LimitReader(res2.Body, sinir+1))
	if err != nil {
		return nil, errors.New("arşiv okunamadı")
	}
	if int64(len(b)) > sinir {
		return nil, fmt.Errorf("%w: arşiv sınırı aşıyor", ErrYapitBicimi)
	}
	return b, nil
}

var reSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// yapitAdresiUygun: yönlendirme https olmalı. Tek istisna API tabanının kendisi http ise (yalnız testteki yerel sahte
// sunucu) aynı köken; production tabanı https olduğu için bu istisna orada hiç uygulanmaz.
func (i *Istemci) yapitAdresiUygun(u *url.URL) bool {
	if u.Scheme == "https" && u.Host != "" {
		return true
	}
	t, err := url.Parse(i.taban())
	return err == nil && t.Scheme == "http" && u.Scheme == "http" && u.Host == t.Host
}

func tekDosya(arsiv []byte, ad string, sinir int64) ([]byte, error) {
	z, err := zip.NewReader(bytes.NewReader(arsiv), int64(len(arsiv)))
	if err != nil {
		return nil, fmt.Errorf("%w: zip değil", ErrYapitBicimi)
	}
	if len(z.File) != 1 || z.File[0].Name != ad {
		return nil, fmt.Errorf("%w: yalnız %s taşımalı (%d dosya)", ErrYapitBicimi, ad, len(z.File))
	}
	f := z.File[0]
	if !f.Mode().IsRegular() || f.UncompressedSize64 > uint64(sinir) {
		return nil, fmt.Errorf("%w: %s düz dosya değil ya da sınırı aşıyor", ErrYapitBicimi, ad)
	}
	r, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("%w: %s açılamadı", ErrYapitBicimi, ad)
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, sinir+1))
	if err != nil || int64(len(b)) > sinir {
		return nil, fmt.Errorf("%w: %s okunamadı ya da sınırı aşıyor", ErrYapitBicimi, ad)
	}
	return b, nil
}

// SonDegisim yolu en son değiştiren commit'tir; sha'dan geriye doğru aranır. Yolu hiçbir commit değiştirmemişse boştur.
func (i *Istemci) SonDegisim(ctx context.Context, sha, yol string) (string, error) {
	var c []struct {
		SHA string `json:"sha"`
	}
	if err := i.al(ctx, i.depoYolu()+"/commits?per_page=1&sha="+url.QueryEscape(sha)+"&path="+url.QueryEscape(yol), &c); err != nil || len(c) == 0 {
		return "", err
	}
	return c[0].SHA, nil
}

// Oku depo API'sinden JSON okur; yol "/repos/<sahip>/<depo>"dan sonrasıdır.
func (i *Istemci) Oku(ctx context.Context, yol string, v any) error {
	return i.al(ctx, i.depoYolu()+yol, v)
}

// DalBasi dalın son commit'idir.
func (i *Istemci) DalBasi(ctx context.Context, dal string) (string, error) {
	var c []struct {
		SHA string `json:"sha"`
	}
	if err := i.al(ctx, i.depoYolu()+"/commits?per_page=1&sha="+url.QueryEscape(dal), &c); err != nil {
		return "", err
	}
	if len(c) == 0 {
		return "", errors.New("dal boş")
	}
	return c[0].SHA, nil
}

// IlkEbeveynde sha'nın dal'ın doğrudan geçmişinde (her commit'in ilk ebeveyni izlenerek; birleşmelerde dalın kendi
// tarafı), dalın başından en çok sinir commit geride olup olmadığını söyler. Birleşmemiş bir dalın commit'i ya da bir
// birleştirmenin öbür tarafından gelen commit hiçbir zaman dalın bir anki durumu olmamıştır; zincirde sayılmaz.
// Commit listesi (tarih sırası) sayfa sayfa okunur.
func (i *Istemci) IlkEbeveynde(ctx context.Context, dal, sha string, sinir int) (bool, error) {
	ilk := map[string]string{}
	bas := ""
	sayfa, enCokSayfa, daha := 0, sinir/100+2, true
	getir := func() error {
		sayfa++
		var c []struct {
			SHA        string `json:"sha"`
			Ebeveynler []struct {
				SHA string `json:"sha"`
			} `json:"parents"`
		}
		if err := i.al(ctx, fmt.Sprintf("%s/commits?sha=%s&per_page=100&page=%d", i.depoYolu(), url.QueryEscape(dal), sayfa), &c); err != nil {
			return err
		}
		for k, x := range c {
			if sayfa == 1 && k == 0 {
				bas = x.SHA
			}
			ilk[x.SHA] = ""
			if len(x.Ebeveynler) > 0 {
				ilk[x.SHA] = x.Ebeveynler[0].SHA
			}
		}
		daha = len(c) == 100
		return nil
	}
	if err := getir(); err != nil {
		return false, err
	}
	cur := bas
	for adim := 0; adim < sinir && cur != ""; adim++ {
		if cur == sha {
			return true, nil
		}
		sonraki, ok := ilk[cur]
		for !ok && daha && sayfa < enCokSayfa {
			if err := getir(); err != nil {
				return false, err
			}
			sonraki, ok = ilk[cur]
		}
		if !ok {
			return false, nil
		}
		cur = sonraki
	}
	return false, nil
}
