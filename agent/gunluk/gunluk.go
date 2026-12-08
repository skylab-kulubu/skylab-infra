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
//	<kök>/<dağıtım>/elle-kurtarildi kurtarma sihirbazının işareti: "tamamlandi" ya da "geri-donuldu"
//	<kök>/sahip/<tür>-<koşu>-<deneme>  bir onayın (koşu + deneme) hangi kayda verildiği
//	<kök>/ayar-plan/<koşu>-<deneme>.json  ajanın bu ayar koşusu için hesapladığı planın özeti ve anı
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
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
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

// Adım sonuçları.
const (
	SonucBasladi = "basladi"
	SonucGecti   = "gecti"
	SonucKaldi   = "kaldi"
	SonucBekle   = "bekle"
	SonucAtlandi = "atlandi"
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

// Sahiplen doğrulanmış bir kaydı günlüğe alır. İki adım da atomiktir (dizin oluşturma ve O_EXCL dosya): aynı kayıt
// ya da aynı onay ikinci kez alınamaz; iki eşzamanlı ajan olsa bile biri ErrIslenmis alır. plan boş olabilir.
func (g *Gunluk) Sahiplen(b Bilgi, plan []byte) (*Kayit, error) {
	dir := g.kayitDizini(b.ID)
	if err := os.Mkdir(dir, 0o700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil, ErrIslenmis
		}
		return nil, err
	}
	sahip := filepath.Join(g.Kok, "sahip", sahipAdi(b.Tur, b.Kosu, b.Deneme))
	f, err := os.OpenFile(sahip, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		// Onay başka bir kayda verilmiş: bu kayıt reddedilmiş olarak kalır (bir daha alınmaz).
		k := &Kayit{g: g, ID: b.ID, dir: dir}
		b.Durum, b.Neden = DurumReddedildi, "islenmis"
		b.Alindi, b.Guncelleme = g.simdi(), g.simdi()
		_ = k.bilgiYaz(b)
		if errors.Is(err, fs.ErrExist) {
			return nil, ErrIslenmis
		}
		return nil, err
	}
	_, werr := f.WriteString(strconv.FormatInt(b.ID, 10) + "\n")
	cerr := f.Close()
	if werr != nil || cerr != nil {
		return nil, errors.Join(werr, cerr)
	}
	k := &Kayit{g: g, ID: b.ID, dir: dir}
	if len(plan) > 0 {
		if err := atomikYaz(filepath.Join(dir, "plan.json"), plan); err != nil {
			return nil, err
		}
	}
	b.Durum, b.Alindi, b.Guncelleme = DurumSuruyor, g.simdi(), g.simdi()
	if err := k.bilgiYaz(b); err != nil {
		return nil, err
	}
	return k, nil
}

// Reddet doğrulamadan geçmeyen bir kaydı günlüğe "reddedildi" olarak yazar; aynı kayıt bir daha raporlanmaz.
// Onayı (koşu + deneme) sahiplenmez: geçerli kayıt sonra gelebilir.
func (g *Gunluk) Reddet(b Bilgi, neden string) error {
	dir := g.kayitDizini(b.ID)
	if err := os.Mkdir(dir, 0o700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return ErrIslenmis
		}
		return err
	}
	b.Durum, b.Neden, b.Alindi, b.Guncelleme = DurumReddedildi, neden, g.simdi(), g.simdi()
	return (&Kayit{g: g, ID: b.ID, dir: dir}).bilgiYaz(b)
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
			return nil, fmt.Errorf("günlük kaydı %d okunamadı: %w", id, err)
		}
		if slices.Contains(durumlar, b.Durum) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// AyarPlaniYaz ajanın bir ayar koşusu için hesapladığı planın özetini ve anını yazar (bir kez).
func (g *Gunluk) AyarPlaniYaz(kosu int64, deneme int, ozet string) error {
	yol := filepath.Join(g.Kok, "ayar-plan", fmt.Sprintf("%d-%d.json", kosu, deneme))
	b, _ := json.Marshal(struct {
		Ozet  string    `json:"ozet"`
		Zaman time.Time `json:"zaman"`
	}{ozet, g.simdi()})
	f, err := os.OpenFile(yol, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return ErrIslenmis
		}
		return err
	}
	_, werr := f.Write(b)
	return errors.Join(werr, f.Sync(), f.Close())
}

// AyarPlani ajanın bu ayar koşusu ve denemesi için hesapladığı planın özeti ve anı.
func (g *Gunluk) AyarPlani(kosu int64, deneme int) (string, time.Time, bool, error) {
	b, err := os.ReadFile(filepath.Join(g.Kok, "ayar-plan", fmt.Sprintf("%d-%d.json", kosu, deneme)))
	if errors.Is(err, fs.ErrNotExist) {
		return "", time.Time{}, false, nil
	}
	if err != nil {
		return "", time.Time{}, false, err
	}
	var v struct {
		Ozet  string    `json:"ozet"`
		Zaman time.Time `json:"zaman"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return "", time.Time{}, false, fmt.Errorf("ayar planı kaydı bozuk")
	}
	return v.Ozet, v.Zaman, true, nil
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
	f, err := os.OpenFile(filepath.Join(k.dir, "adimlar.jsonl"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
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
	f, err := os.OpenFile(gecici, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(veri)
	if err := errors.Join(werr, f.Sync(), f.Close()); err != nil {
		_ = os.Remove(gecici)
		return err
	}
	return os.Rename(gecici, yol)
}
