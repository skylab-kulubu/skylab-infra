// Package ansible, sunucudaki ayar dosyalarının depodaki istenen hâlden farkını Ansible'ın denetim kipiyle ölçer. Yalnız
// okur: uygulayan bir işlevi yoktur, bu yüzden ajanın onaylı ayar akışına motor olarak giremez.
package ansible

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/ansible/denetim"
)

const (
	// Dizin depodaki Ansible dizinidir.
	Dizin = "ansible"
	// VarsayilanKurulum araçların sunucudaki yeridir (ci/ansible.sh kur). DepoDisi herkese açık olmayan değerlerdir.
	VarsayilanKurulum = "/var/lib/skylab-deployer/ansible"
	DepoDisi          = "/etc/skylab-infra/ansible/depo-disi.yml"

	// aracOzeti kilit dosyalarının özetidir (ansible/gereksinimler.txt, ardından ansible/koleksiyonlar.liste). Koda
	// gömülüdür: commit, sunucuda root olarak koşacak başka bir araç sürümü isteyemez.
	aracOzeti = "4a129181e24dc95dae81cbf41c70606533808ddbf31d6cac1a4695b07ffd021e"

	konak = "sunucu"
)

// Motor Ansible oyununu yalnız denetim kipinde koşar.
type Motor struct {
	Kurulum  string
	DepoDisi string
	// MainBasi main'in başındaki commit'i GitHub'dan okur. Oyun root olarak koştuğu için motor, çağıranın verdiği
	// commit'e güvenmez.
	MainBasi func(context.Context) (string, error)
	Gunluk   func(bicim string, a ...any)

	kos func(ctx context.Context, dizin string, komut []string) (cikti, hata []byte, err error)
}

// Ad kaynağın adıdır.
func (m *Motor) Ad() string { return "ansible" }

// Drift canlının istenen hâlden farkıdır. Plan ancak bütün görevler başarıyla biterse vardır.
func (m *Motor) Drift(ctx context.Context, g motor.Girdi) (motor.Plan, error) {
	if bas, err := m.MainBasi(ctx); err != nil || g.Commit == "" || bas != g.Commit {
		return motor.Plan{}, errors.Join(errors.New("commit'in main'de olduğu doğrulanamadı"), err)
	}
	// Kurallar ajanın sürümündendir, denetlenen commit'ten değil.
	bulgular, err := denetim.Denetle(g.Dizin)
	if err != nil {
		return motor.Plan{}, err
	}
	if len(bulgular) > 0 {
		return motor.Plan{}, fmt.Errorf("güvenlik denetimi %d bulgu verdi; ilki: %v", len(bulgular), bulgular[0])
	}
	surum, err := os.ReadFile(filepath.Join(m.Kurulum, "surum"))
	if err != nil {
		return motor.Plan{}, fmt.Errorf("Ansible kurulu değil: %w", err)
	}
	if strings.TrimSpace(string(surum)) != aracOzeti {
		return motor.Plan{}, errors.New("kurulu Ansible sürümleri ajanın kilit dosyalarıyla aynı değil")
	}
	disi, err := os.ReadFile(m.DepoDisi)
	if err != nil {
		return motor.Plan{}, err
	}
	kos := m.kos
	if kos == nil {
		kos = calistir
	}
	// Geçici dosyalarda depo dışı değer olabilir ve yarıda kesilen koşu onları bırakır; bu yüzden her koşunun dizini ayrıdır.
	ev, err := os.MkdirTemp("", "skylab-ansible-")
	if err != nil {
		return motor.Plan{}, err
	}
	defer os.RemoveAll(ev)
	cikti, hata, err := kos(ctx, filepath.Join(g.Dizin, Dizin), m.komut(ev))
	degisen, okuma := degisenler(cikti)
	if err != nil || okuma != nil {
		m.Gunluk("ansible: hata çıktısı: %.2000s", hata)
		return motor.Plan{}, errors.Join(errors.New("oyun başarıyla bitmedi; plan yok"), okuma, err)
	}
	p := motor.Plan{Motor: m.Ad(), Bos: len(degisen) == 0}
	oz := sha256.Sum256(disi)
	// Depo dışı bir değer değişirse çıktı bunu göstermez (no_log); özetleri bu yüzden plana girer.
	p.Ham, err = json.Marshal(map[string]any{"gorevler": degisen, "depo_disi": hex.EncodeToString(oz[:]), "araclar": aracOzeti})
	if err != nil {
		return motor.Plan{}, err
	}
	for _, d := range degisen {
		p.Satirlar = append(p.Satirlar, rapor.Yeni("plan", m.Ad(), rapor.Bilgi, fmt.Sprintf("%s: %d fark", d.Gorev, len(d.Sonuc))))
	}
	if !p.Bos {
		m.Gunluk("ansible: %.20000s", p.Ham)
	}
	return p, nil
}

// komut ansible/README.md'deki sözleşmenin komutudur. Modüllerin geçici dizini ayrıca verilir: Ansible onu HOME'dan değil,
// parola dosyasındaki ev dizininden türetir, o da ajanın biriminde kapalıdır.
func (m *Motor) komut(ev string) []string {
	return []string{"env", "-i", "PATH=/usr/bin:/bin", "LC_ALL=C.UTF-8", "HOME=" + ev, "ANSIBLE_HOME=" + ev,
		"ANSIBLE_REMOTE_TMP=" + filepath.Join(ev, "tmp"),
		"ANSIBLE_COLLECTIONS_PATH=" + filepath.Join(m.Kurulum, "koleksiyonlar"),
		filepath.Join(m.Kurulum, "venv/bin/ansible-playbook"), "--check", "--diff", "sunucu.yml"}
}

func calistir(ctx context.Context, dizin string, komut []string) (cikti, hata []byte, err error) {
	var c, h bytes.Buffer
	x := exec.CommandContext(ctx, "/usr/bin/env", komut[1:]...)
	x.Dir, x.Stdout, x.Stderr = dizin, &c, &h
	// Ansible'ın işçileri kendi oturumlarındadır, süreç grubuna giden sinyal onlara ulaşmaz. SIGTERM'i ana süreç iletir.
	x.Cancel = func() error { return x.Process.Signal(syscall.SIGTERM) }
	x.WaitDelay = 10 * time.Second
	err = x.Run()
	return c.Bytes(), h.Bytes(), err
}

// degisen planın bir görevidir: yalnız adı, değişen öğeleri ve metin farkı. Başka alan (dosya zamanı, geçici yol, birim
// durumu) kendiliğinden değişir ve aynı durumda başka plan çıkarırdı.
type degisen struct {
	Gorev string  `json:"gorev"`
	Sonuc []sonuc `json:"sonuc"`
}

type sonuc struct {
	Oge  any     `json:"oge"`
	Fark []metin `json:"fark"`
}

type metin struct {
	Once  any `json:"before"`
	Sonra any `json:"after"`
}

type gorevSonucu struct {
	Degisti  bool            `json:"changed"`
	Dustu    bool            `json:"failed"`
	Ulasmadi bool            `json:"unreachable"`
	Ileti    any             `json:"msg"`
	Oge      any             `json:"item"`
	Fark     json.RawMessage `json:"diff"`
	Sonuclar []gorevSonucu   `json:"results"`
}

// degisenler ansible.posix.json çıktısından değişen görevleri çıkarır. Düşen görev, eksik ya da özetiyle uyuşmayan çıktı
// hatadır: o ana kadarki farklar plan sayılmaz.
func degisenler(cikti []byte) ([]degisen, error) {
	var c struct {
		Oyunlar []struct {
			Gorevler []struct {
				Gorev struct {
					Ad string `json:"name"`
				} `json:"task"`
				Konaklar map[string]gorevSonucu `json:"hosts"`
			} `json:"tasks"`
		} `json:"plays"`
		Ozet map[string]struct {
			Degisen    int `json:"changed"`
			Dusen      int `json:"failures"`
			Ulasmayan  int `json:"unreachable"`
			Tamam      int `json:"ok"`
			Yoksayilan int `json:"ignored"`
			Kurtarilan int `json:"rescued"`
		} `json:"stats"`
	}
	if err := json.Unmarshal(cikti, &c); err != nil {
		return nil, errors.New("Ansible çıktısı çözülemedi")
	}
	var l []degisen
	for _, o := range c.Oyunlar {
		for _, g := range o.Gorevler {
			s := g.Konaklar[konak]
			if s.Dustu || s.Ulasmadi {
				return nil, fmt.Errorf("görev düştü: %s: %s", g.Gorev.Ad, ilkIleti(s))
			}
			if !s.Degisti {
				continue
			}
			d := degisen{Gorev: g.Gorev.Ad}
			sonuclar := s.Sonuclar
			if sonuclar == nil {
				sonuclar = []gorevSonucu{s}
			}
			for _, x := range sonuclar {
				if !x.Degisti {
					continue
				}
				f, err := farklar(x.Fark)
				if err != nil {
					return nil, fmt.Errorf("görevin farkı çözülemedi: %s", g.Gorev.Ad)
				}
				d.Sonuc = append(d.Sonuc, sonuc{x.Oge, f})
			}
			l = append(l, d)
		}
	}
	oz := c.Ozet[konak]
	if len(c.Ozet) != 1 || oz.Tamam == 0 || oz.Dusen+oz.Ulasmayan+oz.Yoksayilan+oz.Kurtarilan > 0 || oz.Degisen != len(l) {
		return nil, errors.New("Ansible çıktısı kendi özetiyle uyuşmuyor")
	}
	return l, nil
}

// farklar diff alanını okur; modüle göre tek nesne ya da liste olur.
func farklar(ham json.RawMessage) ([]metin, error) {
	if len(ham) == 0 {
		return nil, nil
	}
	if ham[0] != '[' {
		ham = append(append([]byte{'['}, ham...), ']')
	}
	var l []metin
	return l, json.Unmarshal(ham, &l)
}

func ilkIleti(s gorevSonucu) string {
	for _, x := range s.Sonuclar {
		if x.Dustu {
			return ilkIleti(x)
		}
	}
	return fmt.Sprintf("%.500v", s.Ileti)
}
