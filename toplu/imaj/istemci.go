package imaj

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/ghcr"
	"github.com/skylab-kulubu/skylab-infra/agent/sunucu"
	"github.com/skylab-kulubu/skylab-infra/toplu/urun"
)

var okunanEtiket = regexp.MustCompile(`^(production|latest|sha-[0-9a-f]{7}|v[0-9]+(\.[0-9]+){0,2})$`)

// Istemci yalnız Urun'ün GHCR etiketlerini, imaj kanıtını ve sandbox
// sağlığını okur. GitHub jetonu yalnız kanıt doğrulayıcısına verilir.
type Istemci struct {
	Urun     urun.Urun
	Jeton    string
	tasiyici http.RoundTripper
}

func (i Istemci) httpIstemcisi() *http.Client {
	return &http.Client{
		Transport:     i.tasiyici,
		Timeout:       20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (i Istemci) Ozet(ctx context.Context, ad, etiket string) (string, error) {
	if ad != i.Urun.Imaj() || !okunanEtiket.MatchString(etiket) {
		return "", errors.New("beklenmeyen imaj veya etiket")
	}
	h := i.httpIstemcisi()
	h.Transport = dizinDenetimi{i.tasiyici, i.Urun.Hat.TekPlatform}
	g := ghcr.Istemci{HTTP: h}
	return g.Ozet(ctx, ad, etiket)
}

// Ortak GHCR okuyucusu tek platformlu imajları da okuyabilir. Hat
// ürünün tablosunda yazanı bekler: bir dizin ya da tek imaj. Bu kural
// önceki production özeti için de geçerli.
type dizinDenetimi struct {
	alt         http.RoundTripper
	tekPlatform bool
}

func (d dizinDenetimi) RoundTrip(r *http.Request) (*http.Response, error) {
	if d.alt == nil {
		d.alt = http.DefaultTransport
	}
	res, err := d.alt.RoundTrip(r)
	if err != nil || r.Method != http.MethodHead || res.StatusCode != http.StatusOK {
		return res, err
	}
	turler := []string{"application/vnd.oci.image.index.v1+json", "application/vnd.docker.distribution.manifest.list.v2+json"}
	if d.tekPlatform {
		turler = []string{"application/vnd.oci.image.manifest.v1+json", "application/vnd.docker.distribution.manifest.v2+json"}
	}
	tur, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || len(res.Header.Values("Content-Type")) != 1 || len(res.Header.Values("Docker-Content-Digest")) != 1 || !slices.Contains(turler, tur) {
		res.Body.Close()
		return nil, errors.New("GHCR imaj dizini ve özeti tekil olmalı")
	}
	return res, nil
}

func (i Istemci) Saglik(ctx context.Context, adres string) (int, error) {
	if adres == "" || adres != i.Urun.SandboxSaglik {
		return 0, errors.New("beklenmeyen sandbox adresi")
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, adres, nil)
	if err != nil {
		return 0, err
	}
	yanit, err := i.httpIstemcisi().Do(r)
	if err != nil {
		return 0, errors.New("sandbox sağlık adresine erişilemedi")
	}
	yanit.Body.Close()
	return yanit.StatusCode, nil
}

func (i Istemci) Derleme(ctx context.Context, adres string) (string, error) {
	if adres != i.Urun.SandboxSayfa {
		return "", errors.New("beklenmeyen sandbox adresi")
	}
	return sunucu.HTTPSaglik{HTTP: i.httpIstemcisi()}.Derleme(ctx, adres)
}

// Dogrula ürünün ortak derleme akışındaki imza politikasını uygular.
// Doğrulayıcıya etiket yerine dizin özeti verilir. Çıktı ve ortam
// değişkenleri rapora taşınmaz, kişisel gh ayarları okunmaz.
func (i Istemci) Dogrula(ctx context.Context, kaynakSHA, ozet string) error {
	if !gecerliSHA(kaynakSHA) || !dizinOzeti.MatchString(ozet) || i.Jeton == "" {
		return errors.New("imaj doğrulaması için kaynak, özet ve jeton gerekli")
	}
	ev, err := os.MkdirTemp("", "toplu-imaj-")
	if err != nil {
		return errors.New("imza denetimi için geçici dizin açılamadı")
	}
	defer os.RemoveAll(ev)
	ctx, iptal := context.WithTimeout(ctx, time.Minute)
	defer iptal()
	c := exec.CommandContext(ctx, "gh", "attestation", "verify", "oci://"+i.Urun.Imaj()+"@"+ozet,
		"--repo", i.Urun.Depo(), "--source-ref", "refs/heads/main", "--source-digest", kaynakSHA,
		"--signer-workflow", i.Urun.Hat.Imzalayan, "--deny-self-hosted-runners", "--format=json")
	c.Dir = ev
	c.Env = []string{"HOME=" + ev, "GH_TOKEN=" + i.Jeton, "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1"}
	cikti, err := c.StdoutPipe()
	if err != nil || c.Start() != nil {
		return errors.New("imza denetimi başlatılamadı")
	}
	const sinir = 8 << 20
	ham, err := io.ReadAll(io.LimitReader(cikti, sinir+1))
	cikti.Close()
	if c.Wait() != nil || err != nil || len(ham) > sinir || !kanitGecerli(ham, i.Urun, kaynakSHA, ozet) {
		return errors.New("imajın kaynak kanıtı doğrulanamadı")
	}
	return nil
}
