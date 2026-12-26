package ajan

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/skylab-kulubu/skylab-infra/agent/adim"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/uygula"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

// Dokumcu yayın öncesi dökümü alır (veritabani.Dokumcu; testte sahte).
type Dokumcu interface {
	Al(ctx context.Context, v politika.Veritabani) (veritabani.Dokum, error)
	Saglam(x veritabani.Dokum) error
	Taze(x veritabani.Dokum) bool
	Temizle() ([]string, error)
}

// dokumDenemesi: döküm art arda bu kadar kez alınamazsa ajan durur.
const dokumDenemesi = 3

// dokumHazirla göç taşıyan yayının dökümünü alır; bu kaydın bir saatten yeni ve sağlam bir dökümü varsa yenisini almaz.
// Hazırlıkta ve göçü başlatacak ilk yazımdan hemen önce, ortak kilit altında çağrılır. Ajan döküm sürerken ölürse günlükte
// kaydı yoktur, baştan alınır.
func (a *Ajan) dokumHazirla(ctx context.Context, k *gunluk.Kayit, u politika.Urun) error {
	if a.Canli.Dokum == nil {
		return &durma{"yayın öncesi döküm alınamıyor: dökümcü yok"}
	}
	x, dusen, err := sonDokum(k, u.Ad)
	if err != nil {
		a.tam("[%d] günlük okunamadı: %v", k.ID, err)
		return &durma{"günlük okunamadı"}
	}
	if x != nil && a.Canli.Dokum.Taze(*x) {
		if err := a.Canli.Dokum.Saglam(*x); err == nil {
			return nil
		} else {
			a.tam("[%d] %s: %v; yenisi alınıyor", k.ID, u.Ad, err)
		}
	}
	yeni, err := a.Canli.Dokum.Al(ctx, u.Veritabani)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		a.tam("[%d] %s: %v", k.ID, u.Ad, err)
		if yerr := k.AdimYaz(adimDokum+u.Ad, gunluk.SonucKaldi, ""); yerr != nil || dusen+1 >= dokumDenemesi {
			return &durma{fmt.Sprintf("yayın öncesi döküm %d denemede alınamadı", dusen+1)}
		}
		return &adim.Bekle{Neden: "yayın öncesi döküm alınamadı; yeniden denenecek"}
	}
	ham, err := json.Marshal(yeni)
	if err == nil {
		err = k.AdimYaz(adimDokum+u.Ad, gunluk.SonucGecti, string(ham))
	}
	if err != nil {
		a.tam("[%d] döküm günlüğe yazılamadı: %v", k.ID, err)
		return &durma{"günlük yazılamadı"}
	}
	a.tam("[%d] %s: döküm %s (sha256 %s)", k.ID, u.Ad, yeni.Yol, yeni.SHA256)
	a.yaz(k.ID, rapor.Yeni("dokum", u.Ad, rapor.Gecti, fmt.Sprintf("yayın öncesi şifreli döküm alındı (%d KB)", (yeni.Boyut+1023)>>10)))
	return nil
}

// sonDokum kaydın bu ürün için aldığı son dökümü ve ondan sonra art arda düşen denemeleri verir.
func sonDokum(k *gunluk.Kayit, urun string) (x *veritabani.Dokum, dusen int, err error) {
	l, err := k.Adimlar()
	for _, s := range l {
		if s.Adim != adimDokum+urun {
			continue
		}
		dusen++
		var y veritabani.Dokum
		if s.Sonuc == gunluk.SonucGecti && json.Unmarshal([]byte(s.Kanit), &y) == nil {
			x, dusen = &y, 0
		}
	}
	return x, dusen, err
}

// dokumTemizle süresi dolan dökümleri siler.
func (a *Ajan) dokumTemizle() {
	if a.Canli == nil || a.Canli.Dokum == nil {
		return
	}
	silinen, err := a.Canli.Dokum.Temizle()
	if len(silinen) > 0 {
		a.tam("süresi dolan dökümler silindi: %s", strings.Join(silinen, ", "))
	}
	if err != nil {
		a.tam("eski dökümler silinemedi: %v", err)
	}
}

// geriAlmaYaz yarım kalan yayının geri alma adımlarını günlüğe geçirir: check run ve posta oradan yazılır. Veritabanı olan
// üründe tam komutlar (tam özetler, onarım, dökümün yeri) ayrıca kaydın klasörüne yazılır. Ortak kilit altında çağrılır.
func (a *Ajan) geriAlmaYaz(ctx context.Context, k *gunluk.Kayit, u politika.Urun, pu plan.Urun, s uygula.Sonuc, satirlar []rapor.Satir) {
	var l []string
	for _, x := range satirlar {
		l = append(l, x.Ileti)
	}
	if u.Goc {
		x, _, err := sonDokum(k, u.Ad)
		if err != nil {
			a.tam("[%d] günlük okunamadı: %v", k.ID, err)
		}
		yol, err := k.GeriAlmaYaz(a.Denetci.GeriAlmaKomutlari(ctx, u, pu, s.Neden, s.Donus, x, k.KurtarmaYolu()))
		if err != nil {
			a.tam("[%d] geri alma adımları yazılamadı: %v", k.ID, err)
		} else {
			a.tam("[%d] %s: geri alma adımları %s", k.ID, u.Ad, yol)
			son := rapor.Yeni("geri-alma", u.Ad, rapor.Bilgi, fmt.Sprintf("komutların tamamı sunucuda, günlükte %d klasöründeki geri-alma.txt dosyasında", k.ID))
			a.yaz(k.ID, son)
			l = append(l, son.Ileti)
		}
	}
	ham, err := json.Marshal(l)
	if err == nil {
		err = k.AdimYaz(adimGeriAlma+u.Ad, gunluk.SonucKaldi, string(ham))
	}
	if err != nil {
		a.tam("[%d] geri alma adımları günlüğe yazılamadı: %v", k.ID, err)
	}
}

// geriAlmaSatirlari günlüğe geçirilmiş geri alma adımlarının rapordaki halidir.
func geriAlmaSatirlari(urun, kanit string) (satirlar []rapor.Satir) {
	var l []string
	_ = json.Unmarshal([]byte(kanit), &l)
	for _, ileti := range l {
		satirlar = append(satirlar, rapor.Yeni("geri-alma", urun, rapor.Bilgi, ileti))
	}
	return satirlar
}
