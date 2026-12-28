// Package gunluk, yayın ajanının sunucudaki kalıcı günlüğüdür: hangi dağıtım kaydını aldığı, her adımın sonucu ve
// kanıtı, onaylanan plan dosyası, sonra yapılacak denetimler. Ajan yeniden başlarsa yarım kalan işi buradan sürer;
// kurtarma sihirbazı (bilet 28) aynı dosyaları okur ve elle kurtardığı işi buraya işaretler.
//
// Düzen (hepsi root'a ait; dizinler 0700, dosyalar 0600):
//
//	<kök>/<dağıtım>/kayit.json      kayıt bilgisi ve durumu
//	<kök>/<dağıtım>/plan.json       onaylanan plan (toplu yayın, görev)
//	<kök>/<dağıtım>/adimlar.jsonl   adım adım sonuç ve kanıt (yalnız eklenir)
//	<kök>/<dağıtım>/sonra.json      yayından sonra yapılacak salt okur denetimler
//	<kök>/<dağıtım>/yarim-yazim.json ajan production'a yazmaya başladı, sonuç henüz doğrulanmadı (yarim.go)
//	<kök>/<dağıtım>/elle-kurtarildi kurtarma sihirbazının işareti: "tamamlandi" ya da "geri-donuldu"
//	<kök>/sahip/<tür>-<koşu>-<deneme>  bir onayın (koşu + deneme) hangi kayda verildiği
//	<kök>/ayar-plan/<koşu>-<deneme>.json  ajanın bu ayar koşusu için hesapladığı plan: özeti, anı, motor motor özetler ve public satırlar
//
// Günlüğe sır, IP ya da kişi bilgisi yazılmaz: kanıtlar rapor paketinin izinli satırlarıdır.
package gunluk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

// VarsayilanKok sunucudaki günlük kökü (systemd StateDirectory=skylab-deployer; kurulum bilet 07).
const VarsayilanKok = "/var/lib/skylab-deployer/gunluk"

// Kurtarma işaretinin geçerli değerleri.
const (
	KurtarmaTamamlandi  = "tamamlandi"
	KurtarmaGeriDonuldu = "geri-donuldu"
	kurtarmaDosyasi     = "elle-kurtarildi"
)

// Kayıt durumları.
const (
	DurumSuruyor        = "suruyor"
	DurumBitti          = "bitti"
	DurumKaldi          = "kaldi"
	DurumReddedildi     = "reddedildi"
	DurumElleKurtarildi = "elle-kurtarildi"
)

// Adım sonuçları. SonucKanitTutmuyor kalıcıdır: daha önce geçmiş bir yazma adımının sonucu sonradan değişmiş
// (arada biri elle değiştirdi); ajan o adımı bir daha koşmaz, insan bakmalı.
const (
	SonucKanitTutmuyor = "kanit-tutmuyor"
	SonucBasladi       = "basladi"
	SonucGecti         = "gecti"
	SonucKaldi         = "kaldi"
	SonucBekle         = "bekle"
	SonucAtlandi       = "atlandi"
)

// Kipler: kayıt hangi kipte alındı. Gölge kipte alınmış kaydın yazan adımları hiçbir zaman koşmaz.
const (
	KipGolge = "golge"
	KipCanli = "canli"
)

// ErrIslenmis: kayıt ya da aynı onay (koşu + deneme) günlükte zaten var.
var ErrIslenmis = errors.New("günlükte zaten var")

// Gunluk günlük köküdür.
type Gunluk struct {
	Kok  string
	Saat func() time.Time
}

func (g *Gunluk) simdi() time.Time {
	if g.Saat != nil {
		return g.Saat().UTC()
	}
	return time.Now().UTC()
}

// Ac günlük kökünü (yoksa) 0700 oluşturur; kök başkalarınca yazılabiliyorsa açmaz.
func Ac(kok string) (*Gunluk, error) {
	for _, d := range []string{kok, filepath.Join(kok, "sahip"), filepath.Join(kok, "ayar-plan")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, fmt.Errorf("günlük dizini: %w", err)
		}
		fi, err := os.Lstat(d)
		if err != nil {
			return nil, err
		}
		if !fi.IsDir() || fi.Mode().Perm()&0o077 != 0 {
			return nil, fmt.Errorf("günlük dizini %s başkalarına açık ya da dizin değil", d)
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
			return nil, fmt.Errorf("günlük dizini %s ajanın kullanıcısına ait değil", d)
		}
	}
	// Taşınmadan kalmış geçici kayıt dizinleri (ajan sahiplenirken öldü) açılışta silinir; ajan tek süreçtir.
	if eski, err := filepath.Glob(filepath.Join(kok, ".yeni-*")); err == nil {
		for _, e := range eski {
			_ = os.RemoveAll(e)
		}
	}
	return &Gunluk{Kok: kok}, nil
}

// Bilgi bir kaydın günlükteki özetidir.
type Bilgi struct {
	ID         int64        `json:"dagitim"`
	Tur        politika.Tur `json:"tur"`
	Ortam      string       `json:"ortam"`
	Kosu       int64        `json:"kosu"`
	Deneme     int          `json:"deneme"`
	SHA        string       `json:"sha"`
	PlanSHA256 string       `json:"plan_sha256,omitempty"`
	Kip        string       `json:"kip"`
	Alindi     time.Time    `json:"alindi"`
	Durum      string       `json:"durum"`
	Neden      string       `json:"neden,omitempty"`
	Guncelleme time.Time    `json:"guncelleme"`
}

// AdimKaydi bir adımın günlük satırıdır.
type AdimKaydi struct {
	Adim  string    `json:"adim"`
	Sonuc string    `json:"sonuc"`
	Kanit string    `json:"kanit,omitempty"`
	Zaman time.Time `json:"zaman"`
}

// Kayit günlükteki bir dağıtım kaydıdır.
type Kayit struct {
	g   *Gunluk
	ID  int64
	dir string
}

func (g *Gunluk) kayitDizini(id int64) string { return filepath.Join(g.Kok, strconv.FormatInt(id, 10)) }

func sahipAdi(t politika.Tur, kosu int64, deneme int) string {
	return fmt.Sprintf("%s-%d-%d", t, kosu, deneme)
}

// DagitimIslendi kayıt günlükte var mı (işlenmiş, sürüyor ya da reddedilmiş).
func (g *Gunluk) DagitimIslendi(id int64) (bool, error) { return var_(g.kayitDizini(id)) }

// KosuIslendi aynı türde aynı koşunun aynı denemesi bir kayda verilmiş mi.
func (g *Gunluk) KosuIslendi(t politika.Tur, kosu int64, deneme int) (bool, error) {
	return var_(filepath.Join(g.Kok, "sahip", sahipAdi(t, kosu, deneme)))
}

func var_(yol string) (bool, error) {
	_, err := os.Lstat(yol)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// Sahiplen doğrulanmış bir kaydı günlüğe alır. Kayıt önce geçici bir dizinde kurulur (kayit.json, plan.json), sonra
// onay (tür + koşu + deneme) O_EXCL bir dosyayla sahiplenilir, en son dizin yerine taşınır. Böylece yarıda kalan bir
// sahiplenme yarım bir kayıt dizini bırakmaz; aynı kayıt ya da aynı onay ikinci kez alınamaz (eşzamanlı iki ajan olsa
// bile biri ErrIslenmis alır). Sahip dosyası kayıt kimliğini taşır: taşımadan önce ölen ajan yeniden başlayınca aynı
// kaydı yeniden alabilir. Geçici bir hata (disk dolu, izin) kaydı reddedilmiş yazmaz; geçici dizin geri alınır.
func (g *Gunluk) Sahiplen(b Bilgi, plan []byte) (*Kayit, error) {
	if b.Kip != KipGolge && b.Kip != KipCanli {
		return nil, errors.New("kayıt kipi bilinmiyor")
	}
	dir := g.kayitDizini(b.ID)
	if b, err := var_(dir); err != nil || b {
		if err != nil {
			return nil, err
		}
		return nil, ErrIslenmis
	}
	gecici, err := os.MkdirTemp(g.Kok, ".yeni-")
	if err != nil {
		return nil, err
	}
	geriAl := func(e error) (*Kayit, error) {
		_ = os.RemoveAll(gecici)
		return nil, e
	}
	b.Durum, b.Alindi, b.Guncelleme = DurumSuruyor, g.simdi(), g.simdi()
	if len(plan) > 0 {
		if err := atomikYaz(filepath.Join(gecici, "plan.json"), plan); err != nil {
			return geriAl(err)
		}
	}
	if err := (&Kayit{g: g, ID: b.ID, dir: gecici}).bilgiYaz(b); err != nil {
		return geriAl(err)
	}
	sahip := filepath.Join(g.Kok, "sahip", sahipAdi(b.Tur, b.Kosu, b.Deneme))
	kimlik := strconv.FormatInt(b.ID, 10)
	// Sahip dosyası içeriğiyle tek adımda oluşur: kimlik önce geçici dosyaya yazılıp fsync'lenir, sonra sert bağla
	// (link, var olan adın üstüne yazmaz) sahip adına bağlanır. Arada ölen ajan boş bir sahip dosyası bırakmaz.
	if err := atomikYaz(filepath.Join(gecici, "sahip"), []byte(kimlik+"\n")); err != nil {
		return geriAl(err)
	}
	err = os.Link(filepath.Join(gecici, "sahip"), sahip)
	switch {
	case err == nil:
		if err := dizinSenkron(filepath.Dir(sahip)); err != nil {
			return geriAl(err)
		}
	case errors.Is(err, fs.ErrExist):
		// Onay sahiplenilmiş: bu kaydın kendisi mi (taşımadan önce ölmüş ajan), başka kayıt mı?
		onceki, rerr := os.ReadFile(sahip)
		if rerr != nil {
			return geriAl(rerr)
		}
		if strings.TrimSpace(string(onceki)) == "" {
			return geriAl(errors.New("onayın sahip dosyası boş; insan bakmalı"))
		}
		if strings.TrimSpace(string(onceki)) != kimlik {
			_ = os.RemoveAll(gecici)
			_ = g.Reddet(b, "islenmis")
			return nil, ErrIslenmis
		}
	default:
		return geriAl(err)
	}
	_ = os.Remove(filepath.Join(gecici, "sahip"))
	if err := os.Rename(gecici, dir); err != nil {
		_ = os.RemoveAll(gecici)
		if b, _ := var_(dir); b {
			return nil, ErrIslenmis
		}
		return nil, err
	}
	if err := dizinSenkron(g.Kok); err != nil {
		return nil, err
	}
	return &Kayit{g: g, ID: b.ID, dir: dir}, nil
}

// Reddet doğrulamadan geçmeyen bir kaydı günlüğe "reddedildi" olarak yazar; aynı kayıt bir daha raporlanmaz.
// Onayı (koşu + deneme) sahiplenmez: geçerli kayıt sonra gelebilir.
func (g *Gunluk) Reddet(b Bilgi, neden string) error {
	dir := g.kayitDizini(b.ID)
	if v, err := var_(dir); err != nil || v {
		if err != nil {
			return err
		}
		return ErrIslenmis
	}
	gecici, err := os.MkdirTemp(g.Kok, ".yeni-")
	if err != nil {
		return err
	}
	b.Durum, b.Neden, b.Alindi, b.Guncelleme = DurumReddedildi, neden, g.simdi(), g.simdi()
	if err := (&Kayit{g: g, ID: b.ID, dir: gecici}).bilgiYaz(b); err != nil {
		_ = os.RemoveAll(gecici)
		return err
	}
	if err := os.Rename(gecici, dir); err != nil {
		_ = os.RemoveAll(gecici)
		return ErrIslenmis
	}
	return dizinSenkron(g.Kok)
}

// Kayit günlükteki bir kaydı açar.
func (g *Gunluk) Kayit(id int64) (*Kayit, error) {
	dir := g.kayitDizini(id)
	fi, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("günlük kaydı %d dizin değil", id)
	}
	return &Kayit{g: g, ID: id, dir: dir}, nil
}

// Suren durumu "sürüyor" olan kayıtlardır (yeniden başlayınca sürülecekler), kimlik sırasıyla.
func (g *Gunluk) Suren() ([]int64, error) {
	return g.durumdakiler(DurumSuruyor)
}

func (g *Gunluk) durumdakiler(durumlar ...string) ([]int64, error) {
	girdiler, err := os.ReadDir(g.Kok)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, e := range girdiler {
		id, err := strconv.ParseInt(e.Name(), 10, 64)
		if err != nil || !e.IsDir() {
			continue
		}
		k := &Kayit{g: g, ID: id, dir: filepath.Join(g.Kok, e.Name())}
		b, err := k.Bilgi()
		if err != nil {
			// Bozuk ya da yarım kayıt öbürlerini engellemez; Bozuklar onu ayrıca bildirir.
			continue
		}
		if slices.Contains(durumlar, b.Durum) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// Bozuklar kayit.json'u okunamayan kayıt dizinleridir (insan bakmalı; ajan onlara dokunmaz).
func (g *Gunluk) Bozuklar() ([]int64, error) {
	girdiler, err := os.ReadDir(g.Kok)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, e := range girdiler {
		id, err := strconv.ParseInt(e.Name(), 10, 64)
		if err != nil || !e.IsDir() {
			continue
		}
		if _, err := (&Kayit{g: g, ID: id, dir: filepath.Join(g.Kok, e.Name())}).Bilgi(); err != nil {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// AyarPlanKaydi ajanın bir ayar koşusu için hesapladığı plandır. Motorlar uygulanma sırasındadır.
type AyarPlanKaydi struct {
	Ozet     string       `json:"ozet"`
	Zaman    time.Time    `json:"zaman"`
	Motorlar []MotorPlani `json:"motorlar,omitempty"`
	// Satirlar onaylayıcının gördüğü public satırlardır.
	Satirlar []rapor.Satir `json:"satirlar,omitempty"`
}

// MotorPlani bir motorun planının özetidir; motor uygulanmadan hemen önce yeniden hesaplanan planla karşılaştırılır.
type MotorPlani struct {
	Motor string `json:"motor"`
	Ozet  string `json:"ozet"`
	// Durdu: motor onaya sunulan planda durmuştu; onay onu kapsamaz.
	Durdu bool `json:"durdu,omitempty"`
	// Kapali: motor plan hesaplanırken ajanda kapalıydı.
	Kapali bool `json:"kapali,omitempty"`
}

func (g *Gunluk) ayarPlaniYolu(kosu int64, deneme int) string {
	return filepath.Join(g.Kok, "ayar-plan", fmt.Sprintf("%d-%d.json", kosu, deneme))
}

// AyarPlaniYaz hesaplanan planı yazar (bir kez). Dosya içeriğiyle tek adımda oluşur; Zaman yazıldığı andır.
func (g *Gunluk) AyarPlaniYaz(kosu int64, deneme int, p AyarPlanKaydi) error {
	p.Zaman = g.simdi()
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	yol := g.ayarPlaniYolu(kosu, deneme)
	gecici := yol + ".gecici"
	if err := atomikYaz(gecici, b); err != nil {
		return err
	}
	defer os.Remove(gecici)
	if err := os.Link(gecici, yol); errors.Is(err, fs.ErrExist) {
		return ErrIslenmis
	} else if err != nil {
		return err
	}
	return dizinSenkron(filepath.Dir(yol))
}

// AyarPlani ajanın bu ayar koşusu ve denemesi için hesapladığı planın özeti ve anı.
func (g *Gunluk) AyarPlani(kosu int64, deneme int) (string, time.Time, bool, error) {
	p, var_, err := g.AyarPlaniOku(kosu, deneme)
	return p.Ozet, p.Zaman, var_, err
}

// AyarPlaniOku AyarPlaniYaz'ın yazdığı kaydın tamamıdır.
func (g *Gunluk) AyarPlaniOku(kosu int64, deneme int) (p AyarPlanKaydi, var_ bool, err error) {
	b, err := os.ReadFile(g.ayarPlaniYolu(kosu, deneme))
	if errors.Is(err, fs.ErrNotExist) {
		return p, false, nil
	}
	if err != nil {
		return p, false, err
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return AyarPlanKaydi{}, false, fmt.Errorf("ayar planı kaydı bozuk")
	}
	return p, true, nil
}

// Bilgi kaydın özetini okur.
func (k *Kayit) Bilgi() (Bilgi, error) {
	var b Bilgi
	ham, err := os.ReadFile(filepath.Join(k.dir, "kayit.json"))
	if err != nil {
		return b, err
	}
	if err := json.Unmarshal(ham, &b); err != nil {
		return b, fmt.Errorf("kayit.json bozuk")
	}
	return b, nil
}

func (k *Kayit) bilgiYaz(b Bilgi) error {
	ham, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	return atomikYaz(filepath.Join(k.dir, "kayit.json"), ham)
}

// DurumYaz kaydın durumunu (ve kısa nedenini) günceller.
func (k *Kayit) DurumYaz(durum, neden string) error {
	b, err := k.Bilgi()
	if err != nil {
		return err
	}
	b.Durum, b.Neden, b.Guncelleme = durum, neden, k.g.simdi()
	return k.bilgiYaz(b)
}

// Plan kaydın onaylanan plan dosyasıdır (yoksa boş).
func (k *Kayit) Plan() ([]byte, error) {
	b, err := os.ReadFile(filepath.Join(k.dir, "plan.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

// AdimYaz adımın sonucunu günlüğe ekler (yalnız eklenir, fsync'lenir).
func (k *Kayit) AdimYaz(adim, sonuc, kanit string) error {
	ham, err := json.Marshal(AdimKaydi{Adim: adim, Sonuc: sonuc, Kanit: kanit, Zaman: k.g.simdi()})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(k.dir, "adimlar.jsonl"), os.O_RDWR|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	// Önceki yazım yarım kaldıysa (son bayt satır sonu değil) yeni satır onun devamına eklenmesin.
	if fi, err := f.Stat(); err == nil && fi.Size() > 0 {
		son := make([]byte, 1)
		if _, err := f.ReadAt(son, fi.Size()-1); err == nil && son[0] != '\n' {
			ham = append([]byte{'\n'}, ham...)
		}
	}
	_, werr := f.Write(append(ham, '\n'))
	return errors.Join(werr, f.Sync(), f.Close())
}

// Adimlar günlükteki adım satırlarıdır (yazılış sırasıyla).
func (k *Kayit) Adimlar() ([]AdimKaydi, error) {
	ham, err := os.ReadFile(filepath.Join(k.dir, "adimlar.jsonl"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var a []AdimKaydi
	for _, satir := range strings.Split(strings.TrimRight(string(ham), "\n"), "\n") {
		if satir == "" {
			continue
		}
		var s AdimKaydi
		if err := json.Unmarshal([]byte(satir), &s); err != nil {
			// Yarım yazılmış son satır (ajan yazarken öldü): yok sayılır; adım yeniden koşar ya da kanıtla sürer.
			continue
		}
		a = append(a, s)
	}
	return a, nil
}

// SonAdim adımın günlükteki son satırıdır.
func (k *Kayit) SonAdim(adim string) (AdimKaydi, bool, error) {
	a, err := k.Adimlar()
	if err != nil {
		return AdimKaydi{}, false, err
	}
	for i := len(a) - 1; i >= 0; i-- {
		if a[i].Adim == adim {
			return a[i], true, nil
		}
	}
	return AdimKaydi{}, false, nil
}

// GeriAlmaYaz yarım kalan yayının elle izlenecek adımlarını kaydın klasörüne yazar ve dosyanın yolunu verir.
func (k *Kayit) GeriAlmaYaz(metin string) (string, error) {
	yol := filepath.Join(k.dir, "geri-alma.txt")
	return yol, atomikYaz(yol, []byte(metin))
}

// KurtarmaYolu kurtarma işaretinin yoludur (KurtarmaIsareti).
func (k *Kayit) KurtarmaYolu() string { return filepath.Join(k.dir, kurtarmaDosyasi) }

// KurtarmaIsareti kurtarma sihirbazının bu kayda bıraktığı işareti okur: "tamamlandi" ya da "geri-donuldu". İşaret
// yoksa ok false. İşaret düz bir dosya değilse, başkalarınca yazılabiliyorsa ya da değeri bilinmiyorsa hata döner
// (ajan o kayıtta hiçbir şey yapmaz; insan bakmalı).
func (k *Kayit) KurtarmaIsareti() (string, bool, error) {
	yol := filepath.Join(k.dir, kurtarmaDosyasi)
	fi, err := os.Lstat(yol)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o022 != 0 || fi.Size() > 64 {
		return "", false, errors.New("kurtarma işareti düz, yalnız sahibinin yazabildiği küçük bir dosya değil")
	}
	ham, err := os.ReadFile(yol)
	if err != nil {
		return "", false, err
	}
	d := strings.TrimSpace(string(ham))
	if d != KurtarmaTamamlandi && d != KurtarmaGeriDonuldu {
		return "", false, errors.New("kurtarma işaretinin değeri bilinmiyor")
	}
	return d, true, nil
}

// atomikYaz dosyayı geçici adla yazar, fsync'ler ve yerine taşır (yarım dosya kalmaz).
func atomikYaz(yol string, veri []byte) error {
	gecici := yol + ".yeni"
	f, err := os.OpenFile(gecici, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(veri)
	if err := errors.Join(werr, f.Sync(), f.Close()); err != nil {
		_ = os.Remove(gecici)
		return err
	}
	if err := os.Rename(gecici, yol); err != nil {
		return err
	}
	return dizinSenkron(filepath.Dir(yol))
}

// dizinSenkron dizini fsync'ler: yeni ad, taşıma ya da silme elektrik kesintisinde kaybolmasın.
func dizinSenkron(dizin string) error {
	d, err := os.Open(dizin)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
