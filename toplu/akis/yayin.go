package akis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/kayit"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/imaj"
)

// Gölge ajan GitHub'a durum yazamaz. Onaydan sonraki yazma sırası
// yalnız bellek içi provada çalışır. Komutun buraya giriş noktası yoktur.
type provaYazari interface {
	imaj.Okuyucu
	simdi() time.Time
	dagitimAc(json.RawMessage) (int64, error)
	durum(id int64) (github.DagitimDurumu, error)
	prHazirla(plan.Urun, string) (yayinPR, error)
	prDurumu(no int) (yayinPR, error)
	squash(no int, basSHA, iz string) (commit, error)
	bosCommit(ebeveyn, iz string) (commit, error)
	bildir(id int64, aciklama string) error
	surum(plan.Urun, string) (bool, error)
}

type dagitim struct {
	Ref        string    `json:"ref"`
	Ortam      string    `json:"environment"`
	Gorev      string    `json:"task"`
	Otomatik   bool      `json:"auto_merge"`
	Denetimler []string  `json:"required_contexts"`
	Yuk        kayit.Yuk `json:"payload"`
}

// TeslimAdayi, çağıranın onayı ve aynı denemenin yapıtını doğrulamasından
// sonra kanıtları yeniden okur. Taslak yalnız bellekte kalır. Kayıt açmaz.
func TeslimAdayi(ctx context.Context, g Girdi, o Okuyucu, ham []byte, beklenen, kanitOzeti string, saat func() time.Time) (Cikti, json.RawMessage, error) {
	if saat == nil || len(g.Urunler) != 1 || g.Urunler[0].Ad != "skymail-frontend" {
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

type commit struct{ SHA, Agac, Ebeveyn, Konu string }

func (c commit) uygun(agac, ebeveyn, iz string) bool {
	return sha.MatchString(c.SHA) && c.SHA != ebeveyn && c.Agac == agac &&
		c.Ebeveyn == ebeveyn && !strings.ContainsAny(c.Konu, "\r\n") && strings.Contains(c.Konu, iz)
}

type yayinPR struct {
	No                            int
	Aday                          commit
	Baslik, BasSHA, Taban         string
	Acik                          bool
	Kontroller, Gate, Birlestirme string
	Production, Ozet              string
}

func (pr yayinPR) uygun(u plan.Urun, iz string) bool {
	return pr.No > 0 && pr.Acik && pr.Taban == "production" && strings.Contains(pr.Baslik, iz) &&
		pr.Aday.uygun(u.Agac, u.OncekiProduction, iz) && pr.BasSHA == pr.Aday.SHA &&
		pr.Kontroller == "success" && pr.Gate == "success" &&
		(pr.Birlestirme == "CLEAN" || pr.Birlestirme == "HAS_HOOKS") &&
		pr.Production == u.OncekiProduction && pr.Ozet == u.OncekiOzet
}

func guvenilir(d github.DagitimDurumu, baslangic, simdi time.Time) bool {
	return d.Olusturan.Login == "skylab-deployer[bot]" && d.Olusturan.Tur == "Bot" &&
		!d.Olusturma.Before(baslangic) && !d.Olusturma.After(simdi)
}

func yayinProvasi(ctx context.Context, g Girdi, o Okuyucu, c Cikti, onay politika.Kisi, yetkili func(string, int64) bool, y provaYazari) (string, error) {
	if y == nil || yetkili == nil || !yetkili(onay.Login, onay.ID) {
		return "", errors.New("ortam onayı yok")
	}
	dogrulanan, govde, err := TeslimAdayi(ctx, g, o, c.Plan, c.Ozet, c.KanitOzeti, y.simdi)
	if err != nil {
		return "", err
	}
	p, err := plan.Ayristir(dogrulanan.Plan)
	baslangic := y.simdi()
	if err != nil || ctx.Err() != nil || baslangic.Before(g.Simdi) || !baslangic.Before(p.SonGecerlilik) {
		return "", errPlan
	}
	id, err := y.dagitimAc(govde)
	if err != nil || id <= 0 {
		return "", errors.New("dağıtım kaydı açılamadı")
	}
	h, err := y.durum(id)
	if err != nil || !guvenilir(h, baslangic, y.simdi()) || h.Durum != "in_progress" || h.Aciklama != "hazırlık tamam" {
		return "", errors.New("hazırlık doğrulanamadı")
	}
	taze := func() bool {
		an := y.simdi()
		return ctx.Err() == nil && an.Before(p.SonGecerlilik) && !an.Before(h.Olusturma) && an.Sub(h.Olusturma) <= 3*time.Hour
	}
	iz := fmt.Sprintf("(toplu %d)", p.Kosu)
	hedefler := make([]string, len(p.Urunler))
	for i, u := range p.Urunler {
		if !taze() {
			return "", errPlan
		}
		hedefler[i], err = terfiEt(ctx, y, u, iz, taze)
		if err != nil {
			return "", err
		}
	}
	bildirim := y.simdi()
	if !taze() || y.bildir(id, "terfi tamam") != nil {
		return "", errors.New("terfi bildirilemedi")
	}
	son, err := y.durum(id)
	if err != nil || !guvenilir(son, bildirim, y.simdi()) || son.Durum != "success" {
		return "", errors.New("ajan yayını doğrulamadı")
	}
	sonuc := "GEÇTİ"
	for i, u := range p.Urunler {
		if ctx.Err() != nil || !y.simdi().Before(p.SonGecerlilik) {
			return "", errPlan
		}
		ok, err := y.surum(u, hedefler[i])
		if err != nil {
			return "", errors.New("sürüm oluşturulamadı")
		}
		if !ok { // Ortak sürüm iş akışı üründe henüz yok.
			sonuc = "BEKLİYOR"
		}
	}
	return sonuc, nil
}

func terfiEt(ctx context.Context, y provaYazari, u plan.Urun, iz string, taze func() bool) (string, error) {
	baslangic := y.simdi()
	pr, err := y.prHazirla(u, iz)
	if err != nil || !pr.uygun(u, iz) || y.simdi().Sub(baslangic) > 40*time.Minute || !taze() {
		return "", errors.New("yayın PR'ı doğrulanamadı")
	}
	if imaj.TerfiOncesi(ctx, y, u.KaynakSHA, u.HedefOzet) != nil || !taze() {
		return "", ErrKanit
	}
	// İmza doğrulanırken PR, production dalı veya production imajı değişebilir.
	guncel, err := y.prDurumu(pr.No)
	if err != nil || guncel.No != pr.No || guncel.BasSHA != pr.BasSHA || !guncel.uygun(u, iz) || !taze() {
		return "", errors.New("birleştirmeden önce yayın koşulları değişti")
	}
	son, err := y.squash(pr.No, pr.BasSHA, iz)
	if err != nil || !son.uygun(u.Agac, u.OncekiProduction, iz) {
		return "", errors.New("birleşen ağacın, ebeveynin veya yayın izinin kanıtı eksik")
	}
	birlesme := y.simdi()
	err = imaj.Terfi(ctx, y, u.KaynakSHA, son.SHA, u.HedefOzet)
	// Yalnız doğrulanmış koşu yokluğu tek yeniden denemeye izin verir.
	// Zaman aşımı, HTTP hatası ve belirsiz yazım tekrar edilmez.
	if errors.Is(err, imaj.ErrKosuYok) && y.simdi().Sub(birlesme) >= 3*time.Minute && taze() {
		if imaj.TerfiOncesi(ctx, y, u.KaynakSHA, u.HedefOzet) != nil || !taze() {
			return "", ErrKanit
		}
		yeni, hata := y.bosCommit(son.SHA, iz)
		if hata != nil || !yeni.uygun(u.Agac, son.SHA, iz) {
			return "", errors.New("yeniden tetikleme doğrulanamadı")
		}
		son = yeni
		err = imaj.Terfi(ctx, y, u.KaynakSHA, son.SHA, u.HedefOzet)
	}
	if err != nil {
		return "", ErrKanit
	}
	return son.SHA, nil
}
