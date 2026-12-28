// Package kaynak, bir ürünün GitHub kanıtlarını yalnız GET ile toplar.
// Her okumada dalları yeniden sabitler. Planı ve kapsamı önbelleğe almaz.
package kaynak

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
	"github.com/skylab-kulubu/skylab-infra/toplu/hazirlik"
	"github.com/skylab-kulubu/skylab-infra/toplu/imaj"
	"github.com/skylab-kulubu/skylab-infra/toplu/kapi"
	"github.com/skylab-kulubu/skylab-infra/toplu/surum"
	"github.com/skylab-kulubu/skylab-infra/toplu/urun"
)

const (
	sayfaBoyu  = 100
	enCokSayfa = 10
	enCokIstek = 250
	enCokBayt  = 8 << 20
)

var tamSHA = regexp.MustCompile("^[0-9a-f]{40}$")

func gecerliSHA(sha string) bool {
	return tamSHA.MatchString(sha) && sha != "0000000000000000000000000000000000000000"
}

// Istemci tek bir ürünün deposunu okur. Testler dış erişimi iki sahte okuyucuyla değiştirir.
type Istemci struct {
	urun     urun.Urun
	jeton    string
	tasiyici http.RoundTripper
	dis      imaj.DisKaynak
}

func Yeni(jeton string, u urun.Urun) *Istemci {
	return &Istemci{urun: u, jeton: jeton, dis: &imaj.Istemci{Urun: u, Jeton: jeton}}
}

type okuma struct {
	imaj.DisKaynak
	urun  urun.Urun
	jeton string
	http  *http.Client
	kalan int
	// geriAl ise kaynağın göç denetimi koşusu aranmaz.
	geriAl bool
	// kayitlar dağıtım kayıtlarının okunmuş sayfalarıdır, en yeni önce.
	kayitlar [][]github.Dagitim
}

func (i *Istemci) okuma() *okuma {
	return &okuma{DisKaynak: i.dis, urun: i.urun, jeton: i.jeton, kalan: enCokIstek, http: &http.Client{
		Transport: i.tasiyici, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Oku tek bir ürünü doğrular. Kaynak belirtilmişse hiçbir hatada başka
// commit'e geçmez. Yalnız kendiliğinden seçimde henüz yeşil olmayanlar atlanır.
func (i *Istemci) Oku(ctx context.Context, g akis.Girdi) ([]akis.Kanit, error) {
	if i == nil || i.urun.Ad == "" || len(g.Urunler) != 1 || g.Urunler[0].Ad != i.urun.Ad || len(g.Ekip) == 0 {
		return nil, errors.New("tek bir ürün ve dolu ekip listesi gerekli")
	}
	istenen := g.Urunler[0].KaynakSHA
	if (istenen != "" || g.GeriAl) && !gecerliSHA(istenen) {
		return nil, errors.New("kaynak tam commit SHA olmalı, geri almada boş bırakılamaz")
	}
	if i.dis == nil || strings.TrimSpace(i.jeton) == "" {
		return nil, errors.New("GitHub okuyucusu yapılandırılmadı")
	}
	o := i.okuma()
	o.geriAl = g.GeriAl
	main, err := o.dal(ctx, politika.AnaDal)
	if err != nil {
		return nil, kapi.Kaynak.Hata(err)
	}
	prod, err := o.dal(ctx, politika.OrtamProduction)
	if err != nil {
		return nil, kapi.Kaynak.Hata(err)
	}
	gecmis, err := o.gecmis(ctx, main, prod.Agac, istenen)
	if err != nil {
		return nil, kapi.Kaynak.Hata(err)
	}
	h := hazirlik.Girdi{Depo: o.urun.Ad, MainSHA: main.SHA, ProductionAgac: prod.Agac,
		Gecmis: gecmis, IstenenSHA: istenen, KaynakSHA: istenen, GeriAl: g.GeriAl, Ekip: g.Ekip, YasakGoc: g.YasakGoc}
	if istenen == "" {
		h.KaynakSHA = main.SHA
	}
	bas, son, err := hazirlik.Aralik(h)
	if err != nil {
		return nil, kapi.Kaynak.Hata(err)
	}
	var ileri []string // Main'e adaydan sonra girenler.
	for _, c := range gecmis[:bas] {
		ileri = append(ileri, c.SHA)
	}
	var kanit imaj.Sonuc
	for ; bas < son; bas++ {
		h.KaynakSHA = gecmis[bas].SHA
		kanit, err = imaj.Denetle(ctx, o, o.urun, h.KaynakSHA, g.GeriAl, ileri...)
		if err == nil {
			break
		}
		if istenen != "" || !errors.Is(err, imaj.ErrCI) {
			return nil, err
		}
		ileri = append(ileri, h.KaynakSHA)
	}
	if err != nil {
		return nil, err
	}
	kaynak := gecmis[bas]
	var gocler *plan.Gocler
	var gocListesi []akis.Goc
	if o.urun.Goc != nil {
		if gocler, gocListesi, err = o.gocler(ctx, g, main, prod, kaynak, kanit.GocKosusu); err != nil {
			return nil, gocHatasi(err)
		}
	} else {
		for _, agac := range []string{prod.Agac, kaynak.Agac} {
			if err := o.gocsuzAgac(ctx, agac); err != nil {
				return nil, gocHatasi(err)
			}
		}
	}
	for j := bas; j < son; j++ {
		if err := o.pr(ctx, &gecmis[j]); err != nil {
			return nil, err
		}
	}
	h.GocTaramasi = true
	kapsam, err := hazirlik.Denetle(h)
	if err != nil {
		return nil, err
	}
	k := akis.Kanit{
		Urun: plan.Urun{Ad: o.urun.Ad, KaynakSHA: kaynak.SHA, Agac: kaynak.Agac, OncekiProduction: prod.SHA,
			HedefOzet: kanit.HedefOzet, OncekiOzet: kanit.OncekiOzet, Gocler: gocler},
		Kapsam: kapsam.PRlar, Girmeyen: kapsam.Girmeyen, Gocler: gocListesi, UyariSayisi: kapsam.UyariSayisi,
		SandboxSorunu: kanit.SandboxSorunu,
	}
	if !g.GeriAl {
		s, err := surum.Bul(ctx, o.al, o.urun.Depo(), k.Urun)
		if err != nil {
			return nil, kapi.Surum.Hata(err)
		}
		if k.Surum = s.String(); !s.Var {
			k.SurumNotu = s.Not(surum.BirlesinceBelli)
		}
	}
	return []akis.Kanit{k}, nil
}

func (o *okuma) depoYolu() string { return "/repos/" + o.urun.Depo() }

// PR kitaplığının istekleri de bu sınırdan geçer. Hatalara yanıt gövdesi,
// istek başlığı veya ağ hatasının ayrıntıları girmez.
func (o *okuma) getir(req *http.Request) ([]byte, error) {
	if req.Method != http.MethodGet || req.Body != nil || req.URL.Scheme != "https" || req.URL.Host != "api.github.com" ||
		!strings.HasPrefix(req.URL.Path, o.depoYolu()+"/") || o.kalan <= 0 {
		return nil, errors.New("GitHub okuma sınırı aşıldı")
	}
	o.kalan--
	req = req.Clone(req.Context())
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("Authorization", "Bearer "+o.jeton)
	res, err := o.http.Do(req)
	if err != nil {
		return nil, errors.New("GitHub'a ulaşılamadı")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub okuması başarısız (HTTP %d)", res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, enCokBayt+1))
	if err != nil || len(b) > enCokBayt {
		return nil, errors.New("GitHub yanıtı eksik veya sınırı aşıyor")
	}
	return b, nil
}

func (o *okuma) al(ctx context.Context, yol string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, github.VarsayilanTaban+o.depoYolu()+yol, nil)
	if err != nil {
		return errors.New("GitHub isteği oluşturulamadı")
	}
	b, err := o.getir(req)
	if err != nil {
		return err
	}
	if json.Unmarshal(b, v) != nil {
		return errors.New("GitHub yanıtı çözülemedi")
	}
	return nil
}

// gocHatasi göç kapısının hatasıdır. Nedeni açık olmayan hata bir okuma hatasıdır.
func gocHatasi(err error) error {
	if kapi.AcikNeden(err) == "" {
		err = kapi.Acik("Göç bilgisi GitHub'dan okunamadı ya da yanıt beklenen biçimde değil. İş akışı yeniden başlatılır.", err)
	}
	return kapi.Goc.Hata(err)
}
