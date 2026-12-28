package rabbitmq

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

// Motor bir ortamın RabbitMQ'sunun motorudur. Yalnız ekler ve genişletir; tanımla canlı arasında başka bir fark varsa
// planı "durdu" olur ve hiçbir şey yazmaz.
type Motor struct {
	Ortam string
	// Durum iki ortamın motorunun ortak dizinidir (0700): sandbox'a uygulanan commit'in kaydı ve yazmadan önceki tanımlar.
	Durum string
	// YonetimDosyasi broker'ın yönetim kullanıcılarının adlarını taşıyan, yalnız sunucuda duran dosyadır. Yoksa o
	// kullanıcılar tanınmaz ve motor durur.
	YonetimDosyasi string
	// Yaz kapalıyken (sıfır değeri) Uygula hiçbir şey yazmaz ve hata döner.
	Yaz bool
	// Kapi ilk yazımdan hemen önce çağrılır: rotasyon, yedek ya da bir sihirbaz çalışıyorsa hata döner. Verilmezse yazılmaz.
	Kapi func(ctx context.Context) error
	// Komut docker'ı koşar (nil: gerçek).
	Komut Komut
	// Gunluk tam günlüğe yazar (yalnız sunucuda, 0600).
	Gunluk func(format string, a ...any)
	Saat   func() time.Time

	mu   sync.Mutex
	uyku func(time.Duration) // beklemenin yerine geçer (test)
}

var _ motor.Motor = (*Motor)(nil)

// Yeni ortamın kapalı (yalnız planlayan) motorudur.
func Yeni(ortam string) *Motor { return &Motor{Ortam: ortam} }

const (
	geriOkuma  = 15 // içe alma arka planda sürer; sonuç en çok bu kadar kez okunur
	enCokSatir = 40 // herkese açık özette durma nedenlerinin ve silme olmayan değişikliklerin ayrı ayrı sınırı
	enCokYedek = 20
	// Broker quorum kuyruğun mesaj sayısını beş saniyede bir tazeler. Bağları silinen kuyruğa yeni mesaj gelmez; bu kadar
	// beklendikten sonraki sayı doğrudur.
	sayimSuresi    = 15 * time.Second
	sandboxKaydi   = "sandbox-uygulandi.json"
	yedekOnEki     = "onceki-"
	enBuyukYonetim = 4 << 10
)

// Ad motorun adıdır (rabbitmq-<ortam>).
func (m *Motor) Ad() string { return "rabbitmq-" + m.Ortam }

func (m *Motor) gunluk(format string, a ...any) {
	if m.Gunluk != nil {
		m.Gunluk("["+m.Ad()+"] "+format, a...)
	}
}

func (m *Motor) simdi() time.Time {
	if m.Saat != nil {
		return m.Saat()
	}
	return time.Now()
}

func (m *Motor) broker() broker {
	b := broker{ortam: m.Ortam, komut: m.Komut}
	if b.komut == nil {
		b.komut = kos
	}
	return b
}

// Planla istenen durumla canlıyı karşılaştırır; hiçbir şey yazmaz. Motorun yapmayacağı bir fark varsa plan durmuştur ve
// satırları nedenini söyler; broker'da bulunan adlar yalnız sunucu günlüğüne gider.
func (m *Motor) Planla(ctx context.Context, g motor.Girdi) (motor.Plan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, err := m.olc(ctx, g)
	if err != nil {
		return motor.Plan{}, err
	}
	if len(o.fark.nedenler) > 0 {
		m.gunluk("%v", o.fark.hata())
	}
	return m.plan(o.fark)
}

// Drift gece denetimidir; Planla ile aynıdır.
func (m *Motor) Drift(ctx context.Context, g motor.Girdi) (motor.Plan, error) {
	return m.Planla(ctx, g)
}

// Uygula onaylanmış planı uygular ve sonucu geri okuyarak doğrular.
//
// Production'dan önce aynı commit sandbox'a başarıyla uygulanmış olmalı. Yazım yalnız içe almadır (rabbitmqctl); broker
// yeniden başlamaz, bu da kabın kimliği ve başlangıç zamanıyla doğrulanır. Yarım kalan uygulama yeni bir planla sürer.
// Kuralı gereği yazmadan durursa motor.ErrDurdu döner.
func (m *Motor) Uygula(ctx context.Context, g motor.Girdi, onay motor.Plan) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.Yaz || m.Kapi == nil {
		return errors.New("RabbitMQ'ya yazma kapalı")
	}
	if !reCommit.MatchString(g.Commit) {
		return errors.New("commit geçersiz")
	}
	o, err := m.olc(ctx, g)
	if err != nil {
		return err
	}
	if err := o.fark.hata(); err != nil {
		return fmt.Errorf("%w: %w", motor.ErrDurdu, err)
	}
	kayit := uygulama{Commit: g.Commit, Tanim: o.ozet}
	if m.Ortam == Production {
		if err := m.sandboxUygulandi(kayit); err != nil {
			return fmt.Errorf("%w: %w", motor.ErrDurdu, err)
		}
	}
	p, err := m.plan(o.fark)
	if err != nil {
		return err
	}
	if p.Ozet() != onay.Ozet() {
		return errors.New("canlı durum onaydan sonra değişti; yeni plan ve onay gerekir")
	}
	if m.Ortam == Sandbox {
		// Yarım kalan bir sandbox uygulaması önceki başarının kaydına dayanmasın.
		if err := os.Remove(filepath.Join(m.Durum, sandboxKaydi)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("sandbox kaydı silinemedi: %w", err)
		}
	}
	if !p.Bos {
		if err := m.uygula(ctx, g, o); err != nil {
			return err
		}
	}
	if m.Ortam == Sandbox {
		b, err := json.Marshal(kayit)
		if err != nil {
			return err
		}
		return m.dosyaYaz(sandboxKaydi, b)
	}
	return nil
}

func (m *Motor) uygula(ctx context.Context, g motor.Girdi, o *olcum) error {
	if err := m.Kapi(ctx); err != nil {
		return err
	}
	if err := m.yedekle(o.canli); err != nil {
		return err
	}
	br, f := m.broker(), o.fark
	// Konu izinleri izinlerden önce: izin geldiği anda sınırı da yerinde olsun.
	for _, y := range []struct {
		ne  string
		bos bool
		yuk any
	}{
		{"topoloji", len(f.Topoloji.nesneler())+len(f.Topoloji.Baglar)+len(f.Topoloji.Policyler) == 0, f.Topoloji},
		{"konu izinleri", len(f.Konular) == 0, map[string]any{"topic_permissions": f.Konular}},
		{"izinler", len(f.Izinler) == 0, map[string]any{"permissions": f.Izinler}},
	} {
		if y.bos {
			continue
		}
		m.gunluk("içe alınıyor: %s", y.ne)
		if err := br.yaz(ctx, o.kap, y.yuk); err != nil {
			return fmt.Errorf("%s içe alınamadı: %w", y.ne, err)
		}
	}
	for _, b := range f.Silinecek.Baglar {
		m.gunluk("bağ siliniyor: %s", bagAdi(b))
		if err := br.bagSil(ctx, o.kap, b); err != nil {
			return fmt.Errorf("bağ silinemedi: %w", err)
		}
	}
	if sil := f.Silinecek.Kuyruklar; len(sil) > 0 {
		if err := m.uyu(ctx, sayimSuresi); err != nil {
			return err
		}
		// Hepsi birlikte sayılır: bir servisin ana, bekleme ve ölü mektup kuyruklarından biri doluyken öteki silinmesin.
		dolu, err := br.dolu(ctx, o.kap, o.tanim.Vhost, sil)
		if err != nil {
			return err
		}
		if len(dolu) > 0 {
			return errors.New("kuyruklar silinmedi; mesajı, tüketicisi olan ya da ölçülemeyen: " + strings.Join(dolu, ", "))
		}
	}
	for _, ad := range f.Silinecek.Kuyruklar {
		m.gunluk("kuyruk siliniyor: %s", ad)
		if err := br.kuyrukSil(ctx, o.kap, o.tanim.Vhost, ad); err != nil {
			return fmt.Errorf("kuyruk silinemedi: %w", err)
		}
	}
	return m.dogrula(ctx, g, o.kap)
}

// dogrula canlı istenen duruma gelene dek okur, sonra broker'ın aynı kap olduğuna bakar.
func (m *Motor) dogrula(ctx context.Context, g motor.Girdi, once kap) error {
	var son error
	for range geriOkuma {
		if err := m.uyu(ctx, 2*time.Second); err != nil {
			return err
		}
		o, err := m.olc(ctx, g)
		if err != nil {
			son = err
			continue
		}
		if o.kap != once {
			return errors.New("uygulama sırasında broker yeniden başladı")
		}
		if son = o.fark.hata(); son != nil {
			continue
		}
		if o.fark.bos() {
			return nil
		}
		son = fmt.Errorf("%d değişiklik canlıda görünmüyor", len(o.fark.silmeler)+len(o.fark.satirlar))
	}
	return fmt.Errorf("yazıldı ama canlı durum tanımdaki gibi değil: %w", son)
}

func (m *Motor) uyu(ctx context.Context, sure time.Duration) error {
	if m.uyku != nil {
		m.uyku(sure)
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(sure):
		return nil
	}
}

// olcum istenen durumun ve canlının aynı andaki okumasıdır.
type olcum struct {
	tanim tanim
	ozet  string
	kap   kap
	canli canli
	fark  *fark
}

func (m *Motor) olc(ctx context.Context, g motor.Girdi) (*olcum, error) {
	o := &olcum{}
	var err error
	if o.tanim, err = oku(g.Dizin, m.Ortam); err != nil {
		return nil, err
	}
	if o.ozet, err = tanimOzeti(g.Dizin); err != nil {
		return nil, err
	}
	yonetim, err := m.yonetimKullanicilari()
	if err != nil {
		return nil, err
	}
	br := m.broker()
	if o.kap, err = br.kap(ctx); err != nil {
		return nil, err
	}
	if o.canli, err = br.oku(ctx, o.kap); err != nil {
		return nil, err
	}
	o.fark = karsilastir(o.tanim, o.canli, yonetim)
	if sil := o.fark.Silinecek.Kuyruklar; len(sil) > 0 {
		dolu, err := br.dolu(ctx, o.kap, o.tanim.Vhost, sil)
		if err != nil {
			return nil, err
		}
		for _, ad := range dolu {
			o.fark.dur("silinecek kuyruk boş değil ya da ölçülemiyor: "+bol(ad), "")
		}
	}
	return o, nil
}

// plan farkı plana çevirir. Satırların sırası: durma nedenleri, silmeler (hepsi), bekleyen girişler, öteki değişiklikler.
func (m *Motor) plan(f *fark) (motor.Plan, error) {
	ham, err := f.ham(m.Ortam)
	if err != nil {
		return motor.Plan{}, err
	}
	p := motor.Plan{Motor: m.Ad(), Ham: ham, Durdu: len(f.nedenler) > 0}
	p.Bos = !p.Durdu && f.bos()
	var nedenler, digerleri []rapor.Satir
	for _, n := range f.nedenler {
		nedenler = append(nedenler, m.satir(rapor.Kaldi, n.Acik))
	}
	if p.Durdu {
		p.Satirlar = append(p.Satirlar, m.satir(rapor.Kaldi, "motor durdu; aşağıdakilerin hiçbiri uygulanmaz"))
	}
	p.Satirlar = append(p.Satirlar, m.kirp(nedenler)...)
	for _, s := range f.silmeler {
		p.Satirlar = append(p.Satirlar, m.satir(rapor.Bilgi, s))
	}
	for _, s := range f.bekleyen {
		p.Satirlar = append(p.Satirlar, m.satir(rapor.Bekle, s))
	}
	for _, s := range f.satirlar {
		digerleri = append(digerleri, m.satir(rapor.Bilgi, s))
	}
	if p.Bos {
		digerleri = append(digerleri, m.satir(rapor.Gecti, "değişiklik yok"))
	}
	p.Satirlar = append(p.Satirlar, m.kirp(digerleri)...)
	return p, nil
}

func (m *Motor) satir(s rapor.Sonuc, ileti string) rapor.Satir {
	return rapor.Yeni("plan", m.Ad(), s, ileti)
}

// kirp uzun listeyi sınırda keser ve kaç satırın kaldığını yazar.
func (m *Motor) kirp(l []rapor.Satir) []rapor.Satir {
	if n := len(l) - enCokSatir; n > 0 {
		return append(l[:enCokSatir:enCokSatir], m.satir(rapor.Bilgi, fmt.Sprintf("%d satır daha; tamamı sunucudaki planda", n)))
	}
	return l
}

// yonetimKullanicilari yalnız sunucuda yazılı adlardır; depo herkese açık olduğu için tanımlarda durmazlar.
func (m *Motor) yonetimKullanicilari() ([]string, error) {
	if m.YonetimDosyasi == "" {
		return nil, nil
	}
	fi, err := os.Lstat(m.YonetimDosyasi)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o022 != 0 || fi.Size() > enBuyukYonetim {
		return nil, errors.New("yönetim kullanıcıları dosyasını başkası yazabiliyor ya da dosya düz değil")
	}
	var d struct {
		Kullanicilar []string `json:"yonetim_kullanicilari"`
	}
	if err := dosyaOku(m.YonetimDosyasi, &d); err != nil {
		return nil, err
	}
	return d.Kullanicilar, nil
}

// uygulama hangi commit'in hangi tanımlarla uygulandığının kaydıdır.
type uygulama struct {
	Commit string `json:"commit"`
	Tanim  string `json:"tanim"`
}

var reCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

func (m *Motor) sandboxUygulandi(istenen uygulama) error {
	var u uygulama
	if err := dosyaOku(filepath.Join(m.Durum, sandboxKaydi), &u); err != nil || u != istenen {
		return errors.New("bu commit sandbox'a başarıyla uygulanmadı; production'a yazılmaz")
	}
	return nil
}

// tanimOzeti iki tanım dosyasının içeriğinin özetidir.
func tanimOzeti(depo string) (string, error) {
	h := sha256.New()
	for _, ad := range []string{"topology.json", "users.json"} {
		b, err := os.ReadFile(filepath.Join(depo, Dizin, ad))
		if err != nil {
			return "", fmt.Errorf("%s okunamadı", ad)
		}
		fmt.Fprintf(h, "%s %d\n", ad, len(b))
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// yedekle yazmadan önceki tanımları saklar (parola özeti taşımaz); en yeni enCokYedek tanesi kalır.
func (m *Motor) yedekle(c canli) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	onEk := yedekOnEki + m.Ortam + "-"
	if err := m.dosyaYaz(onEk+m.simdi().UTC().Format("20060102T150405.000")+".json", b); err != nil {
		return err
	}
	l, err := filepath.Glob(filepath.Join(m.Durum, onEk+"*.json"))
	if err != nil {
		return err
	}
	slices.Sort(l)
	for _, eski := range l[:max(0, len(l)-enCokYedek)] {
		if err := os.Remove(eski); err != nil {
			return err
		}
	}
	return nil
}

func (m *Motor) dosyaYaz(ad string, b []byte) error {
	if m.Durum == "" {
		return errors.New("motorun durum dizini yok")
	}
	if err := os.MkdirAll(m.Durum, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(m.Durum, ".yeni-") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(m.Durum, ad))
}
