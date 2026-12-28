package rabbitmq

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Komut bir programı koşar; hata çıkış kodudur (testte sahte).
type Komut func(ctx context.Context, argv []string, girdi io.Reader, cikti, hata io.Writer) error

func kos(ctx context.Context, argv []string, girdi io.Reader, cikti, hata io.Writer) error {
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	c.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "DOCKER_CONFIG=/nonexistent", "LC_ALL=C"}
	c.Stdin, c.Stdout, c.Stderr = girdi, cikti, hata
	// Kesilen komutun borularını tutan bir çocuk süreç beklemeyi uzatmasın.
	c.WaitDelay = 5 * time.Second
	return c.Run()
}

const (
	komutSuresi = time.Minute
	// ctlSuresi rabbitmqctl'in kendi süresidir (saniye), komutSuresi'nden kısa: docker istemcisi kesilince kabın içindeki
	// rabbitmqctl arkada sürmesin. Süre yanıtı beklemeyi keser: broker'ın başladığı iş yine de tamamlanabilir.
	ctlSuresi  = "45"
	enCokCikti = 16 << 20
)

// broker bir ortamın RabbitMQ kabıyla docker üzerinden konuşur: ağdan bağlanmaz, parola bilmez.
type broker struct {
	ortam string
	komut Komut
}

// kap broker'ın koşan kabıdır. Uygulamadan önce ve sonra aynı olmalı: aynı kap, aynı başlangıç zamanı.
type kap struct{ kimlik, basladi string }

type canliKullanici struct {
	Ad        string   `json:"name"`
	Etiketler []string `json:"tags"`
}

type canliVhost struct {
	Ad string `json:"name"`
	// Varsayılan kuyruk türü vhost'un açılışına göre iki yerden birinde yazar.
	KuyrukTuru string `json:"default_queue_type"`
	Bilgi      struct {
		KuyrukTuru string `json:"default_queue_type"`
	} `json:"metadata"`
}

// parametre broker'ın çalışma parametresidir (shovel, federation, operator policy, sınır). Değeri hiç okunmaz: içinde
// parolalı bir adres olabilir.
type parametre struct {
	Vhost   string `json:"vhost"`
	Bilesen string `json:"component"`
	Ad      string `json:"name"`
}

// canli broker'ın dışa verdiği tanımlardan motorun baktığı kısımdır. Dışa verilen tanım parola özetlerini de taşır; bu
// türde yerleri olmadığı için okunurken düşerler ve plana, günlüğe, yedeğe giremezler.
type canli struct {
	Kullanicilar []canliKullanici `json:"users"`
	Vhostlar     []canliVhost     `json:"vhosts"`
	Parametreler []parametre      `json:"parameters"`
	Izinler      []izin           `json:"permissions"`
	KonuIzinleri []konuIzni       `json:"topic_permissions"`
	topoloji
}

// docker komutunu koşar ve çıktısını verir. ayrinti doğruysa komutun hata metni de hataya eklenir (yalnız sunucu günlüğüne
// gider); tanımları okuyan komutta eklenmez.
func (b broker) docker(ctx context.Context, girdi []byte, ayrinti bool, arg ...string) ([]byte, error) {
	ctx, bitir := context.WithTimeout(ctx, komutSuresi)
	defer bitir()
	var in io.Reader
	if girdi != nil {
		in = bytes.NewReader(girdi)
	}
	cikti, hata := &sinirli{kalan: enCokCikti}, &sinirli{kalan: 4 << 10}
	err := b.komut(ctx, append([]string{"docker"}, arg...), in, cikti, hata)
	if err != nil {
		ek := ""
		if ayrinti {
			ek = ": " + strings.Join(strings.Fields(hata.String()), " ")
		}
		return nil, fmt.Errorf("%s: %w%s", arg[0], err, ek)
	}
	if cikti.tasti {
		return nil, errors.New("komutun çıktısı sınırı aşıyor")
	}
	return cikti.Bytes(), nil
}

// sinirli en çok belirli bir boyuta kadar tutan tampondur; fazlası atılır, komut kesilmez.
type sinirli struct {
	bytes.Buffer
	kalan int
	tasti bool
}

func (s *sinirli) Write(b []byte) (int, error) {
	n := min(len(b), s.kalan)
	s.tasti = s.tasti || n < len(b)
	s.kalan -= n
	s.Buffer.Write(b[:n])
	return len(b), nil
}

var reKap = regexp.MustCompile(`^[0-9a-f]{64}$`)

// kap broker'ın tek koşan kabını bulur.
func (b broker) kap(ctx context.Context) (kap, error) {
	out, err := b.docker(ctx, nil, true, "ps", "--no-trunc", "--filter", "status=running", "--filter", "label=com.docker.swarm.service.name",
		"--format", `{{.ID}} {{.Label "com.docker.swarm.service.name"}}`)
	if err != nil {
		return kap{}, err
	}
	// Dokploy servis adının sonuna altı rastgele karakter ekler.
	re := regexp.MustCompile(`^sky-lab-` + regexp.QuoteMeta(b.ortam) + `-rabbitmq-[a-z0-9]{6}$`)
	var kaplar []string
	for satir := range strings.Lines(string(out)) {
		if id, ad, _ := strings.Cut(strings.TrimSpace(satir), " "); reKap.MatchString(id) && re.MatchString(ad) {
			kaplar = append(kaplar, id)
		}
	}
	if len(kaplar) != 1 {
		return kap{}, fmt.Errorf("%s broker'ının tek koşan kabı olmalı; %d bulundu", b.ortam, len(kaplar))
	}
	out, err = b.docker(ctx, nil, true, "inspect", "--type", "container", "--format", "{{.State.StartedAt}}", kaplar[0])
	if err != nil {
		return kap{}, err
	}
	k := kap{kimlik: kaplar[0], basladi: strings.TrimSpace(string(out))}
	if _, err := time.Parse(time.RFC3339Nano, k.basladi); err != nil {
		return kap{}, errors.New("kabın başlangıç zamanı okunamadı")
	}
	return k, nil
}

func (b broker) ctl(ctx context.Context, k kap, girdi []byte, ayrinti bool, arg ...string) ([]byte, error) {
	on := []string{"exec", "-u", "rabbitmq"}
	if girdi != nil {
		on = append(on, "-i")
	}
	return b.docker(ctx, girdi, ayrinti, append(append(on, k.kimlik, "rabbitmqctl", "-q", "--timeout", ctlSuresi), arg...)...)
}

// oku canlı tanımları okur; hiçbir şey yazmaz.
func (b broker) oku(ctx context.Context, k kap) (canli, error) {
	out, err := b.ctl(ctx, k, nil, false, "export_definitions", "-", "--format", "json")
	if err != nil {
		return canli{}, err
	}
	defer clear(out) // parola özetleri bellekte kalmasın
	var c canli
	d := json.NewDecoder(bytes.NewReader(out))
	if err := d.Decode(&c); err != nil {
		// Çözücünün iletisi okunan metinden parça taşıyabilir.
		return canli{}, errors.New("canlı tanımlar okunamadı")
	}
	return c, nil
}

// yaz verilen nesneleri içe aldırır. İçe alma eklemedir: broker verilmeyen nesneye dokunmaz. Sonuç geri okunarak doğrulanır.
func (b broker) yaz(ctx context.Context, k kap, yuk any) error {
	j, err := json.Marshal(yuk)
	if err != nil {
		return err
	}
	_, err = b.ctl(ctx, k, j, true, "import_definitions", "/dev/stdin", "--format", "json")
	return err
}

// bagSil tek bir bağı siler. rabbitmqctl'de bağ silen komut yoktur; adlar ve anahtar tanımlar okunurken denetlenmiştir ve
// tırnak ya da ters bölü taşıyamaz.
func (b broker) bagSil(ctx context.Context, k kap, x bag) error {
	kaynak := func(tur, ad string) string {
		return fmt.Sprintf(`rabbit_misc:r(<<"%s">>, %s, <<"%s">>)`, x.Vhost, tur, ad)
	}
	out, err := b.ctl(ctx, k, nil, true, "eval", fmt.Sprintf(`rabbit_binding:remove({binding, %s, <<"%s">>, %s, []}, <<"skylab-deployer">>).`,
		kaynak("exchange", x.Kaynak), x.Anahtar, kaynak("queue", x.Hedef)))
	if err == nil && strings.TrimSpace(string(out)) != "ok" {
		err = errors.New("broker bağı silmedi")
	}
	return err
}

// dolu verilen kuyruklardan boş olduğu kesin olmayanları verir: mesajı ya da tüketicisi olan, çalışmayan (state running
// değil), sayısı ölçülmemiş ya da listede hiç görünmeyen.
func (b broker) dolu(ctx context.Context, k kap, vhost string, adlar []string) ([]string, error) {
	out, err := b.ctl(ctx, k, nil, true, "list_queues", "-p", vhost, "--formatter", "json", "name", "state", "messages", "consumers")
	if err != nil {
		return nil, err
	}
	var l []struct {
		Ad    string `json:"name"`
		Durum string `json:"state"`
		// Ölçülmemiş sayı boş metin olarak gelir.
		Mesaj       json.RawMessage `json:"messages"`
		Tuketiciler json.RawMessage `json:"consumers"`
	}
	if err := json.Unmarshal(out, &l); err != nil {
		return nil, errors.New("kuyruk sayıları okunamadı")
	}
	bos := map[string]bool{}
	for _, q := range l {
		bos[q.Ad] = q.Durum == "running" && string(q.Mesaj) == "0" && string(q.Tuketiciler) == "0"
	}
	var d []string
	for _, ad := range adlar {
		if !bos[ad] {
			d = append(d, ad)
		}
	}
	return d, nil
}

// kuyrukSil kuyruğu siler. Quorum kuyrukta rabbitmqctl'in "yalnız boşsa" seçeneği yoktur; boş olduğuna çağıran bakar (dolu).
func (b broker) kuyrukSil(ctx context.Context, k kap, vhost, ad string) error {
	_, err := b.ctl(ctx, k, nil, true, "delete_queue", "-p", vhost, ad)
	return err
}
