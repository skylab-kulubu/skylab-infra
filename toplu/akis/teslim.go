package akis

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/kayit"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

const (
	kayitlar     = github.VarsayilanTaban + "/repos/" + politika.TamDepo + "/deployments"
	enBuyukYanit = 1 << 20
	// Bir kayıtta en çok beş durum olur: bekleme, "hazırlık tamam", "terfi tamam", bekleme, sonuç.
	enCokDurum  = 5
	hazirMesaji = github.HazirlikTamam
	terfiMesaji = github.TerfiTamam
)

type kayitYaniti struct {
	github.Dagitim
	URL      string `json:"url"`
	Durumlar string `json:"statuses_url"`
}

type durumYaniti struct {
	github.DagitimDurumu
	ID    int64  `json:"id"`
	Kayit string `json:"deployment_url"`
	URL   string `json:"url,omitempty"`
	Ortam string `json:"environment,omitempty"`
}

func (s durumYaniti) ait(d kayitYaniti) bool {
	return s.ID > 0 && s.Kayit == d.URL &&
		(s.URL == "" || s.URL == d.Durumlar+"/"+strconv.FormatInt(s.ID, 10)) &&
		(s.Ortam == "" || s.Ortam == d.Ortam)
}

// yanitOku bir HTTP yanıtı tüketir. Yönlendirme, yarım yanıt, birden
// fazla sayfa veya çelişen alan varsa çağıran aynı yazımı tekrarlamaz.
func yanitOku(r *http.Response, err error, yontem, yol string, kod int, v any) bool {
	if r == nil || r.Body == nil {
		return false
	}
	defer r.Body.Close()
	if err != nil || r.StatusCode != kod || r.Request == nil || r.Request.Response != nil ||
		r.Request.Method != yontem || r.Request.URL == nil || r.Request.URL.String() != yol ||
		r.ContentLength > enBuyukYanit {
		return false
	}
	for _, bag := range r.Header.Values("Link") {
		if bag != "" {
			return false
		}
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, enBuyukYanit+1))
	return err == nil && len(b) <= enBuyukYanit && (r.ContentLength == -1 || r.ContentLength == int64(len(b))) &&
		utf8.Valid(b) && plan.KatiAnahtarlar(b) == nil && json.Unmarshal(b, v) == nil
}

// Yalnız tam saniyeli yanıtta isteğin saniye altı farkını yok say.
// Aynı saniyedeki sıra, durum listesi ve tekil kimliklerle doğrulanır.
func aralikta(t, baslangic, simdi time.Time) bool {
	alt := baslangic
	if t.Nanosecond() == 0 {
		alt = baslangic.Truncate(time.Second)
	}
	return !t.IsZero() && !simdi.Before(baslangic) && !t.Before(alt) && !t.After(simdi)
}

func (d kayitYaniti) eslesir(istek dagitim, baslangic, simdi time.Time) bool {
	k, ok := politika.KuralBul(d.Ortam, d.Gorev)
	if !ok || k.Tur != politika.Toplu || d.ID <= 0 || d.Olusturan.Login != k.Olusturan || d.Olusturan.Tur != "Bot" || d.Olusturan.ID <= 0 ||
		d.Ref != istek.Ref || d.SHA != d.Ref || d.Gorev != istek.Gorev || d.Ortam != istek.Ortam || !aralikta(d.Olusturma, baslangic, simdi) ||
		d.URL != kayitlar+"/"+strconv.FormatInt(d.ID, 10) || d.Durumlar != d.URL+"/statuses" {
		return false
	}
	// Dış nesnede GitHub'ın ek alanları olabilir. Yük yalnız onaylanan
	// dört alanı içerir. Anahtar sırası önemli değildir.
	var yuk kayit.Yuk
	dec := json.NewDecoder(bytes.NewReader(d.Yuk))
	dec.DisallowUnknownFields()
	return dec.Decode(&yuk) == nil && yuk == istek.Yuk
}

func (d kayitYaniti) durumlar(ctx context.Context, y provaYazari, bitis time.Time) ([]durumYaniti, error) {
	var liste []durumYaniti
	r, err := y.durumlariOku(ctx, d.ID)
	if !yanitOku(r, err, "GET", d.Durumlar+"?per_page=100", 200, &liste) || ctx.Err() != nil || len(liste) == 0 || len(liste) > enCokDurum {
		return nil, errors.New("dağıtım durumları doğrulanamadı")
	}
	son := y.simdi()
	if !son.Before(bitis) {
		return nil, errPlan
	}
	// GitHub en yeni durumu önce verir. Daha yeni bir hatayı atlayıp
	// eski başarıyı seçme.
	goruldu := make(map[int64]bool)
	for _, s := range liste {
		if !s.ait(d) || goruldu[s.ID] || s.Olusturma.Before(d.Olusturma) || s.Olusturma.After(son) {
			return nil, errors.New("dağıtım durumu kayıtla uyuşmuyor")
		}
		goruldu[s.ID] = true
		son = s.Olusturma
	}
	return liste, nil
}

func (d kayitYaniti) hazirlik(ctx context.Context, y provaYazari, bitis time.Time) ([]durumYaniti, error) {
	liste, err := d.durumlar(ctx, y, bitis)
	if err != nil {
		return nil, err
	}
	h := liste[0]
	if len(liste) > 2 || h.Olusturan.Login != politika.AjanBot || h.Olusturan.Tur != "Bot" || h.Olusturan.ID <= 0 ||
		h.Olusturan.ID == d.Olusturan.ID || h.Durum != "in_progress" || h.Aciklama != hazirMesaji ||
		(len(liste) == 2 && (liste[1].Durum != "queued" || liste[1].Olusturan != h.Olusturan)) {
		return nil, errors.New("hazırlık doğrulanamadı")
	}
	return liste, nil
}

type hazirlikKaniti struct {
	kayit            kayitYaniti
	ilk              []durumYaniti
	baslangic, bitis time.Time
}

func hazirligiAl(ctx context.Context, y provaYazari, govde json.RawMessage, simdi, bitis time.Time) (hazirlikKaniti, error) {
	var istek dagitim
	baslangic := y.simdi()
	if ctx.Err() != nil || baslangic.Before(simdi) || !baslangic.Before(bitis) || json.Unmarshal(govde, &istek) != nil {
		return hazirlikKaniti{}, errPlan
	}
	var d kayitYaniti
	r, err := y.dagitimAc(ctx, govde)
	if !yanitOku(r, err, "POST", kayitlar, 201, &d) || ctx.Err() != nil {
		return hazirlikKaniti{}, errors.New("dağıtım kaydı doğrulanamadı")
	}
	an := y.simdi()
	if !d.eslesir(istek, baslangic, an) || !an.Before(bitis) {
		return hazirlikKaniti{}, errors.New("dağıtım kaydı istekle uyuşmuyor")
	}
	ilk, err := d.hazirlik(ctx, y, bitis)
	if err != nil {
		return hazirlikKaniti{}, err
	}
	return hazirlikKaniti{kayit: d, ilk: ilk, baslangic: baslangic, bitis: bitis}, nil
}

func (k hazirlikKaniti) gecerli(ctx context.Context, an time.Time) bool {
	return ctx.Err() == nil && len(k.ilk) > 0 && !an.Before(k.baslangic) && an.Before(k.bitis) &&
		!an.Before(k.ilk[0].Olusturma) && an.Sub(k.ilk[0].Olusturma) <= 3*time.Hour
}

// İmza veya imaj beklenirken ajanın son durumu değişmişse dur.
func (k hazirlikKaniti) yenidenDogrula(ctx context.Context, y provaYazari) bool {
	if !k.gecerli(ctx, y.simdi()) {
		return false
	}
	son, err := k.kayit.hazirlik(ctx, y, k.bitis)
	return err == nil && slices.Equal(son, k.ilk) && k.gecerli(ctx, y.simdi())
}

// Aynı kayıtta yalnız yayın uygulamasının teyit edilmiş bildiriminden
// sonraki ajan başarısı geçerlidir. Sadece eski bir başarı yetmez.
func (k hazirlikKaniti) terfiyiBildir(ctx context.Context, y provaYazari) error {
	if !k.yenidenDogrula(ctx, y) {
		return errors.New("terfiden önce hazırlık değişti")
	}
	d := k.kayit
	an := y.simdi()
	if !k.gecerli(ctx, an) {
		return errPlan
	}
	var bildirim durumYaniti
	r, err := y.bildir(ctx, d.ID, terfiMesaji)
	if !yanitOku(r, err, "POST", d.Durumlar, 201, &bildirim) || !bildirim.ait(d) ||
		bildirim.Olusturan != d.Olusturan || bildirim.Durum != "in_progress" || bildirim.Aciklama != terfiMesaji ||
		!aralikta(bildirim.Olusturma, an, y.simdi()) || !k.gecerli(ctx, y.simdi()) {
		return errors.New("terfi bildirimi doğrulanamadı")
	}
	son, err := d.durumlar(ctx, y, k.bitis)
	if err != nil || len(son) < len(k.ilk)+2 || !k.sonrasi(son, bildirim) || son[0].Durum != "success" {
		return errors.New("ajan yayını doğrulamadı")
	}
	return nil
}

// sonrasi terfi bildiriminden sonraki durumları denetler. Bildirim ve hazırlık aynen durmalı, üstlerinde yalnız
// hazırlığı yapan ajanın yazdıkları olmalı: en çok bir "queued" (sunucunun ortak kilidini bekliyor, sonuç değildir) ve
// onun da üstünde en çok bir sonuç.
func (k hazirlikKaniti) sonrasi(liste []durumYaniti, bildirim durumYaniti) bool {
	n := len(liste) - len(k.ilk) - 1
	if n < 0 || n > 2 || liste[n] != bildirim || !slices.Equal(liste[n+1:], k.ilk) {
		return false
	}
	for i, s := range liste[:n] {
		sonuc := i == 0 && (s.Durum == "success" || s.Durum == "failure")
		bekleme := i == n-1 && s.Durum == "queued"
		if s.Olusturan != k.ilk[0].Olusturan || !sonuc && !bekleme {
			return false
		}
	}
	return true
}
