// Package tofu, platform ayarlarını OpenTofu ile uygulayan ayar motorudur (Dokploy ve Cloudflare için). Her kök modül
// (sabitler.Kokler) ayrı bir motordur: kendi state'i ve kendi şifreleme anahtarı vardır.
//
// Sözleşme (motor paketi): Planla hiçbir şey yazmaz ve aynı canlı durum + aynı yapılandırma için aynı baytları verir;
// Uygula yalnız onaydan sonra, hemen önce yeniden hesaplanmış ve onaylananla aynı çıkmış planı uygular; uygulamadan
// sonra plan boş olmalı.
//
// Güvenlik:
//   - Yapılandırma önce denetlenir (denetim paketi): dosya okuyan işlevler, dış komut, başka adrese istek, başka
//     state ya da şifrelemesiz yazım yok; sağlayıcılar yalnız ajanın sabitlediği sürüm ve özetle.
//   - State ve plan dosyası OpenTofu'nun istemci tarafı şifrelemesiyle yazılır (AES-GCM). Anahtar OpenBao transit
//     motorunda durur ve hiç dışarı çıkmaz; her yazımda yeni bir veri anahtarı üretilir. Şifreleme ayarını ajan verir,
//     depodaki yapılandırma yalnız "zorunlu" der; ayar gelmezse OpenTofu şifresiz yazmayı reddeder.
//   - OpenTofu ve sağlayıcı gerçek kimlikleri görmez: OpenBao token'ı ve Dokploy anahtarı ajanın yerel vekilinde
//     kalır (vekil.go). Planda Dokploy'a yalnız okuma geçer.
//   - State sunucuda yalnız root'un okuyabildiği dizinde; her başarılı uygulamadan sonra şifreli kopyası yedek
//     kovasına gider (yedek.go).
package tofu

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/arac"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/denetim"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/sabitler"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

// Motor bir OpenTofu kök modülünün motorudur.
type Motor struct {
	Kok sabitler.Kok
	// Kurucu OpenTofu'yu ve sağlayıcıları kurar (ilk kullanımda; özet doğrulamalı).
	Kurucu *arac.Kurucu
	// State kökün state dizini (0700). State dosyası, saklanan planlar ve uygulanan planların kopyaları burada.
	State string
	// Calisma koşu başına açılan çalışma dizinlerinin kökü (0700).
	Calisma string
	// BaoAdresi ve BaoGiris: OpenBao (transit anahtar sağlayıcısı) için ajanın kimliği.
	BaoAdresi string
	BaoGiris  BaoGirisi
	// DokployAdresi ve Dokploy: Dokploy API'si (kök Dokploy kimliği istiyorsa).
	DokployAdresi string
	Dokploy       DokployAnahtari
	// YerelDegiskenler public depoya yazılmayan değerlerin dosyası (ör. /etc/skylab-infra/yerel.tfvars); yoksa
	// kullanılmaz.
	YerelDegiskenler string
	// Yedek başarılı uygulamadan sonra şifreli state'in kopyasını yedek kovasına koyar (nil: kapalı).
	Yedek Yedekleyici
	// Calistirici OpenTofu'yu koşar (nil: Dogrudan).
	Calistirici Calistirici
	// Gunluk tam günlüğe yazar (yalnız sunucuda, 0600).
	Gunluk func(format string, a ...any)
	Saat   func() time.Time

	mu         sync.Mutex
	araclar    *arac.Araclar
	temizlendi bool
	// yedekBakildi YedekTazele'nin state'e son baktığı andır.
	yedekBakildi time.Time
	yedekDustu   int // art arda
}

var _ motor.Motor = (*Motor)(nil)

// ErrYazmaKapali Uygula'nın, yazma uçları kapalı kökte içe aktarmadan başka değişiklik taşıyan planda hiçbir şey yazmadan
// durduğunu söyler.
var ErrYazmaKapali = fmt.Errorf("%w: kökün yazma uçları kapalı: yalnız içe aktarma uygulanır, planda başka değişiklik var", motor.ErrDurdu)

// Ad motorun adıdır (tofu-<kök>).
func (m *Motor) Ad() string { return m.Kok.Motor() }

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

func (m *Motor) calistirici() Calistirici {
	if m.Calistirici != nil {
		return m.Calistirici
	}
	return Dogrudan{}
}

// Dizin düzeni. State (yalnız root, 0700) ajanın kendi verisidir ve yalıtımlı birime hiç verilmez: onaya sunulan ve
// uygulanan planların kopyaları, hata dökümleri, son yedek işareti. OpenTofu'nun kendi state'i bunun altındaki "tofu"
// dizinindedir; yalnız bu dizin (ve koşunun çalışma dizini) yalıtımlı kullanıcıya verilir. Ajan o dizinlerden okurken
// bağlantı izlemez ve yalnız düz dosya kabul eder (guvenliOku); oraya hiçbir şey yazmaz.
func (m *Motor) tofuDizini() string { return filepath.Join(m.State, "tofu") }
func (m *Motor) statePath() string  { return filepath.Join(m.tofuDizini(), "terraform.tfstate") }

// enBuyukDosya: ajanın yalıtımlı dizinlerden okuduğu bir state ya da plan dosyasının üst sınırı.
const enBuyukDosya = 64 << 20

// guvenliOku yalıtımlı kullanıcının yazabildiği bir dizindeki dosyayı okur: sembolik bağlantı izlenmez, yalnız düz
// dosya (FIFO ya da aygıt açılmaz, beklenmez), boyut sınırlı.
func guvenliOku(yol string) ([]byte, error) {
	f, err := os.OpenFile(yol, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > enBuyukDosya {
		return nil, errors.New("düz dosya değil ya da sınırı aşıyor")
	}
	b, err := io.ReadAll(io.LimitReader(f, enBuyukDosya+1))
	if err != nil {
		return nil, err
	}
	if len(b) > enBuyukDosya {
		return nil, errors.New("dosya sınırı aşıyor")
	}
	return b, nil
}

// Planla istenen durumla canlıyı karşılaştırır; hiçbir şey yazmaz (Dokploy'a yalnız izinli okumalar geçer). Onaya
// sunulan şifreli plan dosyası ajanın dizininde kayıt olarak saklanır.
func (m *Motor) Planla(ctx context.Context, g motor.Girdi) (motor.Plan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, plan, err := m.planla(ctx, g)
	if err != nil {
		return motor.Plan{}, err
	}
	if err := m.planSakla(plan, p.Ozet()); err != nil {
		return motor.Plan{}, err
	}
	m.yedekTazele(ctx)
	return p, nil
}

// Drift gece denetimidir: Planla ile aynı, plan saklanmaz.
func (m *Motor) Drift(ctx context.Context, g motor.Girdi) (motor.Plan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, _, err := m.planla(ctx, g)
	return p, err
}

// planla planı hesaplar; şifreli plan dosyasının baytlarını döner (çalışma dizini silinmiş olur).
func (m *Motor) planla(ctx context.Context, g motor.Girdi) (motor.Plan, []byte, error) {
	k, err := m.hazirla(ctx, g, true, nil)
	if err != nil {
		return motor.Plan{}, nil, err
	}
	defer k.bitir()
	planDosyasi := filepath.Join(k.calisma, "plan.tfplan")
	arglar := []string{"plan", "-input=false", "-no-color", "-lock-timeout=120s", "-detailed-exitcode", "-out=" + planDosyasi}
	arglar = append(arglar, k.degiskenler...)
	s, err := k.kos(ctx, arglar...)
	if err != nil {
		return motor.Plan{}, nil, err
	}
	if s.Kod != 0 && s.Kod != 2 {
		m.gunluk("plan çıkış %d: %s", s.Kod, kisalt(s.Hata))
		return motor.Plan{}, nil, fmt.Errorf("tofu plan çıkış kodu %d", s.Kod)
	}
	// Plan dosyası plan biriminden hemen sonra okunur: show sağlayıcıyı yeniden başlatır, arada dosyayı değiştirebilirdi.
	plan, err := guvenliOku(planDosyasi)
	if err != nil {
		return motor.Plan{}, nil, fmt.Errorf("plan dosyası okunamadı: %w", err)
	}
	g2, err := k.kos(ctx, "show", "-json", "-no-color", planDosyasi)
	if err != nil || g2.Kod != 0 {
		if err == nil {
			m.gunluk("show çıkış %d: %s", g2.Kod, kisalt(g2.Hata))
			err = fmt.Errorf("tofu show çıkış kodu %d", g2.Kod)
		}
		return motor.Plan{}, nil, err
	}
	ham, degisenler, err := normallestir(g2.Cikti)
	clear(g2.Cikti)
	if err != nil {
		return motor.Plan{}, nil, err
	}
	bos := s.Kod == 0
	if bos != (len(degisenler) == 0) {
		// -detailed-exitcode yalnız çıktı değişikliğinde de 2 döner; kaynak değişikliği yoksa bile plan boş değildir.
		m.gunluk("plan çıkış %d, değişen kaynak %d", s.Kod, len(degisenler))
	}
	p := motor.Plan{Motor: m.Ad(), Ham: ham, Bos: bos}
	if bos {
		p.Satirlar = []rapor.Satir{rapor.Yeni("plan", m.Ad(), rapor.Gecti, "değişiklik yok")}
	} else {
		p.Satirlar = append(planSatirlari(m.Ad(), degisenler),
			rapor.Yeni("plan", m.Ad(), rapor.Bilgi, fmt.Sprintf("%d kaynak değişecek", len(degisenler))))
	}
	return p, plan, nil
}

// Uygula onaylanmış planı uygular. Kendi içinde planı yeniden hesaplar ve özetini onaylananınkiyle (p) karşılaştırır:
// değerleri dahil aynı değilse hiçbir şey uygulamaz (canlı arada değişti, yeni onay gerekir). Aynıysa o taze, şifreli
// planı uygular (OpenTofu, plandan sonra state değiştiyse planı reddeder). Uygulamadan önce planın kopyası (yenilenmiş
// canlı değerleri şifreli taşır) ajanın dizininde saklanır. Uygulamadan sonra yeniden plan alınır ve boş olmalıdır.
func (m *Motor) Uygula(ctx context.Context, g motor.Girdi, p motor.Plan) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.Motor != m.Ad() {
		return errors.New("plan bu motorun değil")
	}
	ozet := p.Ozet()
	taze, plan, err := m.planla(ctx, g)
	if err != nil {
		return err
	}
	if taze.Ozet() != ozet {
		return errors.New("plan onaylanandan farklı; canlı arada değişti, yeni onay gerekir")
	}
	if len(m.Kok.DokployYazma) == 0 {
		yazar, err := saglayiciyaYazar(taze.Ham)
		if err != nil {
			return err
		}
		if yazar {
			return ErrYazmaKapali
		}
	}
	if p.Bos {
		// Boş plan da uygulanır: state'i (ör. ilk koşuda) yazar ve sonraki planla döngüyü kapatır.
		m.gunluk("boş plan uygulanıyor (%s)", rapor.KisaOzet(ozet))
	}
	if err := m.ajanDosyasi("uygulanan", m.zaman()+"-"+rapor.KisaOzet(ozet)+".tfplan", plan); err != nil {
		return err
	}
	k, err := m.hazirla(ctx, g, false, map[string][]byte{"onaylanan.tfplan": plan})
	if err != nil {
		return err
	}
	defer k.bitir()
	s, err := k.kos(ctx, "apply", "-input=false", "-no-color", "-lock-timeout=120s", filepath.Join(k.calisma, "onaylanan.tfplan"))
	// Düşen uygulama da bir kısmını yazmış ve state'i değiştirmiş olabilir.
	m.yedekTazele(ctx)
	if err != nil {
		return err
	}
	if s.Kod != 0 {
		// Uygulama yarıda kalmışsa OpenTofu kurtarma için state'i (şifreli) standart hataya basabilir: tamamı saklanır.
		_ = m.ajanDosyasi("hatalar", m.zaman()+"-apply.log", s.Hata)
		m.gunluk("apply çıkış %d: %s", s.Kod, kisalt(s.Hata))
		return fmt.Errorf("tofu apply çıkış kodu %d", s.Kod)
	}
	k.bitir()
	// Geri okuma: uygulamadan sonra plan boş olmalı (yalnız okuma).
	k2, err := m.hazirla(ctx, g, true, nil)
	if err != nil {
		return err
	}
	defer k2.bitir()
	arglar := append([]string{"plan", "-input=false", "-no-color", "-lock-timeout=120s", "-detailed-exitcode"}, k2.degiskenler...)
	s2, err := k2.kos(ctx, arglar...)
	if err != nil {
		return err
	}
	switch s2.Kod {
	case 0:
		return nil
	case 2:
		return errors.New("uygulamadan sonra plan boş değil")
	}
	m.gunluk("uygulama sonrası plan çıkış %d: %s", s2.Kod, kisalt(s2.Hata))
	return fmt.Errorf("uygulama sonrası tofu plan çıkış kodu %d", s2.Kod)
}

func (m *Motor) zaman() string { return m.simdi().UTC().Format("20060102T150405Z") }

// ajanDosyasi ajanın kendi dizininde (yalnız root) bir dosya yazar.
func (m *Motor) ajanDosyasi(alt, ad string, b []byte) error {
	dz := filepath.Join(m.State, alt)
	if err := os.MkdirAll(dz, 0o700); err != nil {
		return err
	}
	if err := yazAtomik(filepath.Join(dz, ad), b); err != nil {
		return err
	}
	sakla(dz, enCokSaklanan)
	return nil
}

// enCokSaklanan: ajan dizinindeki her alt dizinde (planlar, uygulanan, hatalar) tutulan en çok dosya.
const enCokSaklanan = 50

// sakla dizindeki en eski düz dosyaları siler, en çok n tane bırakır.
func sakla(dz string, n int) {
	es, err := os.ReadDir(dz)
	if err != nil || len(es) <= n {
		return
	}
	type d struct {
		ad string
		t  time.Time
	}
	var l []d
	for _, e := range es {
		if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
			l = append(l, d{e.Name(), fi.ModTime()})
		}
	}
	slices.SortFunc(l, func(a, b d) int { return a.t.Compare(b.t) })
	if len(l) > n {
		for _, x := range l[:len(l)-n] {
			_ = os.Remove(filepath.Join(dz, x.ad))
		}
	}
}

// yerelDegiskenleriKopyala yerel değişken dosyasını (varsa) çalışma dizinine kopyalar: OpenTofu yalıtımlı birimde
// root olmayan kullanıcıyla koşar ve root'un dosyasını okuyamaz. Dönen bağımsız değişken plana eklenir.
func (m *Motor) yerelDegiskenleriKopyala(calisma string) ([]string, error) {
	if m.YerelDegiskenler == "" {
		return nil, nil
	}
	fi, err := os.Stat(m.YerelDegiskenler)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !fi.Mode().IsRegular() {
		return nil, errors.New("yerel değişken dosyası okunamadı")
	}
	b, err := os.ReadFile(m.YerelDegiskenler)
	if err != nil {
		return nil, err
	}
	hedef := filepath.Join(calisma, "yerel.tfvars")
	if err := yazAtomik(hedef, b); err != nil {
		return nil, err
	}
	return []string{"-var-file=" + hedef}, nil
}

// kosu bir OpenTofu koşusunun bağlamıdır: çalışma dizini, vekiller, ortam.
type kosu struct {
	m        *Motor
	tofu     string
	icerik   string
	kok      string
	calisma  string
	ortam    []string
	vekiller []*vekil
	// degiskenler plan çağrısına eklenen -var-file bağımsız değişkeni (yerel değişken dosyası varsa).
	degiskenler []string
}

func (k *kosu) kapat() {
	for _, v := range k.vekiller {
		v.Kapat()
	}
	k.vekiller = nil
}

// bitir vekilleri kapatır ve çalışma dizinini siler.
func (k *kosu) bitir() {
	k.kapat()
	if k.calisma != "" {
		_ = os.RemoveAll(k.calisma)
		k.calisma = ""
	}
}

func (k *kosu) kos(ctx context.Context, arglar ...string) (Sonuc, error) {
	return k.m.calistirici().Calistir(ctx, k.tofu, Is{Icerik: k.icerik, Kok: k.kok, Calisma: k.calisma, State: k.m.tofuDizini(),
		Arglar: arglar, Ortam: k.ortam, Yazar: len(arglar) > 0 && arglar[0] == "apply"})
}

// hazirla yapılandırmayı denetler, araçları kurar, çalışma dizinini ve vekilleri açar, OpenTofu'yu init eder. ekler
// çalışma dizinine OpenTofu başlamadan önce yazılır (dizin o an yalnız root'undur).
func (m *Motor) hazirla(ctx context.Context, g motor.Girdi, yalnizOkuma bool, ekler map[string][]byte) (*kosu, error) {
	if g.Dizin == "" {
		return nil, errors.New("onaylı commit'in içeriği yok")
	}
	bulgular, err := denetim.Denetle(g.Dizin)
	if err != nil {
		return nil, err
	}
	if len(bulgular) > 0 {
		for _, b := range bulgular {
			m.gunluk("denetim: %s", b)
		}
		return nil, fmt.Errorf("yapılandırma güvenlik kurallarına uymuyor (%d bulgu)", len(bulgular))
	}
	kok := filepath.Join(g.Dizin, filepath.FromSlash(m.Kok.Dizin))
	if fi, err := os.Stat(kok); err != nil || !fi.IsDir() {
		return nil, errors.New("kök dizini commit'te yok")
	}
	a, err := m.araclariKur(ctx)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(m.tofuDizini(), 0o700); err != nil {
		return nil, err
	}
	if !m.temizlendi {
		// Ajan bir koşunun ortasında öldüyse kalan çalışma dizinleri (yerel değişkenlerin kopyası olabilir) silinir.
		if es, err := os.ReadDir(m.Calisma); err == nil {
			for _, e := range es {
				if strings.HasPrefix(e.Name(), "is-") {
					_ = os.RemoveAll(filepath.Join(m.Calisma, e.Name()))
				}
			}
		}
		m.temizlendi = true
	}
	calisma, err := calismaDizini(m.Calisma)
	if err != nil {
		return nil, err
	}
	k := &kosu{m: m, tofu: a.Tofu, icerik: g.Dizin, kok: kok, calisma: calisma}
	tamam := false
	defer func() {
		if !tamam {
			k.bitir()
		}
	}()
	if k.degiskenler, err = m.yerelDegiskenleriKopyala(calisma); err != nil {
		return nil, err
	}
	for ad, b := range ekler {
		if err := yazAtomik(filepath.Join(calisma, ad), b); err != nil {
			return nil, err
		}
	}
	cli := filepath.Join(calisma, "tofu.tfrc")
	if err := os.WriteFile(cli, []byte(arac.CLIAyari(a.Ayna, tamAdresler())), 0o600); err != nil {
		return nil, err
	}
	bv, err := baoVekili(m.BaoAdresi, sabitler.TransitYolu, m.Kok.TransitAnahtari, m.BaoGiris, m.gunluk)
	if err != nil {
		return nil, err
	}
	k.vekiller = append(k.vekiller, bv)
	k.ortam = append(temelOrtam(calisma),
		"TF_CLI_CONFIG_FILE="+cli,
		"TF_ENCRYPTION="+SifrelemeAyari(m.Kok.TransitAnahtari),
		ortamSatiri("BAO_ADDR", bv.Adres),
		ortamSatiri("BAO_TOKEN", bv.Anahtar),
	)
	if slices.Contains(m.Kok.Kimlikler, sabitler.KimlikDokploy) {
		if m.Dokploy == nil || m.DokployAdresi == "" {
			return nil, errors.New("kök Dokploy kimliği istiyor ama ajanda Dokploy ayarı yok")
		}
		dv, err := dokployVekili(m.DokployAdresi, m.Dokploy, m.Kok.DokployOkuma, m.Kok.DokployYazma, yalnizOkuma, m.gunluk)
		if err != nil {
			return nil, err
		}
		k.vekiller = append(k.vekiller, dv)
		k.ortam = append(k.ortam, ortamSatiri("TF_VAR_dokploy_adresi", dv.Adres+"/api"),
			ortamSatiri("TF_VAR_dokploy_anahtari", dv.Anahtar))
	}
	s, err := k.kos(ctx, "init", "-input=false", "-no-color", "-lockfile=readonly", "-backend-config=path="+m.statePath())
	if err != nil {
		return nil, err
	}
	if s.Kod != 0 {
		m.gunluk("init çıkış %d: %s", s.Kod, kisalt(s.Hata))
		return nil, fmt.Errorf("tofu init çıkış kodu %d", s.Kod)
	}
	tamam = true
	return k, nil
}

// ortamSatiri bir ortam değişkeni satırıdır (AD=değer).
func ortamSatiri(ad, deger string) string { return ad + "=" + deger }

func tamAdresler() []string {
	var a []string
	for _, s := range sabitler.Saglayicilar {
		a = append(a, s.TamAdres)
	}
	return a
}

func (m *Motor) araclariKur(ctx context.Context) (arac.Araclar, error) {
	if m.araclar != nil {
		return *m.araclar, nil
	}
	if m.Kurucu == nil {
		return arac.Araclar{}, errors.New("araç kurucusu yok")
	}
	a, err := m.Kurucu.Kur(ctx)
	if err != nil {
		return arac.Araclar{}, fmt.Errorf("OpenTofu kurulamadı: %w", err)
	}
	m.araclar = &a
	return a, nil
}

// SifrelemeAyari OpenTofu'nun state ve plan şifrelemesidir (TF_ENCRYPTION): OpenBao transit anahtar sağlayıcısı
// (her yazımda yeni bir 32 baytlık veri anahtarı; ana anahtar OpenBao'dan çıkmaz) ve AES-GCM. Adres ve token
// ortamdan (BAO_ADDR, BAO_TOKEN) gelir: ikisi de ajanın yerel vekilidir.
func SifrelemeAyari(transitAnahtari string) string {
	return fmt.Sprintf(`key_provider "openbao" "skylab" {
  key_name            = %q
  transit_engine_path = %q
  key_length          = 32
}
method "aes_gcm" "skylab" {
  keys = key_provider.openbao.skylab
}
state {
  method   = method.aes_gcm.skylab
  enforced = true
}
plan {
  method   = method.aes_gcm.skylab
  enforced = true
}
`, transitAnahtari, "/"+strings.Trim(sabitler.TransitYolu, "/"))
}

func (m *Motor) planSakla(plan []byte, ozet string) error {
	return m.ajanDosyasi("planlar", ozet+".tfplan", plan)
}

// yazAtomik dosyayı 0600 olarak yazar (aynı dizinde geçici dosya + yeniden adlandırma; var olan bir bağlantının
// üzerine yazmaz, onu değiştirir).
func yazAtomik(hedef string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(hedef), ".yeni-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), hedef)
}

// yedekle şifreli state'in kopyasını yedek kovasına koyar. Düşmesi uygulamayı başarısız yapmaz (state sunucuda
// durur), ama tam günlüğe yazılır ve yeniden denenir (YedekTazele).
// Yedeği olan ya da yedek istemeyen motor için true döner.
func (m *Motor) yedekle(ctx context.Context) bool {
	if m.Yedek == nil {
		return true
	}
	b, err := guvenliOku(m.statePath())
	if err != nil {
		m.gunluk("yedek: state okunamadı: %v", err)
		return false
	}
	if !SifreliMi(b) {
		m.gunluk("yedek: state şifreli görünmüyor; kopyalanmadı")
		return false
	}
	// Yüklenen, denetlenen baytların ajan dizinindeki kopyasıdır (yalıtımlı dizindeki dosya arada değişemez).
	ad := fmt.Sprintf("%s/%s/%s%s", m.Kok.Ad, m.simdi().UTC().Format("2006-01-02"), m.simdi().UTC().Format("150405Z"), yedekSonu(b))
	gecici := filepath.Join(m.State, "yedek-gecici.tfstate")
	if err := yazAtomik(gecici, b); err != nil {
		m.gunluk("yedek: geçici kopya yazılamadı: %v", err)
		return false
	}
	defer os.Remove(gecici)
	ctx, birak := context.WithTimeout(ctx, yedekSuresi)
	defer birak()
	if err := m.Yedek.Yukle(ctx, gecici, ad); err != nil {
		m.gunluk("yedek: yüklenemedi: %v", err)
		return false
	}
	_ = yazAtomik(filepath.Join(m.State, "son-yedek"), []byte(m.simdi().UTC().Format(time.RFC3339)+" "+ad+"\n"))
	return true
}

// yedekSonu nesne adının state'in özetini taşıyan sonudur; son-yedek dosyasındaki ad bununla karşılaştırılır.
func yedekSonu(b []byte) string {
	s := sha256.Sum256(b)
	return "-" + hex.EncodeToString(s[:])[:12] + ".tfstate"
}

const (
	// yedekTazeleme: yedek kovası eski kopyaları siler; state değişmese de en az bu sıklıkta yeni kopya konur.
	yedekTazeleme = 7 * 24 * time.Hour
	// yedekAraligi: ajan her turda sorar; state'e bu sıklıkta bakılır. Her düşüş aralığı ikiye katlar, en çok bir saate dek.
	yedekAraligi = 10 * time.Minute
	// yedekSuresi: state onlarca kilobayttır; daha uzun süren yükleme asılı kalmıştır.
	yedekSuresi = time.Minute
)

// YedekTazele uzak yedeği günceller; art arda kaçıncı kez düştüğünü, düşmediyse ya da sırası gelmediyse 0 döner. Motor o an
// planlıyor ya da uyguluyorsa beklemez.
func (m *Motor) YedekTazele(ctx context.Context) int {
	if !m.mu.TryLock() {
		return 0
	}
	defer m.mu.Unlock()
	if m.simdi().Sub(m.yedekBakildi) < min(yedekAraligi<<min(m.yedekDustu, 3), time.Hour) {
		return 0
	}
	m.yedekBakildi = m.simdi()
	m.yedekDustu++
	if m.yedekTazele(ctx) {
		m.yedekDustu = 0
	}
	return m.yedekDustu
}

// yedekTazele state'i son yedekten farklıysa hemen, aynıysa yedekTazeleme dolunca kopyalar. Yedek güncel değilse false döner.
func (m *Motor) yedekTazele(ctx context.Context) bool {
	if m.Yedek == nil {
		return true
	}
	if _, err := os.Lstat(m.statePath()); err != nil {
		return true
	}
	son := filepath.Join(m.State, "son-yedek")
	if fi, err := os.Lstat(son); err == nil && m.simdi().Sub(fi.ModTime()) < yedekTazeleme {
		kayit, err := guvenliOku(son)
		state, err2 := guvenliOku(m.statePath())
		if err == nil && err2 == nil && strings.HasSuffix(string(kayit), yedekSonu(state)+"\n") {
			return true
		}
	}
	return m.yedekle(ctx)
}

// SifreliMi bir state ya da plan dosyasının OpenTofu şifreli biçiminde olduğunu söyler (açık metin state değil).
func SifreliMi(b []byte) bool {
	s := string(b)
	return strings.Contains(s, `"encrypted_data"`) && strings.Contains(s, `"encryption_version"`) &&
		!strings.Contains(s, `"resources"`)
}
