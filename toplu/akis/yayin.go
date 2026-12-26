package akis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/skylab-kulubu/skylab-infra/agent/kayit"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/imaj"
	"github.com/skylab-kulubu/skylab-infra/toplu/urun"
)

// Bekleme sınırları. Toplamı iş akışındaki yayin işinin süresinden kısa kalmalı: iş yarıda kesilirse dağıtım kaydı
// kapatılamaz.
const (
	aralik = 15 * time.Second
	// hazirlikSuresi ajanın sunucudaki ortak kilidi en çok 60 dakika beklemesini kapsar.
	hazirlikSuresi = 90 * time.Minute
	prSuresi       = 40 * time.Minute
	// kosuArama production'a giren commit için GHCR koşusunun listede görünmesine tanınan süredir.
	kosuArama  = 3 * time.Minute
	kosuSuresi = 30 * time.Minute
	// ajanPayi: ajan yazıma hazırlığın ömrünün son anında da başlayabilir. Ondan sonra en çok ortak kilidi bekler
	// (60 dakika) ya da başladığı yazımı bitirir (geri dönüş ve kuyruk dahil 30 dakika).
	ajanPayi     = 65 * time.Minute
	okumaSuresi  = 5 * time.Minute
	surumSuresi  = 15 * time.Minute
	toparlanma   = time.Minute
	denemeSayisi = 3
	// GitHub PR başlığında 256 karakter kabul eder. Squash commit'inin başlığına " (#N)" da eklenir.
	enUzunBaslik = 240
)

type dagitim struct {
	Ref        string    `json:"ref"`
	Ortam      string    `json:"environment"`
	Gorev      string    `json:"task"`
	Otomatik   bool      `json:"auto_merge"`
	Denetimler []string  `json:"required_contexts"`
	Yuk        kayit.Yuk `json:"payload"`
}

// TeslimAdayi, çağıranın onayı ve aynı denemenin yapıtını doğrulamasından
// sonra kanıtları yeniden okur. Dönen gövde dağıtım kaydının isteğidir. Kayıt açmaz.
func TeslimAdayi(ctx context.Context, g Girdi, o Okuyucu, ham []byte, beklenen, kanitOzeti string, saat func() time.Time) (Cikti, json.RawMessage, error) {
	if saat == nil || len(g.Urunler) != 1 {
		return Cikti{}, nil, errGirdi
	}
	if _, ok := urun.Bul(g.Urunler[0].Ad); !ok {
		return Cikti{}, nil, errGirdi
	}
	c, err := Dogrula(ctx, g, o, ham, beklenen, kanitOzeti)
	if err != nil {
		return Cikti{}, nil, err
	}
	p, err := plan.Ayristir(c.Plan)
	if err != nil || p.Ortam != politika.OrtamProduction {
		return Cikti{}, nil, errPlan
	}
	// Kaydın ref'i platform deposundaki iş akışının commit'idir.
	// Ürünün kaynak SHA'sı planda, kanıt özeti onay işinde kalır.
	an := saat()
	if ctx.Err() != nil || an.Before(g.Simdi) || !an.Before(p.SonGecerlilik) || c.Ozet != beklenen || plan.Ozet(ham) != beklenen {
		return Cikti{}, nil, errPlan
	}
	govde, err := json.Marshal(dagitim{
		Ref: p.KaynakCommit, Ortam: p.Ortam, Gorev: "deploy:toplu", Denetimler: []string{},
		Yuk: kayit.Yuk{Surum: 1, Kosu: p.Kosu, Deneme: p.Deneme, PlanSHA256: c.Ozet},
	})
	if err != nil {
		return Cikti{}, nil, errPlan
	}
	return c, govde, nil
}

// yayin onaylanan tek ürünün yazım sırasıdır.
type yayin struct {
	y      Yazar
	o      Okuyucu
	g      Girdi
	c      Cikti
	u      plan.Urun
	urun   urun.Urun
	iz     string
	hazir  hazirlikKaniti
	acikPR int // Birleşmemiş yayın PR'ı.
	sonuc  Sonuc
}

// Yayinla onaylanmış planı yayına çıkarır: dağıtım kaydı, ajanın hazırlığı, yayın PR'ı ve squash, imaj terfisi,
// ajana bildirim, ajanın sonucu, sürüm. Onayı ve yapıtı çağıran doğrular (TeslimAdayi ile aynı koşul).
//
// Ajana "terfi tamam" denene kadar sunucuda hiçbir şey değişmez. O ana kadar duran yayında dağıtım kaydı hatayla
// kapatılır, böylece ajan bekleyip durmaz. Sonrasında kaydı yalnız ajan kapatır.
func Yayinla(ctx context.Context, g Girdi, o Okuyucu, ham []byte, beklenen, kanitOzeti string, y Yazar) (Sonuc, error) {
	if y == nil || !g.Gercek {
		return Sonuc{}, errGirdi
	}
	c, govde, err := TeslimAdayi(ctx, g, o, ham, beklenen, kanitOzeti, y.Simdi)
	if err != nil {
		return Sonuc{}, err
	}
	p, err := plan.Ayristir(c.Plan)
	if err != nil {
		return Sonuc{}, errPlan
	}
	hedef, _ := urun.Bul(p.Urunler[0].Ad) // TeslimAdayi tabloda olduğunu denetledi.
	v := &yayin{y: y, o: o, g: g, c: c, u: p.Urunler[0], urun: hedef, iz: fmt.Sprintf("(toplu %d)", p.Kosu)}
	d, err := kayitAc(ctx, y, govde, p.SonGecerlilik)
	if err != nil {
		return Sonuc{}, err
	}
	v.sonuc.Kayit = d.ID
	if err := v.yurut(ctx, d, p.SonGecerlilik); err != nil {
		v.toparla(ctx, d, err)
		return v.sonuc, err
	}
	if g.GeriAl { // Önceki kaynağa dönüş yeni bir sürüm değildir.
		return v.sonuc, nil
	}
	ctx, iptal := context.WithTimeout(ctx, surumSuresi)
	defer iptal()
	v.sonuc.Surum, err = y.Surum(ctx, c.Kanitlar[0], v.sonuc.Production)
	if err != nil {
		return v.sonuc, fmt.Errorf("yayın tamamlandı, sürüm açılamadı: %w", err)
	}
	return v.sonuc, nil
}

func (v *yayin) yurut(ctx context.Context, d kayitYaniti, bitis time.Time) error {
	var err error
	if v.hazir, err = d.hazirligiBekle(ctx, v.y, bitis); err != nil {
		return err
	}
	if err := v.terfiEt(ctx); err != nil {
		return err
	}
	bildirim, err := v.hazir.terfiyiBildir(ctx, v.y)
	if !errors.Is(err, errBildirilmedi) {
		v.sonuc.Evre = EvreTeslim
	}
	if err != nil {
		return err
	}
	if err := v.hazir.sonucuBekle(ctx, v.y, bildirim); err != nil {
		return err
	}
	v.sonuc.Evre = EvreYayinda
	return nil
}

// toparla ajana terfi bildirilmediyse kaydı kapatır ve birleşmemiş PR'ı kaldırır. Koşu iptal edilmiş olsa da kısa bir
// süre çalışır. Yazılamazsa ajan hazırlığı eskiyince kendiliğinden bırakır.
func (v *yayin) toparla(ctx context.Context, d kayitYaniti, neden error) {
	ctx, iptal := context.WithTimeout(context.WithoutCancel(ctx), toparlanma)
	defer iptal()
	if v.sonuc.Evre < EvreTeslim && !errors.Is(neden, errAjan) { // Ajan durduysa kaydı kendisi kapatmıştır.
		aciklama := "toplu yayın durdu, production dalı değişmedi"
		if v.sonuc.Evre == EvreBirlesti {
			aciklama = "toplu yayın durdu, production dalı ilerledi, sunucuya bildirilmedi"
		}
		_ = v.dene(ctx, func() error {
			var s durumYaniti
			r, err := v.y.DurumYaz(ctx, d.ID, "failure", aciklama)
			if !yanitOku(r, err, "POST", d.Durumlar, 201, &s) {
				return errOkunamadi
			}
			return nil
		})
	}
	if v.acikPR > 0 {
		_ = v.y.Temizle(ctx, v.acikPR)
	}
}

// terfiEt onaylanan ağacı production dalına, test edilen imajı production etiketine taşır. Birleşme GHCR koşusu
// başlatmadıysa aynı ağaçla bir kez daha birleştirir; o PR da aynı kapılardan geçer.
func (v *yayin) terfiEt(ctx context.Context) error {
	taban := v.u.OncekiProduction
	for tur := 1; ; tur++ {
		if err := v.birlestir(ctx, tur, taban); err != nil {
			return err
		}
		err := v.terfiBekle(ctx)
		if !errors.Is(err, imaj.ErrKosuYok) || tur == 2 {
			return err
		}
		taban = v.sonuc.Production
	}
}

func (v *yayin) birlestir(ctx context.Context, tur int, taban string) error {
	baslik, govde := v.metin(taban)
	no, err := v.y.PRAc(ctx, PRIstegi{Dal: fmt.Sprintf("release/toplu-%d-%d-%d", v.g.Kosu, v.g.Deneme, tur),
		Baslik: baslik, Govde: govde, Agac: v.u.Agac, Ebeveyn: taban})
	if err != nil || no <= 0 {
		return errors.New("yayın PR'ı açılamadı")
	}
	v.sonuc.PR, v.acikPR = no, no
	var pr YayinPR
	err = bekle(ctx, v.y, prSuresi, "yayın PR'ının denetimleri", func() (bool, error) {
		okunan, err := v.y.PRDurumu(ctx, no)
		if err != nil {
			return false, nil
		}
		pr = okunan
		if pr.No != no || !pr.ayni(v.u, taban, v.iz) {
			return false, errors.New("yayın PR'ı, production dalı veya production imajı değişti")
		}
		if pr.dustu() {
			return false, errors.New("yayın PR'ının denetimleri geçmedi")
		}
		return pr.yesil(), nil
	})
	if err != nil {
		return err
	}
	if tur == 1 {
		// Hazırlık ve denetimler beklenirken bir etiket veya imaj değişmiş olabilir.
		g := v.g
		g.Simdi = v.y.Simdi()
		err := v.dene(ctx, func() error {
			_, err := Dogrula(ctx, g, v.o, v.c.Plan, v.c.Ozet, v.c.KanitOzeti)
			return err
		})
		if err != nil {
			return err
		}
	}
	if v.dene(ctx, func() error { return imaj.TerfiOncesi(ctx, v.y, v.urun, v.u.KaynakSHA, v.u.HedefOzet) }) != nil {
		return ErrKanit
	}
	if err := v.hazir.yenidenDogrula(ctx, v.y); err != nil {
		return err
	}
	// İmza doğrulanırken PR, production dalı veya production imajı değişebilir.
	err = v.dene(ctx, func() error {
		guncel, err := v.y.PRDurumu(ctx, no)
		if err != nil || guncel.No != no || guncel.BasSHA != pr.BasSHA || !guncel.ayni(v.u, taban, v.iz) || !guncel.yesil() ||
			!v.hazir.gecerli(ctx, v.y.Simdi()) {
			return errors.New("birleştirmeden önce yayın koşulları değişti")
		}
		return nil
	})
	if err != nil {
		return err
	}
	son, err := v.y.Birlestir(ctx, no, pr.BasSHA, fmt.Sprintf("%s (#%d)", baslik, no),
		fmt.Sprintf("Kaynak %s, ağaç %s.", v.u.KaynakSHA, v.u.Agac))
	if errors.Is(err, ErrBirlesmedi) {
		return ErrBirlesmedi
	}
	v.sonuc.Evre, v.acikPR = EvreBirlesti, 0
	if err != nil || !son.uygun(v.u.Agac, taban, v.iz) {
		return errors.New("birleşen ağacın, ebeveynin veya yayın izinin kanıtı eksik")
	}
	v.sonuc.Production = son.SHA
	_ = v.y.Temizle(ctx, no) // Yalnız dalı siler. Kalması yayını etkilemez.
	return nil
}

// terfiBekle GHCR koşusunun test edilmiş imajı production etiketine taşımasını bekler.
func (v *yayin) terfiBekle(ctx context.Context) error {
	bas := v.y.Simdi()
	return bekle(ctx, v.y, kosuSuresi, "imaj terfisi", func() (bool, error) {
		err := imaj.Terfi(ctx, v.y, v.urun, v.u.KaynakSHA, v.sonuc.Production, v.u.HedefOzet)
		switch {
		case errors.Is(err, imaj.ErrKosuYok):
			if v.y.Simdi().Sub(bas) < kosuArama {
				return false, nil
			}
			return false, err
		case errors.Is(err, imaj.ErrHenuz):
			return false, nil
		case err != nil:
			return false, fmt.Errorf("imaj terfisi doğrulanamadı: %w", err)
		}
		return true, nil
	})
}

// metin yayın PR'ının başlığı ve gövdesidir. Ürün deposu herkese açıktır.
func (v *yayin) metin(taban string) (baslik, govde string) {
	var nolar, liste strings.Builder
	for _, k := range v.c.Kanitlar {
		for _, pr := range k.Kapsam {
			fmt.Fprintf(&nolar, " #%d", pr.No)
			fmt.Fprintf(&liste, "- #%d\n", pr.No)
		}
	}
	ne := "Yayın"
	if v.g.GeriAl {
		ne = "Geri alma"
	}
	bas := fmt.Sprintf("%s: main (%.7s) production'a — %s", ne, v.u.KaynakSHA, v.u.Ad)
	if baslik = bas + nolar.String() + " " + v.iz; utf8.RuneCountInString(baslik) > enUzunBaslik {
		baslik = fmt.Sprintf("%s %d PR %s", bas, strings.Count(nolar.String(), "#"), v.iz)
	}
	goc := "Göç yok."
	if v.u.Gocler.Var() {
		var l []string
		for _, x := range v.c.Kanitlar[0].Gocler {
			if !x.KaynaktaYok {
				l = append(l, kod(x.Dosya))
			}
		}
		goc = "Göçler: " + strings.Join(l, ", ") + "."
	}
	govde = fmt.Sprintf("Kaynak %s (main), ağaç %s; önceki production %s. Kaynağın ağacının tek squash commit'i (ağaç eşit).\n\n%s\n"+
		"Yeniden derleme yok: main'de test edilen imaj (sha-%.7s, `%s`) production etiketine terfi eder.\n%s\n"+
		"Koşu: https://github.com/%s/actions/runs/%d\n",
		v.u.KaynakSHA, v.u.Agac, taban, liste.String(), v.u.KaynakSHA, v.u.HedefOzet, goc, politika.TamDepo, v.g.Kosu)
	return baslik, govde
}

// dene salt okur bir denetimi ya da yinelenmesi zararsız bir yazımı birkaç kez dener.
func (v *yayin) dene(ctx context.Context, f func() error) error {
	var err error
	for i := range denemeSayisi {
		if i > 0 && v.y.Uyu(ctx, aralik) != nil {
			return errIptal
		}
		if err = f(); err == nil {
			return nil
		}
	}
	return err
}

// bekle f tamam diyene ya da hata dönene kadar yineler.
func bekle(ctx context.Context, y Yazar, sure time.Duration, ne string, f func() (bool, error)) error {
	bitis := y.Simdi().Add(sure)
	for {
		if ctx.Err() != nil {
			return errIptal
		}
		if tamam, err := f(); tamam || err != nil {
			return err
		}
		if !y.Simdi().Before(bitis) {
			return fmt.Errorf("%s %d dakikada tamamlanmadı", ne, int(sure.Minutes()))
		}
		if y.Uyu(ctx, aralik) != nil {
			return errIptal
		}
	}
}
