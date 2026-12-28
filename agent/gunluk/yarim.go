package gunluk

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

// Yarım yayın işareti: ajan bir üründe production'a ilk kez yazmadan önce diske yazılır (fsync), sonuç doğrulanınca
// (yeni özet yayında ya da geri dönüş tamam) silinir. Dokploy dağıtımı istekten sonra ajanın dışında sürer; ajan o arada
// ölürse ortak kilit boşalır ama işaret kalır. Yeniden başlayan ajan kilidi alır, işareti görür ve yeni bir şey yazmadan
// önce Dokploy'daki dağıtımın durumunu ve koşan özeti okur (uygula paketi).
const yarimDosyasi = "yarim-yazim.json"

// Yazımın yönü: yeni özete, yayın öncesi özete ya da başlamamış bir dağıtımın iptaline (imaj alanı eski özete döner,
// koşan görevlere hiç dokunulmamıştır).
const (
	YonIleri = "ileri"
	YonGeri  = "geri"
	YonIptal = "iptal"
)

func (y Yarim) gecerli() bool {
	return y.Urun != "" && y.Ozet != "" && slices.Contains([]string{YonIleri, YonGeri, YonIptal}, y.Yon) &&
		slices.Contains([]string{"", GocBasladi, GocBitti}, y.Goc)
}

// Yarim işaretin içeriğidir.
type Yarim struct {
	Urun string `json:"urun"`
	Yon  string `json:"yon"`
	// Ozet yazılmakta olan özet.
	Ozet string `json:"ozet"`
	// DagitimIstendi: Dokploy dağıtımı istendi ya da istenmek üzereydi. OncekiDagitim, o andaki son Dokploy dağıtımının
	// oluşturulma anıdır (Dokploy'un verdiği metin; hiç yoksa boş): daha yenisi bu yazımındır.
	DagitimIstendi bool   `json:"dagitim_istendi"`
	OncekiDagitim  string `json:"onceki_dagitim,omitempty"`
	// Baslama bu ürüne ilk yazımın anı.
	Baslama time.Time `json:"baslama"`
	// Goc göçü ayrı işte uygulanan ürünün göç işinin yeridir: boş (iş yok ya da daha başlamadı), basladi, bitti. Göçünü
	// açılışta uygulayan üründe yazılmaz.
	Goc string `json:"goc,omitempty"`
	// GocOncesi göç kaydının iş başlarkenki izidir (veritabani.GocKaydi.Iz): ajan iş sürerken ölürse işin göç uygulayıp uygulamadığı buna bakarak
	// anlaşılır.
	GocOncesi string `json:"goc_oncesi,omitempty"`
}

// Göç işinin yeri. basladi, iş başlamadan önce diske yazılır: ajan o arada ölürse yeniden başlayınca önce yaşayan göç kabına
// bakar.
const (
	GocBasladi = "basladi"
	GocBitti   = "bitti"
)

// YarimYaz işareti yazar ya da günceller. Hata dönerse çağıran production'a yazmaz.
func (k *Kayit) YarimYaz(y Yarim) error {
	if !y.gecerli() {
		return errors.New("yarım yayın işareti eksik")
	}
	if y.Baslama.IsZero() {
		y.Baslama = k.g.simdi()
	}
	ham, err := json.MarshalIndent(y, "", "  ")
	if err != nil {
		return err
	}
	return atomikYaz(filepath.Join(k.dir, yarimDosyasi), ham)
}

// YarimOku işareti okur (yoksa ok false). Bozuk işaret hatadır: ajan o kayıtta yazmaz, insan bakmalı.
func (k *Kayit) YarimOku() (Yarim, bool, error) {
	var y Yarim
	ham, err := os.ReadFile(filepath.Join(k.dir, yarimDosyasi))
	if errors.Is(err, fs.ErrNotExist) {
		return y, false, nil
	}
	if err != nil {
		return y, false, err
	}
	if json.Unmarshal(ham, &y) != nil || !y.gecerli() {
		return Yarim{}, false, errors.New("yarım yayın işareti bozuk")
	}
	return y, true, nil
}

// YarimSil sonuç doğrulanınca işareti kaldırır.
func (k *Kayit) YarimSil() error {
	if err := os.Remove(filepath.Join(k.dir, yarimDosyasi)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return dizinSenkron(k.dir)
}

// YarimKalanlar üzerinde yarım yayın işareti duran ve elle kurtarılmamış kayıtlardır. Böyle bir kayıt varken yeni bir
// yayın başlamaz: önce o bitirilir ya da kurtarılır.
func (g *Gunluk) YarimKalanlar() ([]int64, error) {
	yollar, err := filepath.Glob(filepath.Join(g.Kok, "*", yarimDosyasi))
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, y := range yollar {
		id, err := strconv.ParseInt(filepath.Base(filepath.Dir(y)), 10, 64)
		if err != nil {
			continue
		}
		k, err := g.Kayit(id)
		if err != nil {
			return nil, err
		}
		if _, elle, err := k.KurtarmaIsareti(); err == nil && elle {
			continue
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, nil
}
