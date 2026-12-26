// Package kaynak, gölge pilotun GitHub kanıtlarını yalnız GET ile toplar.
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
)

const (
	pilot      = "skymail-frontend"
	depo       = politika.Sahip + "/" + pilot
	depoYolu   = "/repos/" + depo
	sayfaBoyu  = 100
	enCokSayfa = 10
	enCokIstek = 250
	enCokBayt  = 8 << 20
)

var tamSHA = regexp.MustCompile("^[0-9a-f]{40}$")

func gecerliSHA(sha string) bool {
	return tamSHA.MatchString(sha) && sha != "0000000000000000000000000000000000000000"
}

// Istemci'nin hedefi sabittir. Testler dış erişimi iki sahte okuyucuyla değiştirir.
type Istemci struct {
	jeton    string
	tasiyici http.RoundTripper
	dis      imaj.DisKaynak
}

func Yeni(jeton string) *Istemci {
	return &Istemci{jeton: jeton, dis: &imaj.Istemci{Jeton: jeton}}
}

type okuma struct {
	imaj.DisKaynak
	jeton string
	http  *http.Client
	kalan int
}

func (i *Istemci) okuma() *okuma {
	return &okuma{DisKaynak: i.dis, jeton: i.jeton, kalan: enCokIstek, http: &http.Client{
		Transport: i.tasiyici, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Oku tek bir pilot ürünü doğrular. Kaynak belirtilmişse hiçbir hatada başka
// commit'e geçmez. Yalnız kendiliğinden seçimde henüz yeşil olmayanlar atlanır.
func (i *Istemci) Oku(ctx context.Context, g akis.Girdi) ([]akis.Kanit, error) {
	if len(g.Urunler) != 1 || g.Urunler[0].Ad != pilot || len(g.YasakGoc) > 0 || len(g.Ekip) == 0 {
		return nil, errors.New("gölge pilot için yalnız skymail-frontend ve dolu ekip listesi gerekli, yasak_goc desteklenmiyor")
	}
	istenen := g.Urunler[0].KaynakSHA
	if (istenen != "" || g.GeriAl) && !gecerliSHA(istenen) {
		return nil, errors.New("kaynak tam commit SHA olmalı, geri almada boş bırakılamaz")
	}
	if i == nil || i.dis == nil || strings.TrimSpace(i.jeton) == "" {
		return nil, errors.New("GitHub okuyucusu yapılandırılmadı")
	}
	o := i.okuma()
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
	h := hazirlik.Girdi{Depo: pilot, MainSHA: main.SHA, ProductionAgac: prod.Agac,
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
		kanit, err = imaj.Denetle(ctx, o, h.KaynakSHA, g.GeriAl, ileri...)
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
	for _, agac := range []string{prod.Agac, kaynak.Agac} {
		if err := o.gocsuzAgac(ctx, agac); err != nil {
			return nil, kapi.Goc.Hata(err)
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
		Urun: plan.Urun{Ad: pilot, KaynakSHA: kaynak.SHA, Agac: kaynak.Agac, OncekiProduction: prod.SHA,
			HedefOzet: kanit.HedefOzet, OncekiOzet: kanit.OncekiOzet},
		Kapsam: kapsam.PRlar, Girmeyen: kapsam.Girmeyen, Gocler: kapsam.Gocler, UyariSayisi: kapsam.UyariSayisi,
		SandboxSorunu: kanit.SandboxSorunu,
	}
	if !g.GeriAl {
		s, err := surum.Bul(ctx, o.al, depo, k.Urun)
		if err != nil {
			return nil, kapi.Surum.Hata(err)
		}
		if k.Surum = s.String(); !s.Var {
			k.SurumNotu = s.Not(surum.BirlesinceBelli)
		}
	}
	return []akis.Kanit{k}, nil
}

// PR kitaplığının istekleri de bu sınırdan geçer. Hatalara yanıt gövdesi,
// istek başlığı veya ağ hatasının ayrıntıları girmez.
func (o *okuma) getir(req *http.Request) ([]byte, error) {
	if req.Method != http.MethodGet || req.Body != nil || req.URL.Scheme != "https" || req.URL.Host != "api.github.com" ||
		!strings.HasPrefix(req.URL.Path, depoYolu+"/") || o.kalan <= 0 {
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
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, github.VarsayilanTaban+depoYolu+yol, nil)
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
