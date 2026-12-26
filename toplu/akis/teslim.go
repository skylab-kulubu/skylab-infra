package akis

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

const (
	kayitlar     = github.VarsayilanTaban + "/repos/" + politika.TamDepo + "/deployments"
	enBuyukYanit = 1 << 20
	hazirMesaji  = github.HazirlikTamam
	terfiMesaji  = github.TerfiTamam
	saatPayi     = time.Minute
)

var (
	errIptal = errors.New("iş iptal edildi veya süresi doldu")
	// errOkunamadi yanıtın alınamadığını ya da bozuk geldiğini söyler.
	errOkunamadi = errors.New("dağıtım durumları okunamadı")
	errDurum     = errors.New("dağıtım durumları beklenen sırada değil")
	// errAjan ajanın kaydı kendisinin kapattığını söyler.
	errAjan = errors.New("sunucudaki ajan durdu")
	// errBildirilmedi ajana terfinin bildirilmediği kesin demektir.
	errBildirilmedi = errors.New("terfi ajana bildirilemedi")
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

// aralikta GitHub'ın zamanının iki yerel an arasına düştüğünü söyler. Koşucunun saati GitHub'ınkiyle birebir aynı
// değildir ve GitHub tam saniye yazar, bu yüzden küçük bir pay vardır.
func aralikta(t, baslangic, simdi time.Time) bool {
	return !t.IsZero() && !t.Before(baslangic.Add(-saatPayi)) && !t.After(simdi.Add(saatPayi))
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

// durumlar kaydın durum listesini okur ve her satırın bu kayda ait olduğunu denetler. Yanıt alınamadıysa
// errOkunamadi döner, o okuma yinelenebilir. Başka hata listenin kendisinin yanlış olduğunu söyler.
func (d kayitYaniti) durumlar(ctx context.Context, y Yazar) ([]durumYaniti, error) {
	var liste []durumYaniti
	r, err := y.DurumlariOku(ctx, d.ID)
	if !yanitOku(r, err, "GET", d.Durumlar+"?per_page=100", 200, &liste) || ctx.Err() != nil {
		return nil, errOkunamadi
	}
	// GitHub en yeni durumu önce verir. Daha yeni bir hatayı atlayıp
	// eski başarıyı seçme.
	son := y.Simdi().Add(saatPayi)
	goruldu := make(map[int64]bool)
	for _, s := range liste {
		if !s.ait(d) || goruldu[s.ID] || s.Olusturma.Before(d.Olusturma) || s.Olusturma.After(son) {
			return nil, errDurum
		}
		goruldu[s.ID] = true
		son = s.Olusturma
	}
	return liste, nil
}

// hazirlik ajanın hazırlığı bitirip bitirmediğini söyler. Ajan daha yazmadıysa veya yalnız sunucunun ortak kilidini
// beklediğini yazdıysa ("queued") hazırlık sürüyordur.
func (d kayitYaniti) hazirlik(liste []durumYaniti) (bool, error) {
	for _, s := range liste {
		if s.Olusturan.Login != politika.AjanBot || s.Olusturan.Tur != "Bot" || s.Olusturan.ID <= 0 ||
			s.Olusturan.ID == d.Olusturan.ID || s.Olusturan != liste[0].Olusturan {
			return false, errDurum
		}
	}
	switch {
	case len(liste) == 0 || len(liste) == 1 && liste[0].Durum == "queued":
		return false, nil
	case liste[0].Durum == "failure":
		return false, ajanDurdu(liste[0])
	case liste[0].Durum == "in_progress" && liste[0].Aciklama == hazirMesaji &&
		(len(liste) == 1 || len(liste) == 2 && liste[1].Durum == "queued"):
		return true, nil
	}
	return false, errDurum
}

// ajanDurdu ajanın hata satırını taşır. Ajan yalnız public metne uygun satır yazar, burada yeniden süzülür.
func ajanDurdu(s durumYaniti) error {
	aciklama := s.Aciklama
	if aciklama == "" || rapor.Temiz(aciklama) != nil {
		aciklama = rapor.GizliIleti
	}
	return fmt.Errorf("%w: %s", errAjan, aciklama)
}

// kayitAc dağıtım kaydını bir kez açar. Yanıt belirsizse yeniden denenmez: açılmış olabilecek kayıtta ajan yalnız
// hazırlık yapar, terfi bildirilmediği için sunucuya yazmaz.
func kayitAc(ctx context.Context, y Yazar, govde json.RawMessage, bitis time.Time) (kayitYaniti, error) {
	var istek dagitim
	baslangic := y.Simdi()
	if ctx.Err() != nil || !baslangic.Before(bitis) || json.Unmarshal(govde, &istek) != nil {
		return kayitYaniti{}, errPlan
	}
	var d kayitYaniti
	r, err := y.DagitimAc(ctx, govde)
	if !yanitOku(r, err, "POST", kayitlar, 201, &d) {
		return kayitYaniti{}, errors.New("dağıtım kaydı doğrulanamadı")
	}
	if !d.eslesir(istek, baslangic, y.Simdi()) {
		return kayitYaniti{}, errors.New("dağıtım kaydı istekle uyuşmuyor")
	}
	return d, nil
}

type hazirlikKaniti struct {
	kayit kayitYaniti
	ilk   []durumYaniti
	bitis time.Time
}

func (d kayitYaniti) hazirligiBekle(ctx context.Context, y Yazar, bitis time.Time) (hazirlikKaniti, error) {
	k := hazirlikKaniti{kayit: d, bitis: bitis}
	err := bekle(ctx, y, hazirlikSuresi, "sunucudaki hazırlık", func() (bool, error) {
		liste, err := d.durumlar(ctx, y)
		if errors.Is(err, errOkunamadi) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		k.ilk = liste
		return d.hazirlik(liste)
	})
	if err == nil && !k.gecerli(ctx, y.Simdi()) {
		err = errPlan
	}
	return k, err
}

// gecerli hazırlığın hâlâ üstüne yazılabilecek kadar yeni, planın da süresinde olduğunu söyler.
func (k hazirlikKaniti) gecerli(ctx context.Context, an time.Time) bool {
	return ctx.Err() == nil && len(k.ilk) > 0 && an.Before(k.bitis) && an.Sub(k.ilk[0].Olusturma) <= politika.HazirlikOmru
}

// İmza veya imaj beklenirken ajanın son durumu değişmişse dur.
func (k hazirlikKaniti) yenidenDogrula(ctx context.Context, y Yazar) error {
	return bekle(ctx, y, okumaSuresi, "dağıtım durumlarının okunması", func() (bool, error) {
		liste, err := k.kayit.durumlar(ctx, y)
		switch {
		case !k.gecerli(ctx, y.Simdi()):
			return false, errors.New("sunucudaki hazırlık eskidi")
		case errors.Is(err, errOkunamadi):
			return false, nil
		case err != nil:
			return false, err
		case len(liste) > 0 && liste[0].Durum == "failure" && liste[0].Olusturan == k.ilk[0].Olusturan:
			return false, ajanDurdu(liste[0])
		case !k.eski(liste):
			return false, errDurum
		}
		return len(liste) == len(k.ilk), nil
	})
}

// eski listenin hazırlıktan sonrasını göstermediğini söyler: ya hazırlığın listesidir ya da onun daha önceki bir hali
// (GitHub yeni yazılanı bazen gecikmeli gösterir).
func (k hazirlikKaniti) eski(liste []durumYaniti) bool {
	return len(liste) <= len(k.ilk) && slices.Equal(liste, k.ilk[len(k.ilk)-len(liste):])
}

// terfiyiBildir kayda "terfi tamam" yazar. Yanıt gelmediyse önce listeye bakar: yazılmışsa onu kullanır, yazılmadığı
// görülürse yeniden yazar. Yazılmadığı kesinse errBildirilmedi döner.
func (k hazirlikKaniti) terfiyiBildir(ctx context.Context, y Yazar) (durumYaniti, error) {
	if err := k.yenidenDogrula(ctx, y); err != nil {
		return durumYaniti{}, fmt.Errorf("%w: %w", errBildirilmedi, err)
	}
	d, baslangic := k.kayit, y.Simdi()
	bizim := func(s durumYaniti) bool {
		return s.ait(d) && s.Olusturan == d.Olusturan && s.Durum == "in_progress" && s.Aciklama == terfiMesaji &&
			aralikta(s.Olusturma, baslangic, y.Simdi())
	}
	for range denemeSayisi {
		var s durumYaniti
		r, err := y.DurumYaz(ctx, d.ID, "in_progress", terfiMesaji)
		if yanitOku(r, err, "POST", d.Durumlar, 201, &s) {
			if !bizim(s) {
				return durumYaniti{}, errDurum
			}
			return s, nil
		}
		var liste []durumYaniti
		err = bekle(ctx, y, okumaSuresi, "terfi bildiriminin okunması", func() (bool, error) {
			if y.Uyu(ctx, aralik) != nil { // Geç işlenen istek listeye girsin.
				return false, errIptal
			}
			var err error
			liste, err = d.durumlar(ctx, y)
			if errors.Is(err, errOkunamadi) {
				return false, nil
			}
			return err == nil, err
		})
		if err != nil {
			return durumYaniti{}, err
		}
		if k.eski(liste) {
			continue
		}
		if n := len(liste) - len(k.ilk) - 1; n >= 0 && bizim(liste[n]) && k.sonrasi(liste, liste[n]) {
			return liste[n], nil
		}
		return durumYaniti{}, errDurum
	}
	return durumYaniti{}, errBildirilmedi
}

// sonucuBekle ajanın sonucunu bekler. Ajan ortak kilidi bekleyebilir ("queued" sonuç değildir) ve Dokploy'un başlatmadığı
// dağıtımı yeniden deneyebilir. Bunların hepsi hazırlığın ömrüyle sınırlıdır, bekleme de ona göre biter.
//
// Aynı kayıtta yalnız yayın uygulamasının teyit edilmiş bildiriminden
// sonraki ajan başarısı geçerlidir. Sadece eski bir başarı yetmez.
func (k hazirlikKaniti) sonucuBekle(ctx context.Context, y Yazar, bildirim durumYaniti) error {
	sure := k.ilk[0].Olusturma.Add(politika.HazirlikOmru + ajanPayi).Sub(y.Simdi())
	return bekle(ctx, y, sure, "sunucudaki uygulama", func() (bool, error) {
		liste, err := k.kayit.durumlar(ctx, y)
		switch {
		case errors.Is(err, errOkunamadi):
			return false, nil
		case err != nil:
			return false, err
		case k.eski(liste):
			return false, nil
		case !k.sonrasi(liste, bildirim):
			return false, errDurum
		case liste[0].Durum == "failure":
			return false, ajanDurdu(liste[0])
		}
		return liste[0].Durum == "success", nil
	})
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
