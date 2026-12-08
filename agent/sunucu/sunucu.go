// Package sunucu, yayın ajanının bir ürün için sunucuda baktığı denetimlerdir; hepsi yalnız okur.
//
// Hazırlık (yayından önce; sihirbazdaki --server-hazirlik): GHCR'daki :production özeti onaylanan plandaki yayın
// öncesi özetle aynı (arada başka bir yayın girmemiş); Dokploy uygulaması var, kaynağı docker, kayıt defteri kimliği
// boş (GHCR anonim çekilir); imaj alanı :production ya da bir özet; koşan görevler :production özetinde ve sağlıklı.
//
// Doğrulama (dağıtımdan sonra; sihirbazdaki --server): GHCR :production = plandaki test edilmiş özet; Dokploy imaj
// alanı o özet; son Dokploy dağıtımı bitmiş; Swarm güncellemesi tamam; bütün koşan görevler o özette ve sağlıklı; dış
// sağlık adresi üç kez art arda beklenen kodu veriyor; ürünün production dalının başı bu toplu yayının izini taşıyor.
//
// Her denetim rapora bir satır yazar; satırlar yalnız sabit metin, sayı ve kısaltılmış özet taşır.
package sunucu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/docker"
	"github.com/skylab-kulubu/skylab-infra/agent/dokploy"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

// Dokploy, Docker, GHCR, Saglik ve Iz denetimlerin okuduğu kaynaklardır (testte sahte).
type (
	Dokploy interface {
		UygulamaKimligi(ctx context.Context, appName string) (string, error)
		Uygulama(ctx context.Context, id string) (dokploy.Uygulama, error)
		SonDagitim(ctx context.Context, id string) (dokploy.Dagitim, bool, error)
	}
	Docker interface {
		Servis(ctx context.Context, ad string) (docker.Servis, error)
		KosanGorevler(ctx context.Context, servis, imaj string) ([]docker.Gorev, error)
	}
	GHCR interface {
		Ozet(ctx context.Context, imaj, etiket string) (string, error)
	}
	Saglik interface {
		Kod(ctx context.Context, adres string) (int, error)
	}
	Iz interface {
		ProductionKonusu(ctx context.Context, urun string) (string, error)
	}
)

// Denetci denetimleri koşar.
type Denetci struct {
	Dokploy Dokploy
	Docker  Docker
	GHCR    GHCR
	Saglik  Saglik
	Iz      Iz
	// SaglikAraligi dış sağlık denemeleri arasındaki bekleme (sihirbazlarda birkaç saniye).
	SaglikAraligi time.Duration
}

// Sonuc bir denetim grubunun sonucudur. Gecici: dağıtım henüz bitmemiş (Swarm güncellemesi sürüyor, yeni görevin
// sağlık denetimi başlıyor, Dokploy dağıtımı koşuyor); çağıran bekleyip yeniden dener, kalıcı düşüş saymaz.
type Sonuc struct {
	Satirlar []rapor.Satir
	Gecti    bool
	Gecici   bool
}

type toplayici struct {
	adim, urun string
	s          Sonuc
}

func (t *toplayici) iyi(ileti string, a ...any) {
	t.s.Satirlar = append(t.s.Satirlar, rapor.Yeni(t.adim, t.urun, rapor.Gecti, fmt.Sprintf(ileti, a...)))
}

func (t *toplayici) kotu(ileti string, a ...any) {
	t.s.Gecti = false
	t.s.Satirlar = append(t.s.Satirlar, rapor.Yeni(t.adim, t.urun, rapor.Kaldi, fmt.Sprintf(ileti, a...)))
}

func (t *toplayici) gecici(ileti string, a ...any) {
	t.s.Gecti, t.s.Gecici = false, true
	t.s.Satirlar = append(t.s.Satirlar, rapor.Yeni(t.adim, t.urun, rapor.Bekle, fmt.Sprintf(ileti, a...)))
}

func (t *toplayici) bilgi(ileti string, a ...any) {
	t.s.Satirlar = append(t.s.Satirlar, rapor.Yeni(t.adim, t.urun, rapor.Bilgi, fmt.Sprintf(ileti, a...)))
}

// hataSinifi bir okuma hatasının rapora giden kısa adıdır (ayrıntı tam günlükte).
func hataSinifi(err error) string {
	switch {
	case err == nil:
		return "yok"
	case strings.HasPrefix(err.Error(), "docker"):
		return "docker okunamadı"
	case strings.HasPrefix(err.Error(), "Dokploy"):
		return "Dokploy okunamadı"
	case strings.HasPrefix(err.Error(), "GHCR"):
		return "GHCR okunamadı"
	}
	return "okunamadı"
}

func (d *Denetci) uygulama(ctx context.Context, t *toplayici, u politika.Urun) (dokploy.Uygulama, bool) {
	id, err := d.Dokploy.UygulamaKimligi(ctx, u.Uygulama)
	if err != nil {
		t.kotu("Dokploy uygulaması bulunamadı (%s)", hataSinifi(err))
		return dokploy.Uygulama{}, false
	}
	a, err := d.Dokploy.Uygulama(ctx, id)
	if err != nil {
		t.kotu("Dokploy uygulaması okunamadı (%s)", hataSinifi(err))
		return dokploy.Uygulama{}, false
	}
	if a.Kaynak != "docker" {
		t.kotu("Dokploy kaynak türü docker değil")
	} else if a.KimlikVar {
		t.kotu("Dokploy kayıt defteri kimliği dolu; GHCR anonim çekilmeli")
	} else {
		t.iyi("Dokploy kaynak docker, kayıt defteri kimliği boş")
	}
	return a, true
}

func (d *Denetci) gorevler(ctx context.Context, t *toplayici, u politika.Urun, beklenen string) {
	g, err := d.Docker.KosanGorevler(ctx, u.Uygulama, u.Imaj)
	if err != nil {
		t.kotu("koşan görevler okunamadı (%s)", hataSinifi(err))
		return
	}
	if len(g) == 0 {
		t.kotu("koşan görev yok")
		return
	}
	oz := docker.Ozetler(g)
	if len(oz) != 1 || oz[0] != beklenen {
		t.kotu("koşan görevler beklenen özette değil (%d görev, %d farklı özet)", len(g), len(oz))
	} else {
		t.iyi("%d görev %s özetinde", len(g), rapor.KisaOzet(beklenen))
	}
	saglikli, basliyor := 0, 0
	for _, x := range g {
		switch x.Saglik {
		case "healthy", "yok":
			saglikli++
		case "starting":
			basliyor++
		}
	}
	switch {
	case saglikli == len(g):
		t.iyi("%d/%d görev sağlıklı", saglikli, len(g))
	case saglikli+basliyor == len(g):
		t.gecici("%d/%d görev sağlıklı, %d görevin sağlık denetimi başlıyor", saglikli, len(g), basliyor)
	default:
		t.kotu("%d/%d görev sağlıklı", saglikli, len(g))
	}
}

// Hazirlik yayından önceki denetimlerdir. golge doğruysa ve terfi zaten olmuşsa (GHCR :production plandaki hedef
// özet: sihirbaz ajandan önce davrandı), yayın öncesi durum artık okunamaz; hazırlık atlanır ve bu bilgi olarak yazılır.
func (d *Denetci) Hazirlik(ctx context.Context, u politika.Urun, p plan.Urun, golge bool) Sonuc {
	t := &toplayici{adim: "hazirlik", urun: u.Ad, s: Sonuc{Gecti: true}}
	prod, err := d.GHCR.Ozet(ctx, u.Imaj, "production")
	switch {
	case err != nil:
		t.kotu("GHCR :production okunamadı")
	case golge && prod == p.HedefOzet:
		t.bilgi("terfi ajanın hazırlığından önce olmuş; yayın öncesi denetimler okunamadı (sihirbaz önde)")
		return t.s
	case prod != p.OncekiOzet:
		t.kotu("GHCR :production planın yayın öncesi özeti değil (%s); araya yayın girmiş olabilir", rapor.KisaOzet(prod))
	default:
		t.iyi("GHCR :production yayın öncesi özetle aynı (%s)", rapor.KisaOzet(prod))
	}
	if a, ok := d.uygulama(ctx, t, u); ok {
		switch a.Imaj {
		case u.Imaj + ":production", u.Imaj + "@" + p.OncekiOzet:
			t.iyi("Dokploy imaj alanı :production ya da yayın öncesi özet")
		default:
			t.kotu("Dokploy imaj alanı beklenen değil (ne :production ne yayın öncesi özet)")
		}
	}
	if s, err := d.Docker.Servis(ctx, u.Uygulama); err != nil {
		t.kotu("Swarm servisi okunamadı (%s)", hataSinifi(err))
	} else if !strings.HasPrefix(s.Imaj, u.Imaj+":production") && !strings.HasPrefix(s.Imaj, u.Imaj+"@sha256:") {
		t.kotu("Swarm servisinin imajı bu ürünün değil")
	}
	d.gorevler(ctx, t, u, p.OncekiOzet)
	return t.s
}

// HedefteMi koşan görevlerin hepsinin plandaki hedef özette olup olmadığını ucuzca söyler (gölge kipte sihirbazın
// dağıtımını beklemek için).
func (d *Denetci) HedefteMi(ctx context.Context, u politika.Urun, p plan.Urun) (bool, error) {
	g, err := d.Docker.KosanGorevler(ctx, u.Uygulama, u.Imaj)
	if err != nil {
		return false, err
	}
	oz := docker.Ozetler(g)
	return len(g) > 0 && len(oz) == 1 && oz[0] == p.HedefOzet, nil
}

// Dogrulama dağıtımdan sonraki denetimlerdir. Swarm güncellemesi sürüyorsa, yeni görevin sağlık denetimi başlıyorsa ya
// da Dokploy dağıtımı koşuyorsa sonuç geçicidir (Gecici); o zaman dış sağlığa bakılmaz, çağıran bekler. Gölge kipte
// (yayını sihirbaz yaptı) iki fark var: ürünün production dalındaki iz yalnız bilgidir ve düşmüş bir son Dokploy
// dağıtımı yalnız bilgidir (sihirbaz, koşan özet zaten hedefteyse dağıtım istemez; son Dokploy kaydı eski olabilir).
func (d *Denetci) Dogrulama(ctx context.Context, u politika.Urun, p plan.Urun, kosu int64, golge bool) Sonuc {
	t := &toplayici{adim: "dogrulama", urun: u.Ad, s: Sonuc{Gecti: true}}
	prod, err := d.GHCR.Ozet(ctx, u.Imaj, "production")
	switch {
	case err != nil:
		t.kotu("GHCR :production okunamadı")
	case prod != p.HedefOzet:
		t.kotu("GHCR :production test edilmiş özet değil (%s)", rapor.KisaOzet(prod))
	default:
		t.iyi("GHCR :production test edilmiş özet (%s)", rapor.KisaOzet(prod))
	}
	if a, ok := d.uygulama(ctx, t, u); ok {
		if a.Imaj == u.Imaj+"@"+p.HedefOzet {
			t.iyi("Dokploy imaj alanı test edilmiş özet")
		} else {
			t.kotu("Dokploy imaj alanı test edilmiş özet değil")
		}
		son, var_, err := d.Dokploy.SonDagitim(ctx, a.ID)
		switch {
		case err != nil:
			t.kotu("Dokploy dağıtım kaydı okunamadı (%s)", hataSinifi(err))
		case var_ && son.Durum == "running":
			t.gecici("son Dokploy dağıtımı sürüyor")
		case var_ && son.Durum == "done":
			t.iyi("son Dokploy dağıtımı bitti")
		case golge:
			t.bilgi("son Dokploy dağıtımı bitmiş görünmüyor; görevler hedefte (yayını sihirbaz yaptı)")
		default:
			t.kotu("son Dokploy dağıtımı düşmüş ya da yok")
		}
	}
	if s, err := d.Docker.Servis(ctx, u.Uygulama); err != nil {
		t.kotu("Swarm servisi okunamadı (%s)", hataSinifi(err))
	} else if s.Guncelleme == "updating" {
		t.gecici("Swarm güncellemesi sürüyor")
	} else if s.Guncelleme != "" && s.Guncelleme != "completed" {
		t.kotu("Swarm güncellemesi tamam değil (%s)", swarmDurumu(s.Guncelleme))
	} else {
		t.iyi("Swarm güncellemesi tamam")
	}
	d.gorevler(ctx, t, u, p.HedefOzet)
	if t.s.Gecici {
		return t.s
	}
	d.disSaglik(ctx, t, u)
	iz := fmt.Sprintf("(toplu %d)", kosu)
	if d.Iz != nil {
		konu, err := d.Iz.ProductionKonusu(ctx, u.Ad)
		switch {
		case err == nil && strings.Contains(konu, iz):
			t.iyi("production dalının başı bu toplu yayının izini taşıyor")
		case golge:
			t.bilgi("production dalının başı bu toplu yayının izini taşımıyor (yayını sihirbaz yaptı)")
		default:
			t.kotu("production dalının başı bu toplu yayının izini taşımıyor; araya başka yayın girmiş olabilir")
		}
	}
	return t.s
}

// swarmDurumu Swarm güncelleme durumunu bilinen adlarla sınırlar.
func swarmDurumu(s string) string {
	switch s {
	case "updating", "paused", "rollback_started", "rollback_paused", "rollback_completed":
		return s
	}
	return "bilinmeyen"
}

// disSaglik dış sağlık adresini üç kez art arda dener (bir düşüş sayacı sıfırlar; en çok dokuz deneme).
func (d *Denetci) disSaglik(ctx context.Context, t *toplayici, u politika.Urun) {
	if u.Saglik == "" || d.Saglik == nil {
		return
	}
	ardisik, son := 0, 0
	for deneme := 0; deneme < 9 && ardisik < 3; deneme++ {
		if deneme > 0 && d.SaglikAraligi > 0 {
			select {
			case <-ctx.Done():
				t.kotu("dış sağlık yarıda kaldı")
				return
			case <-time.After(d.SaglikAraligi):
			}
		}
		kod, err := d.Saglik.Kod(ctx, u.Saglik)
		son = kod
		if err == nil && kod == u.SaglikKod {
			ardisik++
		} else {
			ardisik = 0
		}
	}
	if ardisik >= 3 {
		t.iyi("dış sağlık 3/3 (%d)", u.SaglikKod)
	} else {
		t.kotu("dış sağlık art arda 3 kez %d vermedi (son %d)", u.SaglikKod, son)
	}
}

// HTTPSaglik dış sağlık adresini GET ile dener; yönlendirme izlenmez.
type HTTPSaglik struct{ HTTP *http.Client }

// Kod adresin HTTP kodudur.
func (h HTTPSaglik) Kod(ctx context.Context, adres string) (int, error) {
	c := h.HTTP
	if c == nil {
		c = &http.Client{Timeout: 15 * time.Second}
	}
	k := *c
	k.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, adres, nil)
	if err != nil {
		return 0, err
	}
	res, err := k.Do(req)
	if err != nil {
		return 0, err
	}
	res.Body.Close()
	return res.StatusCode, nil
}

// GeriAlma, doğrulama düşerse ne yapılacağıdır. Göçsüz üründe ajan kendisi önceki özete döner (imaj alanı + dağıtım +
// doğrulama). Göçlü üründe durur ve platform sorumlusuna yazar: eski imaj yeni şemada göç kipi açıkken açılmayabilir; geri dönüş
// önce göç kipini kapatmayı ister (bilet 16 ve 32 kapanınca bu da otomatik olur).
func GeriAlma(u politika.Urun, p plan.Urun) (otomatik bool, satir rapor.Satir) {
	if !u.Goc {
		return true, rapor.Yeni("geri-alma", u.Ad, rapor.Bilgi,
			fmt.Sprintf("otomatik: imaj alanı yayın öncesi özete (%s), dağıtım, doğrulama", rapor.KisaOzet(p.OncekiOzet)))
	}
	return false, rapor.Yeni("geri-alma", u.Ad, rapor.Bilgi,
		fmt.Sprintf("elle: önce göç kipi kapalı, sonra imaj alanı yayın öncesi özete (%s) ve dağıtım; göçler geri alınmaz", rapor.KisaOzet(p.OncekiOzet)))
}

// GitHubIz ürün deposunun production dalının başındaki commit'in konusunu GitHub'dan kimliksiz okur (ürün depoları
// herkese açık; ajanın App'i ürün depolarını göremez). Saatte 60 istek sınırı yeter: yayın başına ürün başına bir okuma.
type GitHubIz struct {
	Taban string
	HTTP  *http.Client
}

// ProductionKonusu commit iletisinin ilk satırıdır.
func (g GitHubIz) ProductionKonusu(ctx context.Context, urun string) (string, error) {
	taban := g.Taban
	if taban == "" {
		taban = "https://api.github.com"
	}
	c := g.HTTP
	if c == nil {
		c = &http.Client{Timeout: 15 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, taban+"/repos/"+politika.Sahip+"/"+urun+"/commits/production", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "skylab-deployer")
	res, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub production commit'i: HTTP %d", res.StatusCode)
	}
	var v struct {
		Commit struct {
			Message string `json:"message"`
		} `json:"commit"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&v); err != nil {
		return "", errors.New("GitHub production commit'i çözülemedi")
	}
	konu, _, _ := strings.Cut(v.Commit.Message, "\n")
	return konu, nil
}

// SaglikDenetimi sonra denetimi için dış sağlığı tek başına koşar.
func (d *Denetci) SaglikDenetimi(ctx context.Context, u politika.Urun) Sonuc {
	t := &toplayici{adim: "sonra", urun: u.Ad, s: Sonuc{Gecti: true}}
	d.disSaglik(ctx, t, u)
	return t.s
}
