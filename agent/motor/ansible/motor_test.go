package ansible

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

const depo = "../../.."

func TestAracOzeti(t *testing.T) {
	h := sha256.New()
	for _, ad := range []string{"gereksinimler.txt", "koleksiyonlar.liste"} {
		b, err := os.ReadFile(filepath.Join(depo, Dizin, ad))
		if err != nil {
			t.Fatal(err)
		}
		h.Write(b)
	}
	if s := hex.EncodeToString(h.Sum(nil)); s != aracOzeti {
		t.Errorf("kilit dosyaları değişti: aracOzeti %s olmalı", s)
	}
}

type kosum struct {
	cikti string
	hata  error
	dizin string
	komut []string
}

func kur(t *testing.T, k *kosum) *Motor {
	d := t.TempDir()
	m := &Motor{Kurulum: d, DepoDisi: filepath.Join(d, "depo-disi.yml"), Gunluk: t.Logf,
		MainBasi: func(context.Context) (string, error) { return "abc", nil },
		kos: func(_ context.Context, dizin string, komut []string) ([]byte, []byte, error) {
			k.dizin, k.komut = dizin, komut
			return []byte(k.cikti), nil, k.hata
		}}
	yaz(t, filepath.Join(d, "surum"), aracOzeti+"\n")
	yaz(t, m.DepoDisi, "a: 1\n")
	return m
}

func yaz(t *testing.T, yol, icerik string) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(yol), 0o700), os.WriteFile(yol, []byte(icerik), 0o600)); err != nil {
		t.Fatal(err)
	}
}

var girdi = motor.Girdi{Commit: "abc", Dizin: depo}

// cikti ansible.posix.json biçiminde bir oyundur; gerçek çıktı ci/ansible-kap.sh'de okunur.
func cikti(degisen, dusen int, gorevler ...string) string {
	return fmt.Sprintf(`{"custom_stats":{},"global_custom_stats":{},"plays":[{"play":{"name":"Sunucu ayarları"},"tasks":[%s]}],
		"stats":{"sunucu":{"changed":%d,"failures":%d,"ignored":0,"ok":9,"rescued":0,"skipped":1,"unreachable":0}}}`,
		strings.Join(gorevler, ","), degisen, dusen)
}

func gorev(ad, sonuc string) string {
	return fmt.Sprintf(`{"task":{"name":%q,"id":"rastgele"},"hosts":{"sunucu":%s}}`, ad, sonuc)
}

var (
	ayni     = gorev("Aynı", `{"changed":false,"msg":"tamam"}`)
	dosya    = gorev("CORS dosyası", `{"changed":true,"diff":[{"before":"eski","after":"yeni","after_header":"/gecici/a1"},{"before":"","after":""}]}`)
	dongu    = gorev("Servis dosyaları", `{"changed":true,"msg":"All items completed","results":[{"changed":true,"item":{"ad":"x"},"diff":{"before":"1","after":"2"}},{"changed":false,"item":{"ad":"y"}},{"skipped":true}]}`)
	gizli    = gorev("Köken kilidi dosyası", `{"changed":true,"censored":"the output has been hidden"}`)
	dustu    = gorev("Betik", `{"changed":false,"failed":true,"results":[{"changed":false,"msg":"iyi"},{"failed":true,"msg":"betik yok"}]}`)
	ulasmadi = gorev("Betik", `{"changed":false,"unreachable":true,"msg":"bağlantı yok"}`)
)

func TestDrift(t *testing.T) {
	k := &kosum{cikti: cikti(3, 0, ayni, dosya, dongu, gizli)}
	m := kur(t, k)
	p, err := m.Drift(t.Context(), girdi)
	if err != nil || p.Bos || p.Motor != "ansible" {
		t.Fatalf("%+v %v", p, err)
	}
	var l []string
	for _, s := range p.Satirlar {
		l = append(l, s.Metin())
		if strings.Contains(s.Metin(), "eski") || s.Ileti == rapor.GizliIleti {
			t.Errorf("satır %q", s.Metin())
		}
	}
	if len(l) != 3 || !strings.Contains(l[1], "Servis dosyaları: 1 fark") {
		t.Errorf("satırlar %q", l)
	}
	if h := string(p.Ham); !strings.Contains(h, `"before":"eski"`) || strings.Contains(h, "gecici") || strings.Contains(h, "rastgele") {
		t.Errorf("ham plan %s", h)
	}
	// Sözleşmenin komutu (ansible/README.md); ci/ansible-kap.sh aynısını koşar.
	ev := strings.TrimPrefix(k.komut[4], "HOME=")
	if _, err := os.Stat(ev); !filepath.IsAbs(ev) || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("geçici dizin %q kaldı: %v", ev, err)
	}
	bek := []string{"env", "-i", "PATH=/usr/bin:/bin", "LC_ALL=C.UTF-8", "HOME=" + ev, "ANSIBLE_HOME=" + ev,
		"ANSIBLE_REMOTE_TMP=" + ev + "/tmp",
		"ANSIBLE_COLLECTIONS_PATH=" + m.Kurulum + "/koleksiyonlar", m.Kurulum + "/venv/bin/ansible-playbook", "--check", "--diff", "sunucu.yml"}
	if k.dizin != filepath.Join(depo, "ansible") || !slices.Equal(k.komut, bek) {
		t.Errorf("%s: %q", k.dizin, k.komut)
	}

	// Aynı durum aynı özeti verir; metin de, çıktının göstermediği depo dışı değer de özeti değiştirir.
	yeniden := func() string {
		p, err := m.Drift(t.Context(), girdi)
		if err != nil {
			t.Fatal(err)
		}
		return p.Ozet()
	}
	if yeniden() != p.Ozet() {
		t.Error("aynı durumda iki özet farklı")
	}
	yaz(t, m.DepoDisi, "a: 2\n")
	disi := yeniden()
	k.cikti = strings.Replace(k.cikti, "yeni", "yepyeni", 1)
	if disi == p.Ozet() || yeniden() == disi {
		t.Error("değişen durumda özet aynı kaldı")
	}

	k.cikti = cikti(0, 0, ayni)
	if p, err := m.Drift(t.Context(), girdi); err != nil || !p.Bos || len(p.Satirlar) != 0 {
		t.Errorf("fark yokken %+v %v", p, err)
	}
}

// Ölçülemeyen durum "fark yok" sayılmaz.
func TestPlanYok(t *testing.T) {
	for ad, o := range map[string]struct {
		cikti string
		hata  error
	}{
		"çıkış kodu":          {cikti(1, 0, dosya), errors.New("exit status 2")},
		"düşen görev":         {cikti(1, 0, dosya, dustu), nil},
		"ulaşılamayan":        {cikti(0, 0, ulasmadi), nil},
		"özette düşen":        {cikti(0, 1, ayni), nil},
		"yok sayılan hata":    {strings.Replace(cikti(0, 0, ayni), `"ignored":0`, `"ignored":1`, 1), nil},
		"kurtarılan hata":     {strings.Replace(cikti(0, 0, ayni), `"rescued":0`, `"rescued":1`, 1), nil},
		"eksik görev":         {cikti(2, 0, dosya), nil},
		"fazla görev":         {cikti(0, 0, dosya), nil},
		"boş çıktı":           {"", nil},
		"özetsiz":             {`{"plays":[],"stats":{}}`, nil},
		"hiç görev koşmamış":  {`{"plays":[],"stats":{"sunucu":{"ok":0}}}`, nil},
		"çözülemeyen fark":    {cikti(1, 0, gorev("Fark", `{"changed":true,"diff":"metin"}`)), nil},
		"başka konak da var":  {strings.Replace(cikti(0, 0, ayni), `"stats":{`, `"stats":{"baska":{"ok":1},`, 1), nil},
		"çıktının ardı artık": {cikti(0, 0, ayni) + "x", nil},
	} {
		if p, err := kur(t, &kosum{cikti: o.cikti, hata: o.hata}).Drift(t.Context(), girdi); err == nil {
			t.Errorf("%s: %+v", ad, p)
		}
	}
	_, err := kur(t, &kosum{cikti: cikti(0, 1, dustu)}).Drift(t.Context(), girdi)
	if err == nil || !strings.Contains(err.Error(), "Betik: betik yok") {
		t.Errorf("düşen görevin iletisi yok: %v", err)
	}
}

// Ön koşul tutmazsa Ansible hiç koşmaz.
func TestOnKosul(t *testing.T) {
	for ad, boz := range map[string]func(*Motor, *motor.Girdi){
		"main başka commit'te": func(m *Motor, _ *motor.Girdi) {
			m.MainBasi = func(context.Context) (string, error) { return "abd", nil }
		},
		"main okunamadı": func(m *Motor, _ *motor.Girdi) {
			m.MainBasi = func(context.Context) (string, error) { return "abc", errors.New("GitHub yok") }
		},
		"commit boş": func(m *Motor, g *motor.Girdi) {
			g.Commit, m.MainBasi = "", func(context.Context) (string, error) { return "", nil }
		},
		"denetim bulgusu": func(_ *Motor, g *motor.Girdi) {
			g.Dizin = t.TempDir()
			yaz(t, filepath.Join(g.Dizin, Dizin, "eklenti.py"), "x")
		},
		"ansible dizini yok":  func(_ *Motor, g *motor.Girdi) { g.Dizin = t.TempDir() },
		"kurulu değil":        func(m *Motor, _ *motor.Girdi) { os.Remove(filepath.Join(m.Kurulum, "surum")) },
		"başka sürüm kurulu":  func(m *Motor, _ *motor.Girdi) { yaz(t, filepath.Join(m.Kurulum, "surum"), "baska\n") },
		"depo dışı dosya yok": func(m *Motor, _ *motor.Girdi) { os.Remove(m.DepoDisi) },
	} {
		k := &kosum{cikti: cikti(0, 0, ayni)}
		m, g := kur(t, k), girdi
		boz(m, &g)
		if p, err := m.Drift(t.Context(), g); err == nil || k.komut != nil {
			t.Errorf("%s: %+v, koşan komut %q", ad, p, k.komut)
		}
	}
}

// Ortam temizdir; süre dolunca işçiler de durur.
func TestCalistir(t *testing.T) {
	t.Setenv("SIR", "sızdı")
	d := t.TempDir()
	c, h, err := calistir(t.Context(), d, []string{"env", "-i", "PATH=/usr/bin:/bin", "sh", "-c", `echo "$SIR|$(pwd -P)"; echo hata >&2; exit 3`})
	gercek, _ := filepath.EvalSymlinks(d)
	if err == nil || string(c) != "|"+gercek+"\n" || string(h) != "hata\n" {
		t.Errorf("%q %q %v", c, h, err)
	}
	// Ansible'ın işçisi gibi: çocuk kendi oturumundadır, sinyali ona ana süreç iletir.
	ctx, iptal := context.WithCancel(t.Context())
	defer iptal()
	const ana = `perl -MPOSIX -e 'setsid() > 0 or die; open F, ">", "no.yeni"; print F $$; close F; rename "no.yeni", "no"; exec "sleep", "60"' &
		trap "kill $!" TERM; wait; wait`
	bitti := make(chan error, 1)
	go func() {
		_, _, err := calistir(ctx, d, []string{"env", "-i", "PATH=/usr/bin:/bin", "sh", "-c", ana})
		bitti <- err
	}()
	var no []byte
	for son := time.Now().Add(30 * time.Second); no == nil; time.Sleep(10 * time.Millisecond) {
		if no, _ = os.ReadFile(filepath.Join(d, "no")); time.Now().After(son) {
			t.Fatal("işçi açılmadı")
		}
	}
	isci, err := strconv.Atoi(string(no))
	if err != nil {
		t.Fatal(err)
	}
	iptal()
	if <-bitti == nil {
		t.Error("yarıda kesilen koşu hatasız döndü")
	}
	for son := time.Now().Add(5 * time.Second); syscall.Kill(isci, 0) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(son) {
			_ = syscall.Kill(isci, syscall.SIGKILL)
			t.Fatal("süre doldu, işçi yaşıyor")
		}
	}
}

// ci/ansible-kap.sh bu denemeyi Ansible'ın kurulu olduğu kapta koşar: motor gerçek oyunun planını okuyabilmeli.
func TestKap(t *testing.T) {
	kok := os.Getenv("ANSIBLE_KAP_DEPO")
	if kok == "" {
		t.Skip("yalnız ci/ansible-kap.sh'de koşar")
	}
	m := &Motor{Kurulum: VarsayilanKurulum, DepoDisi: DepoDisi, Gunluk: func(string, ...any) {},
		MainBasi: func(context.Context) (string, error) { return "abc", nil }}
	bas := time.Now()
	p, err := m.Drift(t.Context(), motor.Girdi{Commit: "abc", Dizin: kok})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range p.Satirlar {
		t.Log(s.Metin())
	}
	t.Logf("%d fark, %s", len(p.Satirlar), time.Since(bas).Round(time.Second))
	if bek := os.Getenv("ANSIBLE_KAP_FARK"); fmt.Sprint(len(p.Satirlar)) != bek || p.Bos != (bek == "0") {
		t.Errorf("%d fark, beklenen %s", len(p.Satirlar), bek)
	}
}
