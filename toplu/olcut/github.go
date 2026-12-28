package olcut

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
	"strconv"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/kayit"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

const (
	// TamHafta raporda gösterilen tam hafta sayısıdır.
	TamHafta = 8
	// okunanHafta: gösterilen ilk haftada düzelen ya da geri alınan daha eski dağıtımlar da bilinsin.
	okunanHafta = TamHafta + 4
	sayfaBoyu   = 100
	enCokSayfa  = 10
	// enCokIstek: GitHub deponun iş belirteçlerine saatte 1000 istek tanır, toplu yayın da aynı sınırı kullanır.
	enCokIstek = 400
	enCokGovde = 8 << 20
	issueAdi   = "Yayın ölçütleri"
	issueYazan = "github-actions[bot]"

	// Ajanın ve toplu yayının yazdığı metinler (agent/ajan, toplu/akis). Aynı kaldıklarını github_test.go denetler.
	geriAlindi     = "geri alındı"
	elleKurtarildi = "elle kurtarıldı ("
	yayinBasligi   = "Yayın: "
	geriAlBasligi  = "Geri alma: "
)

// urunler hattın yayımladığı ürünlerdir. Kaydın yükü ürünü taşımaz: ürün, yayın PR'ının bulunduğu depodan anlaşılır.
var urunler = []string{"skymail-frontend"}

var (
	kaynakSatiri = regexp.MustCompile(`^Kaynak ([0-9a-f]{40}) \(main\)`)
	prSatiri     = regexp.MustCompile(`(?m)^- #([1-9][0-9]*)\r?$`)
)

// Istemci GitHub'dan kayıtları okur ve raporun issue'sunu yazar.
type Istemci struct {
	Taban string
	HTTP  *http.Client
	Jeton string
	kalan int
}

// Yeni iş belirteciyle çalışan bir istemci kurar.
func Yeni(jeton string) *Istemci {
	return &Istemci{Taban: github.VarsayilanTaban, Jeton: jeton, kalan: enCokIstek, HTTP: &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// istek yanıtı v'ye çözer. Hata metni herkese açık günlüğe girer, yanıtın gövdesini taşımaz.
func (i *Istemci) istek(ctx context.Context, yontem, yol string, govde any, kod int, v any) error {
	if i.kalan <= 0 {
		return errors.New("GitHub okuma sınırı doldu")
	}
	i.kalan--
	var icerik io.Reader
	if govde != nil {
		b, err := json.Marshal(govde)
		if err != nil {
			return err
		}
		icerik = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, yontem, i.Taban+"/repos/"+yol, icerik)
	if err != nil {
		return errors.New("GitHub isteği oluşturulamadı")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("Authorization", "Bearer "+i.Jeton)
	adres, _, _ := strings.Cut(yol, "?")
	res, err := i.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: GitHub'a ulaşılamadı", yontem, adres)
	}
	defer res.Body.Close()
	if res.StatusCode != kod {
		return fmt.Errorf("%s %s: HTTP %d", yontem, adres, res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, enCokGovde+1))
	if err != nil || len(b) > enCokGovde || json.Unmarshal(b, v) != nil {
		return fmt.Errorf("%s %s: yanıt eksik veya çözülemedi", yontem, adres)
	}
	return nil
}

func (i *Istemci) al(ctx context.Context, yol string, v any) error {
	return i.istek(ctx, http.MethodGet, yol, nil, http.StatusOK, v)
}

// Oku hattın son haftalardaki dağıtım kayıtlarını okur. Bir kayıt anlaşılamazsa hata döner: eksik veriyle hesap yapılmaz.
func (i *Istemci) Oku(ctx context.Context, simdi time.Time) ([]Kayit, error) {
	bas := haftaBasi(simdi).AddDate(0, 0, -7*okunanHafta)
	var hepsi []Kayit
	prlar := map[string]PR{}
	for s := 1; s <= enCokSayfa; s++ {
		var sayfa []github.Dagitim
		yol := fmt.Sprintf("%s/deployments?task=%s&per_page=%d&page=%d", politika.TamDepo, url.QueryEscape("deploy:toplu"), sayfaBoyu, s)
		if err := i.al(ctx, yol, &sayfa); err != nil {
			return nil, err
		}
		for _, d := range sayfa {
			kural, ok := politika.KuralBul(d.Ortam, d.Gorev)
			if !ok || kural.Tur != politika.Toplu || d.Olusturan.Login != kural.Olusturan || d.Olusturan.Tur != "Bot" || d.Olusturma.Before(bas) {
				continue
			}
			var durumlar []github.DagitimDurumu
			if err := i.al(ctx, fmt.Sprintf("%s/deployments/%d/statuses?per_page=%d", politika.TamDepo, d.ID, sayfaBoyu), &durumlar); err != nil {
				return nil, err
			}
			k, ajan, err := durumOku(durumlar)
			if err != nil {
				return nil, fmt.Errorf("dağıtım kaydı %d: %w", d.ID, err)
			}
			if !ajan { // Gölge kipteki ajan kayda hiçbir şey yazmaz. Hiç yanıt vermeyen ajan da böyle görünür.
				continue
			}
			k.ID = d.ID
			if err := i.yayinPR(ctx, d, &k, prlar); err != nil {
				return nil, fmt.Errorf("dağıtım kaydı %d: %w", d.ID, err)
			}
			hepsi = append(hepsi, k)
		}
		// GitHub en yeni kaydı önce verir.
		if len(sayfa) < sayfaBoyu || sayfa[len(sayfa)-1].Olusturma.Before(bas) {
			return hepsi, nil
		}
	}
	return nil, fmt.Errorf("dağıtım kayıtları %d sayfadan uzun", enCokSayfa)
}

// durumOku kaydın durum listesinden (en yeni önce) sonucu çıkarır. Yalnız iki uygulamanın yazdıkları sayılır. ajan,
// sunucudaki ajanın kayda bir şey yazdığını söyler.
func durumOku(liste []github.DagitimDurumu) (k Kayit, ajan bool, err error) {
	hazir := false
	for j := len(liste) - 1; j >= 0; j-- {
		d := liste[j]
		if d.Olusturan.Tur != "Bot" {
			continue
		}
		switch d.Olusturan.Login {
		case politika.AjanBot:
			ajan = true
			hazir = hazir || d.Durum == "in_progress" && d.Aciklama == github.HazirlikTamam
			// Terfisiz başarıyı yalnız kurtarma sihirbazı bırakır. Başkası, terfi metninin değiştiğini gösterir.
			if d.Durum == "success" && k.Terfi.IsZero() && !strings.HasPrefix(ileti(d), elleKurtarildi) {
				return k, ajan, errors.New("terfi durumu tanınmadı ama ajan başarı yazmış")
			}
			if k.Sonuc.IsZero() && (d.Durum == "success" || d.Durum == "failure") {
				k.Sonuc, k.Hal = d.Olusturma, Durdu
				if !k.Terfi.IsZero() {
					k.Hal = sonuc(d)
				}
			}
		case politika.YayinBot:
			switch d.Durum {
			case "in_progress":
				if hazir && k.Terfi.IsZero() && k.Sonuc.IsZero() && d.Aciklama == github.TerfiTamam {
					k.Terfi = d.Olusturma
				}
			case "failure", "error", "inactive":
				if k.Terfi.IsZero() && k.Sonuc.IsZero() {
					k.Sonuc, k.Hal = d.Olusturma, Durdu
				}
			}
		}
	}
	return k, ajan, nil
}

// ileti ajanın yazdığı "yayin: SONUÇ — ileti" açıklamasının son parçasıdır.
func ileti(d github.DagitimDurumu) string {
	_, s, _ := strings.Cut(d.Aciklama, " — ")
	return s
}

// sonuc ajanın terfiden sonra yazdığı son durumdur.
func sonuc(d github.DagitimDurumu) Hal {
	ileti := ileti(d)
	switch {
	case d.Durum == "success" && strings.HasPrefix(ileti, elleKurtarildi+gunluk.KurtarmaTamamlandi):
		return ElleTamamlandi
	case d.Durum == "success":
		return Yayinda
	case strings.HasPrefix(ileti, elleKurtarildi+gunluk.KurtarmaGeriDonuldu):
		return ElleGeriDonuldu
	case strings.HasPrefix(ileti, geriAlindi):
		return GeriDondu
	}
	return Kirik
}

type prYaniti struct {
	No       int         `json:"number"`
	Baslik   string      `json:"title"`
	Govde    string      `json:"body"`
	Birlesme *time.Time  `json:"merged_at"`
	Yazan    github.Kisi `json:"user"`
	Taban    struct {
		Dal string `json:"ref"`
	} `json:"base"`
	Bas struct {
		Dal string `json:"ref"`
	} `json:"head"`
}

// yayinPR kaydın yayın PR'ından ürünü, kaynağı ve production dalına giren PR'ları okur. Toplu yayın aynı kayıtta ikinci
// bir PR açabilir (sonu -2), o da aynı kaynağı ve listeyi taşır, bu yüzden ilki yeter.
func (i *Istemci) yayinPR(ctx context.Context, d github.Dagitim, k *Kayit, prlar map[string]PR) error {
	var y kayit.Yuk
	if json.Unmarshal(d.Yuk, &y) != nil || y.Kosu <= 0 || y.Deneme < 1 {
		return errors.New("yükü okunamadı")
	}
	dal := fmt.Sprintf("release/toplu-%d-%d-1", y.Kosu, y.Deneme)
	var yayin prYaniti
	for _, urun := range urunler {
		var liste []prYaniti
		q := url.Values{"state": {"all"}, "base": {politika.OrtamProduction}, "head": {politika.Sahip + ":" + dal}}
		if err := i.al(ctx, politika.Sahip+"/"+urun+"/pulls?"+q.Encode(), &liste); err != nil {
			return err
		}
		for _, p := range liste {
			if p.Bas.Dal != dal || p.Taban.Dal != politika.OrtamProduction || p.Yazan.Login != politika.YayinBot || p.Yazan.Tur != "Bot" || p.Birlesme == nil {
				continue
			}
			if k.Urun != "" {
				return errors.New("birden çok yayın PR'ı var, tek kayıtta tek ürün ölçülür")
			}
			k.Urun, yayin = urun, p
		}
	}
	if k.Urun == "" {
		if !k.Terfi.IsZero() {
			return errors.New("yayın PR'ı bulunamadı, ürün olcut paketindeki listede olmayabilir")
		}
		return nil // Birleşmeden durdu.
	}
	kaynak := kaynakSatiri.FindStringSubmatch(yayin.Govde)
	k.GeriAl = strings.HasPrefix(yayin.Baslik, geriAlBasligi)
	if kaynak == nil || !k.GeriAl && !strings.HasPrefix(yayin.Baslik, yayinBasligi) {
		return errors.New("yayın PR'ının metni beklenen biçimde değil")
	}
	k.Kaynak = kaynak[1]
	if k.GeriAl {
		return nil
	}
	for _, m := range prSatiri.FindAllStringSubmatch(yayin.Govde, -1) {
		yol := politika.Sahip + "/" + k.Urun + "/pulls/" + m[1]
		p, okundu := prlar[yol]
		if !okundu {
			no, err := strconv.Atoi(m[1])
			if err != nil {
				return errors.New("PR numarası geçersiz")
			}
			var x prYaniti
			if err := i.al(ctx, yol, &x); err != nil {
				return err
			}
			if x.No != no || x.Birlesme == nil || x.Taban.Dal != politika.AnaDal {
				return fmt.Errorf("#%d main'e birleşmiş görünmüyor", no)
			}
			p = PR{No: no, Birlesme: *x.Birlesme}
			prlar[yol] = p
		}
		k.PRlar = append(k.PRlar, p)
	}
	if len(k.PRlar) == 0 {
		return errors.New("yayın PR'ında değişiklik listesi yok")
	}
	return nil
}

// Yaz raporu tek issue'ya yazar: iş akışının daha önce açtığı issue varsa metnini değiştirir (kapatılmışsa
// yeniden açar), yoksa yenisini açar.
func (i *Istemci) Yaz(ctx context.Context, metin string) error {
	const issuelar = politika.TamDepo + "/issues"
	for s := 1; s <= enCokSayfa; s++ {
		var sayfa []struct {
			No    int             `json:"number"`
			Govde string          `json:"body"`
			Yazan github.Kisi     `json:"user"`
			PR    json.RawMessage `json:"pull_request"`
		}
		yol := fmt.Sprintf("%s?state=all&creator=%s&sort=created&direction=asc&per_page=%d&page=%d", issuelar, url.QueryEscape(issueYazan), sayfaBoyu, s)
		if err := i.al(ctx, yol, &sayfa); err != nil {
			return err
		}
		for _, x := range sayfa {
			if x.No > 0 && x.PR == nil && x.Yazan.Login == issueYazan && x.Yazan.Tur == "Bot" && strings.HasPrefix(x.Govde, isaret) {
				return i.istek(ctx, http.MethodPatch, fmt.Sprintf("%s/%d", issuelar, x.No), map[string]any{"body": metin, "state": "open"}, http.StatusOK, &struct{}{})
			}
		}
		if len(sayfa) < sayfaBoyu {
			return i.istek(ctx, http.MethodPost, issuelar, map[string]any{"title": issueAdi, "body": metin}, http.StatusCreated, &struct{}{})
		}
	}
	return fmt.Errorf("issue listesi %d sayfadan uzun, yeni issue açılmadı", enCokSayfa)
}
