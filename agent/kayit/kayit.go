// Package kayit, sunucudaki yayın ajanının ilk adımıdır: GitHub'daki bir dağıtım kaydının (Deployment) gerçekten
// ajanın işi olduğunu ve onaylayıcının onayından geçtiğini doğrular. Ajan sunucuya gelen bir bağlantı kabul etmez; işi
// GitHub'dan kendisi çeker. Bu yüzden bir kaydı uygulamadan önce kimin açtığını, hangi iş akışından ve commit'ten
// geldiğini, onayın kimden geldiğini ve onaylanan planın elindeki planla aynı olduğunu kendisi denetler (AJ-1;
// [ADR 0105](https://github.com/skylab-kulubu/e-skylab/blob/main/docs/adr/0105-production-changes-go-through-an-approved-github-pipeline-and-a-pull-agent-applies-them-on-the-server.md)).
//
// Denetim her kayıt türünde aynı sıradadır: kural (ortam + görev adı), kaydı açan kimlik, yük, günlük, koşu (depo,
// iş akışı, tetikleyici, dal, commit, deneme), main'in doğrudan geçmişi, kaydı açan iş, onay geçmişi, plan ve süresi.
// İlk tutmayan kural kaydı kesin olarak reddeder (*Ret, kısa sabit bir nedenle). Ağ ve GitHub hataları geçicidir:
// kayıt sonraki yoklamada yeniden denenir.
package kayit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strconv"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

// Neden bir reddin kısa, sabit kodudur. Rapor yalnız kodu ve sabit açıklamasını yazar (değer, ad, adres yok).
type Neden string

// Red nedenleri.
const (
	NedenOlusturan   Neden = "olusturan"
	NedenYuk         Neden = "yuk"
	NedenIslenmis    Neden = "islenmis"
	NedenSHA         Neden = "sha"
	NedenKosu        Neden = "kosu"
	NedenIsAkisi     Neden = "is-akisi"
	NedenOlay        Neden = "olay"
	NedenDal         Neden = "dal"
	NedenDeneme      Neden = "deneme"
	NedenEski        Neden = "eski"
	NedenIlkEbeveyn  Neden = "ilk-ebeveyn"
	NedenIs          Neden = "is"
	NedenZaman       Neden = "zaman"
	NedenOnay        Neden = "onay"
	NedenOnaylayan   Neden = "onaylayan"
	NedenYapit       Neden = "yapit"
	NedenYapitZamani Neden = "yapit-zamani"
	NedenPlanOzeti   Neden = "plan-ozeti"
	NedenPlan        Neden = "plan"
	NedenUrun        Neden = "urun"
	NedenPlanSuresi  Neden = "plan-suresi"
	NedenAjanSurumu  Neden = "ajan-surumu"
)

var aciklamalar = map[Neden]string{
	NedenOlusturan:   "kaydı beklenen kimlik açmamış",
	NedenYuk:         "kayıt yükü beklenen biçimde değil",
	NedenIslenmis:    "kayıt ya da koşunun bu denemesi daha önce işlendi",
	NedenSHA:         "kaydın commit'i koşunun commit'i değil",
	NedenKosu:        "koşu yok ya da platform deposunun değil",
	NedenIsAkisi:     "koşu beklenen iş akışından değil",
	NedenOlay:        "koşunun tetikleyicisi beklenen değil",
	NedenDal:         "koşunun dalı main değil",
	NedenDeneme:      "koşunun denemesi kayıttakiyle tutmuyor",
	NedenEski:        "daha yeni bir koşu ya da deneme var; eski plan uygulanmaz",
	NedenIlkEbeveyn:  "commit main'in doğrudan geçmişinde değil",
	NedenIs:          "kaydı açan iş yok, birden çok ya da hiç koşmamış",
	NedenZaman:       "kayıt, açması beklenen iş koşarken açılmamış",
	NedenOnay:        "koşunun bu ortam için onayı yok",
	NedenOnaylayan:   "onaylayan, ajanın onaylayıcı listesinde değil",
	NedenYapit:       "plan dosyası yok, birden çok, süresi dolmuş ya da bozuk",
	NedenYapitZamani: "plan, onay beklemesi başlamadan önce hazır değildi",
	NedenPlanOzeti:   "planın özeti kayıttakiyle tutmuyor",
	NedenPlan:        "plan dosyası geçersiz ya da kayıtla tutarsız",
	NedenUrun:        "plandaki ürün ajanın kataloğunda değil",
	NedenPlanSuresi:  "planın süresi dolmuş",
	NedenAjanSurumu:  "plan başka bir ajan sürümü için",
}

// Aciklama nedenin sabit Türkçe açıklamasıdır.
func (n Neden) Aciklama() string {
	if a, ok := aciklamalar[n]; ok {
		return a
	}
	return "bilinmeyen neden"
}

// Ret kaydın kesin reddidir.
type Ret struct{ Neden Neden }

func (r *Ret) Error() string {
	return "kayıt reddedildi: " + string(r.Neden) + " (" + r.Neden.Aciklama() + ")"
}

func ret(n Neden) error { return &Ret{Neden: n} }

// RetNedeni hata bir red ise nedenini verir.
func RetNedeni(err error) (Neden, bool) {
	var r *Ret
	if errors.As(err, &r) {
		return r.Neden, true
	}
	return "", false
}

// ErrBizimDegil: kayıt ajanın kurallarından hiçbirine uymuyor (ör. GitHub'ın ortam onayı bekleyen her iş için
// kendiliğinden açtığı task "deploy" kaydı). Yok sayılır, GitHub'a hiçbir şey yazılmaz.
var ErrBizimDegil = errors.New("kayıt ajanın değil")

// Okuyucu, doğrulamanın GitHub'dan okuduklarıdır (github.Istemci uyar).
type Okuyucu interface {
	Kosu(ctx context.Context, id int64) (github.Kosu, error)
	KosuDenemesi(ctx context.Context, id int64, n int) (github.Kosu, error)
	EnSonKosu(ctx context.Context, isAkisiDosyasi, dal, olay string) (github.Kosu, error)
	DenemeIsleri(ctx context.Context, id int64, n int) ([]github.Is, error)
	Onaylar(ctx context.Context, id int64) ([]github.Onay, error)
	Yapitlar(ctx context.Context, kosu int64, ad string) ([]github.Yapit, error)
	YapitDosyasi(ctx context.Context, id int64, ad string, sinir int64) ([]byte, error)
	IlkEbeveynde(ctx context.Context, dal, sha string, sinir int) (bool, error)
}

// Gunluk, ajanın kendi günlüğünden doğrulamanın sorduklarıdır.
type Gunluk interface {
	// DagitimIslendi kayıt daha önce işlendi mi.
	DagitimIslendi(id int64) (bool, error)
	// KosuIslendi aynı türde aynı koşunun aynı denemesi başka bir kayıtla işlendi mi (bir onay tek kayıt açar).
	KosuIslendi(tur politika.Tur, kosu int64, deneme int) (bool, error)
	// AyarPlani ajanın bu koşu ve deneme için hesapladığı ayar planının özeti ve hesaplandığı an.
	AyarPlani(kosu int64, deneme int) (ozet string, zaman time.Time, ok bool, err error)
}

// Yuk dağıtım kaydının yüküdür (sürüm 1). Toplu yayın ve ayar iş akışları kaydı bu biçimde açar.
type Yuk struct {
	Surum      int    `json:"surum"`
	Kosu       int64  `json:"kosu"`
	Deneme     int    `json:"deneme"`
	PlanSHA256 string `json:"plan_sha256,omitempty"`
}

// Dogrulanmis doğrulamadan geçmiş kayıttır.
type Dogrulanmis struct {
	Kural   politika.Kural
	Dagitim github.Dagitim
	Yuk     Yuk
	// PlanHam ve Plan: yapıttaki plan.json (toplu, gorev). Ayar kaydında plan ajanın günlüğündedir (yalnız özeti).
	PlanHam []byte
	Plan    *plan.Plan
	// OnayBekleme: kaydı açan işin oluşturulduğu an. Onaylı türlerde onay beklemesi bu anda başlar.
	OnayBekleme time.Time
}

// Dogrulayici kayıtları doğrular.
type Dogrulayici struct {
	GitHub     Okuyucu
	Gunluk     Gunluk
	AjanSurumu string
	Saat       func() time.Time
}

func (v *Dogrulayici) simdi() time.Time {
	if v.Saat != nil {
		return v.Saat()
	}
	return time.Now()
}

var (
	reSHA  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	reHex  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	saniye = time.Second
)

// Dogrula kaydı doğrular. Dönen hata ErrBizimDegil, *Ret ya da geçici bir hatadır.
func (v *Dogrulayici) Dogrula(ctx context.Context, d github.Dagitim) (Dogrulanmis, error) {
	k, ok := politika.KuralBul(d.Ortam, d.Gorev)
	if !ok {
		return Dogrulanmis{}, ErrBizimDegil
	}
	sonuc := Dogrulanmis{Kural: k, Dagitim: d}

	// Ürün kayıtlarını toplu yayının App'i (skylab-release), ayar, plan ve görev kayıtlarını iş akışının kendi
	// token'ı (github-actions) açar. "[bot]" sonekli adlar yalnız App'lere verilir.
	if d.Olusturan.Login != k.Olusturan || d.Olusturan.Tur != "Bot" {
		return sonuc, ret(NedenOlusturan)
	}
	y, err := yukAyristir(d.Yuk, k)
	if err != nil {
		return sonuc, ret(NedenYuk)
	}
	sonuc.Yuk = y
	// Kayıt koşunun tam commit'iyle açılır (ref = sha); dal adıyla açılsaydı GitHub o anki dal başını yazardı.
	if !reSHA.MatchString(d.SHA) || d.Ref != d.SHA {
		return sonuc, ret(NedenSHA)
	}

	// Aynı kayıt ya da aynı onay (koşu + deneme) ikinci kez işlenmez.
	if b, err := v.Gunluk.DagitimIslendi(d.ID); err != nil {
		return sonuc, err
	} else if b {
		return sonuc, ret(NedenIslenmis)
	}
	if b, err := v.Gunluk.KosuIslendi(k.Tur, y.Kosu, y.Deneme); err != nil {
		return sonuc, err
	} else if b {
		return sonuc, ret(NedenIslenmis)
	}

	// Koşu ve kayıttaki deneme: platform deposunun (çatal değil), beklenen iş akışının, tetikleyicinin ve main'in.
	kosu, err := v.GitHub.Kosu(ctx, y.Kosu)
	if err != nil {
		if github.YokMu(err) {
			return sonuc, ret(NedenKosu)
		}
		return sonuc, err
	}
	if err := kosuDenetle(kosu, k, d.SHA); err != nil {
		return sonuc, err
	}
	if kosu.Deneme < y.Deneme {
		return sonuc, ret(NedenDeneme)
	}
	deneme, err := v.GitHub.KosuDenemesi(ctx, y.Kosu, y.Deneme)
	if err != nil {
		if github.YokMu(err) {
			return sonuc, ret(NedenDeneme)
		}
		return sonuc, err
	}
	if deneme.ID != y.Kosu || deneme.Deneme != y.Deneme || deneme.Baslama.IsZero() {
		return sonuc, ret(NedenDeneme)
	}
	if err := kosuDenetle(deneme, k, d.SHA); err != nil {
		return sonuc, err
	}

	// Ayar koşularında eskimiş plan uygulanmaz: kayıt iş akışının en yeni koşusundan ve onun son denemesinden olmalı.
	if k.EnSon {
		if kosu.Deneme != y.Deneme {
			return sonuc, ret(NedenEski)
		}
		son, err := v.GitHub.EnSonKosu(ctx, path.Base(k.IsAkisi), politika.AnaDal, k.Olay)
		if err != nil {
			return sonuc, err
		}
		if son.ID != y.Kosu {
			return sonuc, ret(NedenEski)
		}
	}

	// Commit main'in doğrudan geçmişinde olmalı: birleşmemiş dal içeriği hiçbir zaman planlanmaz ya da uygulanmaz.
	zincirde, err := v.GitHub.IlkEbeveynde(ctx, politika.AnaDal, d.SHA, politika.IlkEbeveynSiniri)
	if err != nil {
		return sonuc, err
	}
	if !zincirde {
		return sonuc, ret(NedenIlkEbeveyn)
	}

	// Kaydı açan iş: bu denemede tek ve gerçekten koşmuş; kayıt o iş koşarken açılmış.
	isler, err := v.GitHub.DenemeIsleri(ctx, y.Kosu, y.Deneme)
	if err != nil {
		return sonuc, err
	}
	is, err := kayitIsi(isler, k, y)
	if err != nil {
		return sonuc, err
	}
	if d.Olusturma.Before(is.Baslama.Truncate(saniye)) || (is.Bitis != nil && d.Olusturma.After(is.Bitis.Add(saniye))) {
		return sonuc, ret(NedenZaman)
	}
	sonuc.OnayBekleme = is.Olusturma

	// Onay geçmişi: bu ortam için en az bir onay; bu ortamı onaylayan her satır listedeki bir kişiden. Onay geçmişi
	// denemeye bağlı değildir; denemenin onayı, o denemenin kapı işinin gerçekten koşmasıyla (kayitIsi) bağlanır.
	if k.Onay {
		onaylar, err := v.GitHub.Onaylar(ctx, y.Kosu)
		if err != nil {
			return sonuc, err
		}
		if err := onayDenetle(onaylar, d.Ortam); err != nil {
			return sonuc, err
		}
	}

	switch {
	case k.Yapit:
		if err := v.yapitDenetle(ctx, &sonuc, deneme, is); err != nil {
			return sonuc, err
		}
	case k.Tur == politika.Ayar:
		ozet, zaman, ok, err := v.Gunluk.AyarPlani(y.Kosu, y.Deneme)
		if err != nil {
			return sonuc, err
		}
		if !ok {
			return sonuc, ret(NedenPlan)
		}
		if ozet != y.PlanSHA256 {
			return sonuc, ret(NedenPlanOzeti)
		}
		// Onay ekranındaki özet, onay beklemesi başlamadan hesaplanmış olmalı.
		if zaman.After(is.Olusturma) {
			return sonuc, ret(NedenYapitZamani)
		}
		if v.simdi().Sub(zaman) > politika.EnUzunPlanOmru {
			return sonuc, ret(NedenPlanSuresi)
		}
	}
	return sonuc, nil
}

// yukAyristir kayıt yükünü katı ayrıştırır. Onaylı türler planın özetini taşır; onaysız plan kaydı taşımaz.
func yukAyristir(ham []byte, k politika.Kural) (Yuk, error) {
	if err := plan.KatiAnahtarlar(ham); err != nil {
		return Yuk{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(ham))
	dec.DisallowUnknownFields()
	var y Yuk
	if err := dec.Decode(&y); err != nil {
		return Yuk{}, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Yuk{}, errors.New("fazladan veri")
	}
	if y.Surum != 1 || y.Kosu <= 0 || y.Deneme < 1 {
		return Yuk{}, errors.New("sürüm, koşu ya da deneme")
	}
	if k.Onay != reHex.MatchString(y.PlanSHA256) || (!k.Onay && y.PlanSHA256 != "") {
		return Yuk{}, errors.New("plan_sha256")
	}
	return y, nil
}

func kosuDenetle(k github.Kosu, kural politika.Kural, sha string) error {
	if k.Depo == nil || k.BasDepo == nil || k.Depo.TamAd != politika.TamDepo || k.BasDepo.TamAd != politika.TamDepo {
		return ret(NedenKosu)
	}
	if k.Yol != kural.IsAkisi {
		return ret(NedenIsAkisi)
	}
	if k.Olay != kural.Olay {
		return ret(NedenOlay)
	}
	if k.Dal != politika.AnaDal {
		return ret(NedenDal)
	}
	if k.SHA != sha {
		return ret(NedenSHA)
	}
	return nil
}

// kayitIsi kaydı açması beklenen işi bulur ve gerçekten koştuğunu doğrular. Reddedilen bir onayın ya da atlanan
// bir işin kaydı da "başlama" zamanı taşıyabilir; ama hiçbir koşucuya atanmamış ve hiçbir adım koşmamıştır. "Yalnız
// başarısız işleri yeniden koştur" denemesine kopyalanan işler yeni oluşturulma, eski başlama zamanı taşır; onlar da
// reddedilir (yalnız tam yeniden koşu desteklenir).
func kayitIsi(isler []github.Is, k politika.Kural, y Yuk) (github.Is, error) {
	var bulunan []github.Is
	for _, is := range isler {
		if is.Ad == k.Is {
			bulunan = append(bulunan, is)
		}
	}
	if len(bulunan) != 1 {
		return github.Is{}, ret(NedenIs)
	}
	is := bulunan[0]
	if is.KosuID != y.Kosu || is.Deneme != y.Deneme || is.Baslama == nil || is.Baslama.IsZero() {
		return github.Is{}, ret(NedenIs)
	}
	if is.Olusturma.After(*is.Baslama) || is.RunnerID == nil || *is.RunnerID <= 0 || len(is.Adimlar) == 0 {
		return github.Is{}, ret(NedenIs)
	}
	if is.Durum != "in_progress" && is.Durum != "completed" {
		return github.Is{}, ret(NedenIs)
	}
	if is.Sonuc != nil {
		switch *is.Sonuc {
		case "skipped", "cancelled", "action_required":
			return github.Is{}, ret(NedenIs)
		}
	}
	return is, nil
}

func onayDenetle(onaylar []github.Onay, ortam string) error {
	var onayli, yabanci bool
	for _, o := range onaylar {
		if o.Durum != "approved" {
			continue
		}
		bu := false
		for _, e := range o.Ortamlar {
			if e.Ad == ortam {
				bu = true
			}
		}
		if !bu {
			continue
		}
		if politika.OnaylayiciMi(o.Kisi.Login, o.Kisi.ID) {
			onayli = true
		} else {
			yabanci = true
		}
	}
	if yabanci {
		return ret(NedenOnaylayan)
	}
	if !onayli {
		return ret(NedenOnay)
	}
	return nil
}

// yapitDenetle "plan-<deneme>" yapıtını bulur, onay beklemesinden önce yüklendiğini doğrular, plan.json'u indirir,
// özetini yükle karşılaştırır, ayrıştırır ve kayıtla tutarlılığını denetler.
func (v *Dogrulayici) yapitDenetle(ctx context.Context, s *Dogrulanmis, deneme github.Kosu, is github.Is) error {
	ad := "plan-" + strconv.Itoa(s.Yuk.Deneme)
	yapitlar, err := v.GitHub.Yapitlar(ctx, s.Yuk.Kosu, ad)
	if err != nil {
		return err
	}
	var bulunan []github.Yapit
	for _, a := range yapitlar {
		if a.Ad == ad {
			bulunan = append(bulunan, a)
		}
	}
	if len(bulunan) != 1 {
		return ret(NedenYapit)
	}
	a := bulunan[0]
	if a.SuresiDoldu || a.Kosu.ID != s.Yuk.Kosu || a.Kosu.BasSHA != s.Dagitim.SHA || a.Boyut <= 0 || a.Boyut > politika.EnBuyukPlan {
		return ret(NedenYapit)
	}
	// Bu denemede ve onay beklemesi başlamadan (kaydı açan iş oluşturulmadan) yüklenmiş olmalı. Yapıtlar değişmez:
	// üstüne yazılan bir yapıt yeni bir oluşturulma zamanı alır.
	if a.Olusturma.Before(deneme.Baslama.Truncate(saniye)) || a.Olusturma.After(is.Olusturma) {
		return ret(NedenYapitZamani)
	}
	ham, err := v.GitHub.YapitDosyasi(ctx, a.ID, "plan.json", politika.EnBuyukPlan)
	if err != nil {
		if errors.Is(err, github.ErrYapitBicimi) || github.YokMu(err) || github.GittiMi(err) {
			return ret(NedenYapit)
		}
		return err
	}
	if plan.Ozet(ham) != s.Yuk.PlanSHA256 {
		return ret(NedenPlanOzeti)
	}
	p, err := plan.Ayristir(ham)
	if err != nil {
		var ph *plan.Hata
		if errors.As(err, &ph) && ph.Urun {
			return ret(NedenUrun)
		}
		return ret(NedenPlan)
	}
	if politika.Tur(p.Tur) != s.Kural.Tur || p.Ortam != s.Dagitim.Ortam || p.Kosu != s.Yuk.Kosu || p.Deneme != s.Yuk.Deneme || p.KaynakCommit != s.Dagitim.SHA {
		return ret(NedenPlan)
	}
	if p.Olusturma.After(a.Olusturma.Add(saniye)) {
		return ret(NedenPlan)
	}
	if p.AjanSurumu != v.AjanSurumu {
		return ret(NedenAjanSurumu)
	}
	if !v.simdi().Before(p.SonGecerlilik) {
		return ret(NedenPlanSuresi)
	}
	s.PlanHam, s.Plan = ham, p
	return nil
}

// String doğrulanmış kaydın günlük için kısa adıdır (değer taşımaz).
func (d Dogrulanmis) String() string {
	return fmt.Sprintf("%s kaydı %d (koşu %d, deneme %d)", d.Kural.Tur, d.Dagitim.ID, d.Yuk.Kosu, d.Yuk.Deneme)
}
