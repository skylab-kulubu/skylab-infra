// Package docker, yayın ajanının Docker'ı (Swarm) okuyan istemcisidir: bir servisin imaj alanı ve güncelleme durumu,
// koşan görevlerinin imaj özeti ve sağlığı, Dokploy API'sinin yayınlandığı bağlantı noktası. Docker Engine API'sine
// yerel soketten (/var/run/docker.sock) yalnız GET ile gider; hiçbir şey başlatmaz, durdurmaz, değiştirmez.
package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
)

// VarsayilanSoket Docker Engine API'sinin yerel soketi.
const VarsayilanSoket = "/var/run/docker.sock"

const enCokGovde = 16 << 20

// Istemci Docker Engine API istemcisidir. Taban verilirse (test) o adrese HTTP ile gider, verilmezse sokete.
type Istemci struct {
	Soket string
	Taban string
	http  *http.Client
}

func (i *Istemci) istemci() (*http.Client, string) {
	if i.Taban != "" {
		if i.http == nil {
			i.http = &http.Client{Timeout: 30 * time.Second}
		}
		return i.http, strings.TrimSuffix(i.Taban, "/")
	}
	if i.http == nil {
		soket := i.Soket
		if soket == "" {
			soket = VarsayilanSoket
		}
		d := &net.Dialer{Timeout: 5 * time.Second}
		i.http = &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return d.DialContext(ctx, "unix", soket) },
		}}
	}
	return i.http, "http://docker"
}

// ErrYok: servis, görev ya da imaj yok.
var ErrYok = errors.New("docker: yok")

func (i *Istemci) al(ctx context.Context, yol string, v any) error {
	h, taban := i.istemci()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, taban+yol, nil)
	if err != nil {
		return err
	}
	res, err := h.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("docker: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return ErrYok
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("docker: HTTP %d", res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, enCokGovde)).Decode(v)
}

// Servis bir Swarm servisinin ajanın baktığı alanlarıdır.
type Servis struct {
	Imaj string
	// Guncelleme Swarm'ın son güncelleme durumu (boş: hiç güncellenmedi; completed; rollback_*; paused …).
	Guncelleme string
}

// Servis servisi okur.
func (i *Istemci) Servis(ctx context.Context, ad string) (Servis, error) {
	var v struct {
		Spec struct {
			TaskTemplate struct {
				ContainerSpec struct {
					Image string `json:"Image"`
				} `json:"ContainerSpec"`
			} `json:"TaskTemplate"`
		} `json:"Spec"`
		UpdateStatus *struct {
			State string `json:"State"`
		} `json:"UpdateStatus"`
	}
	if err := i.al(ctx, "/services/"+url.PathEscape(ad), &v); err != nil {
		return Servis{}, err
	}
	s := Servis{Imaj: v.Spec.TaskTemplate.ContainerSpec.Image}
	if v.UpdateStatus != nil {
		s.Guncelleme = v.UpdateStatus.State
	}
	return s, nil
}

// Gorev koşan bir görevin özeti ve sağlığıdır.
type Gorev struct {
	// Ozet görevin kabının imajının bu imaj adı için kayıt defteri özeti (sha256:…); bulunamazsa boş.
	Ozet string
	// Saglik: healthy, unhealthy, starting, yok (imajda sağlık denetimi yok) ya da KapYok.
	Saglik string
}

// KapYok: görevin kabı o an yok (yeni açılıyor ya da yeniden başlıyor); özeti de bilinmez.
const KapYok = "kap-yok"

// kaplar servisin istenen durumu "running" olan görevlerinin kap kimlikleridir (kabı daha açılmamış görevde boş).
func (i *Istemci) kaplar(ctx context.Context, servis string) ([]string, error) {
	suzgec, _ := json.Marshal(map[string][]string{"service": {servis}, "desired-state": {"running"}})
	var gorevler []struct {
		Status struct {
			ContainerStatus *struct {
				ContainerID string `json:"ContainerID"`
			} `json:"ContainerStatus"`
		} `json:"Status"`
	}
	if err := i.al(ctx, "/tasks?filters="+url.QueryEscape(string(suzgec)), &gorevler); err != nil {
		return nil, err
	}
	var l []string
	for _, g := range gorevler {
		id := ""
		if g.Status.ContainerStatus != nil {
			id = g.Status.ContainerStatus.ContainerID
		}
		l = append(l, id)
	}
	return l, nil
}

// KosanGorevler servisin istenen durumu "running" olan görevlerinin kaplarına bakar ve imaj (etiketsiz ad) için
// kayıt defteri özetini ve sağlığı verir. Sihirbazın svc_digests/task_check'iyle aynı yol: görev → kap → imaj →
// RepoDigests.
func (i *Istemci) KosanGorevler(ctx context.Context, servis, imaj string) ([]Gorev, error) {
	kaplar, err := i.kaplar(ctx, servis)
	if err != nil {
		return nil, err
	}
	var sonuc []Gorev
	for _, id := range kaplar {
		if id == "" {
			sonuc = append(sonuc, Gorev{Saglik: KapYok})
			continue
		}
		var kap struct {
			Image string `json:"Image"`
			State struct {
				Health *struct {
					Status string `json:"Status"`
				} `json:"Health"`
			} `json:"State"`
		}
		if err := i.al(ctx, "/containers/"+url.PathEscape(id)+"/json", &kap); err != nil {
			if errors.Is(err, ErrYok) {
				sonuc = append(sonuc, Gorev{Saglik: KapYok})
				continue
			}
			return nil, err
		}
		gr := Gorev{Saglik: "yok"}
		if kap.State.Health != nil {
			gr.Saglik = kap.State.Health.Status
		}
		var im struct {
			RepoDigests []string `json:"RepoDigests"`
		}
		if err := i.al(ctx, "/images/"+url.PathEscape(kap.Image)+"/json", &im); err != nil && !errors.Is(err, ErrYok) {
			return nil, err
		}
		for _, r := range im.RepoDigests {
			if ad, oz, ok := strings.Cut(r, "@"); ok && ad == imaj {
				gr.Ozet = oz
				break
			}
		}
		sonuc = append(sonuc, gr)
	}
	return sonuc, nil
}

// Ozetler görevlerin tekil özetleridir (sıralı; özetsiz görev "özetsiz").
func Ozetler(g []Gorev) []string {
	m := map[string]bool{}
	for _, x := range g {
		o := x.Ozet
		if o == "" {
			o = "özetsiz"
		}
		m[o] = true
	}
	var s []string
	for o := range m {
		s = append(s, o)
	}
	sort.Strings(s)
	return s
}

// HepsiOzette en az bir görev koştuğunu ve hepsinin bu özette olduğunu söyler.
func HepsiOzette(g []Gorev, ozet string) bool {
	oz := Ozetler(g)
	return len(oz) == 1 && oz[0] == ozet
}

// KosanKap adı onek ile başlayan tek koşan kabın kimliğini verir. Hiç yoksa ya da birden çoksa hatadır: yanlış kaba
// bakmaktansa durulur.
func (i *Istemci) KosanKap(ctx context.Context, onek string) (string, error) {
	l, err := i.adliKaplar(ctx, onek, "running")
	if err != nil {
		return "", err
	}
	if len(l) != 1 || l[0] == "" {
		return "", fmt.Errorf("docker: beklenen kap bulunamadı (%d eşleşme)", len(l))
	}
	return l[0], nil
}

// YasayanKap adı onek ile başlayan, işi bitmemiş bir kap olduğunu söyler.
func (i *Istemci) YasayanKap(ctx context.Context, onek string) (bool, error) {
	l, err := i.adliKaplar(ctx, onek, "running", "paused", "restarting")
	return len(l) > 0, err
}

// KapDurumu adı tam olarak verilen kabın halidir; sıfır değer kabın olmadığıdır.
type KapDurumu struct {
	Durum     string // created, running, paused, restarting, removing, exited, dead
	Basladigi time.Time
	CikisKodu int
}

// Var: kap duruyor (bitmiş de olabilir).
func (k KapDurumu) Var() bool { return k.Durum != "" }

// Basladi: kabın süreci en az bir kez koştu.
func (k KapDurumu) Basladi() bool { return !k.Basladigi.IsZero() }

// Kosuyor: kap ne bitmiş ne de hiç başlamadan kalmış. Tanınmayan bir hal koşuyor sayılır.
func (k KapDurumu) Kosuyor() bool {
	return k.Var() && !slices.Contains([]string{"created", "exited", "dead"}, k.Durum)
}

// KapDurumu kabın yalnız halini okur; ortamını taşımaz.
func (i *Istemci) KapDurumu(ctx context.Context, ad string) (KapDurumu, error) {
	var v struct {
		Ad    string `json:"Name"`
		State struct {
			Status    string    `json:"Status"`
			StartedAt time.Time `json:"StartedAt"`
			ExitCode  int       `json:"ExitCode"`
		} `json:"State"`
	}
	err := i.al(ctx, "/containers/"+url.PathEscape(ad)+"/json", &v)
	switch {
	case errors.Is(err, ErrYok):
		return KapDurumu{}, nil
	case err != nil:
		return KapDurumu{}, err
	case v.Ad != "/"+ad || v.State.Status == "": // Docker kimliğin başıyla da bulur
		return KapDurumu{}, errors.New("docker: kabın hali beklenen biçimde değil")
	}
	return KapDurumu{Durum: v.State.Status, Basladigi: v.State.StartedAt, CikisKodu: v.State.ExitCode}, nil
}

// adliKaplar adı onek ile başlayan, bu durumlardan birindeki kapların kimlikleridir.
func (i *Istemci) adliKaplar(ctx context.Context, onek string, durumlar ...string) ([]string, error) {
	suzgec, _ := json.Marshal(map[string][]string{"name": {onek}, "status": durumlar})
	var l []struct {
		ID    string   `json:"Id"`
		Adlar []string `json:"Names"`
	}
	if err := i.al(ctx, "/containers/json?filters="+url.QueryEscape(string(suzgec)), &l); err != nil {
		return nil, err
	}
	var bulunan []string
	for _, k := range l {
		// Docker'ın süzgeci adın içinde de arar.
		if slices.ContainsFunc(k.Adlar, func(ad string) bool { return strings.HasPrefix(ad, "/"+onek) }) {
			bulunan = append(bulunan, k.ID)
		}
	}
	return bulunan, nil
}

// OrtamdaMi çalışan servis tanımında ad'ın değerinin tam olarak beklenen olduğunu söyler. Değerin kendisi hiçbir yere
// taşınmaz. yokken, ad yazılı değilse ya da boşsa verilecek yanıttır.
func (i *Istemci) OrtamdaMi(ctx context.Context, servis, ad, beklenen string, yokken bool) (bool, error) {
	var v struct {
		Spec struct {
			TaskTemplate struct {
				ContainerSpec *struct {
					Env []string `json:"Env"`
				} `json:"ContainerSpec"`
			} `json:"TaskTemplate"`
		} `json:"Spec"`
	}
	if err := i.al(ctx, "/services/"+url.PathEscape(servis), &v); err != nil {
		return false, err
	}
	if v.Spec.TaskTemplate.ContainerSpec == nil {
		return false, errors.New("docker: servis tanımı okunamadı")
	}
	deger := ""
	for _, x := range v.Spec.TaskTemplate.ContainerSpec.Env {
		if d, ok := strings.CutPrefix(x, ad+"="); ok {
			deger = d // aynı ad iki kez varsa süreç sonuncuyu görür
		}
	}
	if deger == "" {
		return yokken, nil
	}
	return deger == beklenen, nil
}

// GorevKabi bir servisin koşan görevinin kabıdır.
type GorevKabi struct {
	ID string
	// Deger istenen ortam değişkeninin değeridir; sır olabilir, günlüğe ve hataya yazılmaz.
	Deger string
	// Baglar kaba dışarıdan bağlanan yollardır.
	Baglar []Bag
}

// Bag kaba bağlanmış bir yoldur. Tur "bind" değilse Kaynak sunucudaki bir yol olmayabilir.
type Bag struct {
	Tur    string `json:"Type"`
	Kaynak string `json:"Source"`
	Hedef  string `json:"Destination"`
}

// GorevKabi servisin koşan ilk kabını, ortamdaki ad değişkeninin değeriyle verir. Koşan kap ya da değişken yoksa hatadır.
func (i *Istemci) GorevKabi(ctx context.Context, servis, ad string) (GorevKabi, error) {
	kaplar, err := i.kaplar(ctx, servis)
	if err != nil {
		return GorevKabi{}, err
	}
	for _, id := range kaplar {
		if id == "" {
			continue
		}
		var v struct {
			State struct {
				Running bool `json:"Running"`
			} `json:"State"`
			Config struct {
				Env []string `json:"Env"`
			} `json:"Config"`
			Mounts []Bag `json:"Mounts"`
		}
		if err := i.al(ctx, "/containers/"+url.PathEscape(id)+"/json", &v); err != nil && !errors.Is(err, ErrYok) {
			return GorevKabi{}, err
		}
		if !v.State.Running {
			continue
		}
		k := GorevKabi{ID: id, Baglar: v.Mounts}
		for _, x := range v.Config.Env {
			if d, ok := strings.CutPrefix(x, ad+"="); ok {
				k.Deger = d
			}
		}
		if k.Deger == "" {
			return GorevKabi{}, fmt.Errorf("docker: görevin ortamında %s yok", ad)
		}
		return k, nil
	}
	return GorevKabi{}, errors.New("docker: servisin koşan kabı yok")
}

// SaglikPayi servisin koşan kabının sağlık denetiminin yeni açılan göreve tanıdığı süredir: başlangıç süresi ve yeniden
// denemeler. Göçleri açılışta uygulayan imaj bu sürede dinlemeye başlamazsa Swarm görevi öldürür. Denetim yoksa 0.
func (i *Istemci) SaglikPayi(ctx context.Context, servis string) (time.Duration, error) {
	kaplar, err := i.kaplar(ctx, servis)
	if err != nil {
		return 0, err
	}
	for _, id := range kaplar {
		if id == "" {
			continue
		}
		var kap struct {
			Config struct {
				Healthcheck *struct {
					Test        []string      `json:"Test"`
					Interval    time.Duration `json:"Interval"`
					StartPeriod time.Duration `json:"StartPeriod"`
					Retries     int           `json:"Retries"`
				} `json:"Healthcheck"`
			} `json:"Config"`
		}
		if err := i.al(ctx, "/containers/"+url.PathEscape(id)+"/json", &kap); errors.Is(err, ErrYok) {
			continue
		} else if err != nil {
			return 0, err
		}
		h := kap.Config.Healthcheck
		if h == nil || len(h.Test) == 0 || h.Test[0] == "NONE" {
			return 0, nil
		}
		// Yazılmamış değerlerde Docker'ın varsayılanları.
		aralik, deneme := h.Interval, h.Retries
		if aralik == 0 {
			aralik = 30 * time.Second
		}
		if deneme == 0 {
			deneme = 3
		}
		return h.StartPeriod + aralik*time.Duration(deneme), nil
	}
	return 0, errors.New("docker: servisin koşan kabı yok")
}

// KokDizin Docker'ın imajları, kapları ve veri birimlerini tuttuğu dizindir.
func (i *Istemci) KokDizin(ctx context.Context) (string, error) {
	var v struct {
		Kok string `json:"DockerRootDir"`
	}
	if err := i.al(ctx, "/info", &v); err != nil {
		return "", err
	}
	if !strings.HasPrefix(v.Kok, "/") {
		return "", errors.New("docker: kök dizin okunamadı")
	}
	return v.Kok, nil
}

// DokployPortu, dokploy servisinin 3000/TCP için yayınladığı portu verir.
// Tek bir eşleşme doğrulanamazsa 0 döner. Bu durumda bağlantı kurulmaz.
func (i *Istemci) DokployPortu(ctx context.Context) int {
	var v struct {
		Spec struct {
			Name string `json:"Name"`
		} `json:"Spec"`
		Endpoint struct {
			Ports []struct {
				Protocol      string `json:"Protocol"`
				TargetPort    int    `json:"TargetPort"`
				PublishedPort int    `json:"PublishedPort"`
			} `json:"Ports"`
		} `json:"Endpoint"`
	}
	if err := i.al(ctx, "/services/dokploy", &v); err != nil || v.Spec.Name != "dokploy" {
		return 0
	}
	var port int
	for _, p := range v.Endpoint.Ports {
		if p.TargetPort != 3000 {
			continue
		}
		if port != 0 || p.Protocol != "tcp" || p.PublishedPort < 1 || p.PublishedPort > 65535 {
			return 0
		}
		port = p.PublishedPort
	}
	return port
}
