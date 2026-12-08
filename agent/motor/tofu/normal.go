package tofu

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

// normallestir `tofu show -json <plan>` çıktısından planın onaylanacak özünü çıkarır: değişecek her kaynağın adresi,
// eylemi ve önceki/sonraki değerleri (değerler dahil; onaylanan plan ile uygulamadan hemen önce yeniden hesaplanan
// plan bayt bayt aynı olmalı), çıktı değişiklikleri ve OpenTofu sürümü. Atılanlar: zaman damgası, değişken değerleri
// (sağlayıcı kimlikleri; gece dönen anahtar planı değiştirmesin), dışarıdan değişiklik raporu (resource_drift) ve
// değişmeyen kaynakların değerleri (ör. bir durum alanının oynaması onaylanmış değişikliği eskitmesin). Değişmeyen
// kaynak yalnız adresi ve "no-op" eylemiyle girer: arada değişiklik planına giren bir kaynak özeti değiştirir.
//
// Çıktı kanonik JSON'dur (anahtarlar sıralı, kaynaklar adres sırasında). Değerler taşıdığı için sunucuda kalır.
func normallestir(gosterim []byte) (ham []byte, degisenler []degisim, err error) {
	var p struct {
		FormatVersion    string            `json:"format_version"`
		TerraformVersion string            `json:"terraform_version"`
		ResourceChanges  []json.RawMessage `json:"resource_changes"`
		OutputChanges    json.RawMessage   `json:"output_changes"`
		Errored          bool              `json:"errored"`
	}
	if err := json.Unmarshal(gosterim, &p); err != nil {
		return nil, nil, fmt.Errorf("plan gösterimi çözülemedi: %w", err)
	}
	if p.Errored {
		return nil, nil, errors.New("plan hatalı tamamlanmış")
	}
	if p.FormatVersion == "" {
		return nil, nil, errors.New("plan gösterimi beklenen biçimde değil")
	}
	type kaynak struct {
		adres string
		deger any
	}
	var kaynaklar []kaynak
	for _, ham := range p.ResourceChanges {
		var rc map[string]any
		if err := json.Unmarshal(ham, &rc); err != nil {
			return nil, nil, err
		}
		adres, _ := rc["address"].(string)
		if adres == "" {
			return nil, nil, errors.New("adresi olmayan kaynak değişikliği")
		}
		if d, _ := rc["deposed"].(string); d != "" {
			adres += " (deposed " + d + ")"
		}
		ch, _ := rc["change"].(map[string]any)
		eylemler := eylemListesi(ch["actions"])
		_, iceAktarma := ch["importing"].(map[string]any)
		if slices.Equal(eylemler, []string{"no-op"}) && !iceAktarma {
			kaynaklar = append(kaynaklar, kaynak{adres, map[string]any{"address": adres, "actions": eylemler}})
			continue
		}
		// Değişen kaynak: değerlerle birlikte, ama yalnız davranışı belirleyen alanlar.
		sec := map[string]any{"address": adres, "actions": eylemler}
		for _, a := range []string{"mode", "type", "name", "index", "provider_name", "action_reason", "previous_address"} {
			if v, ok := rc[a]; ok {
				sec[a] = v
			}
		}
		degisim := map[string]any{}
		for _, a := range []string{"before", "after", "after_unknown", "before_sensitive", "after_sensitive",
			"replace_paths", "importing"} {
			if v, ok := ch[a]; ok {
				degisim[a] = v
			}
		}
		sec["change"] = degisim
		kaynaklar = append(kaynaklar, kaynak{adres, sec})
		degisenler = append(degisenler, degisimKur(adres, rc, eylemler, iceAktarma))
	}
	slices.SortFunc(kaynaklar, func(a, b kaynak) int { return strings.Compare(a.adres, b.adres) })
	slices.SortFunc(degisenler, func(a, b degisim) int { return strings.Compare(a.Adres, b.Adres) })
	liste := make([]any, len(kaynaklar))
	for i, k := range kaynaklar {
		liste[i] = k.deger
	}
	var cikti any
	if len(p.OutputChanges) > 0 {
		if err := json.Unmarshal(p.OutputChanges, &cikti); err != nil {
			return nil, nil, err
		}
	}
	ham, err = json.Marshal(map[string]any{
		"format_version":    p.FormatVersion,
		"terraform_version": p.TerraformVersion,
		"resource_changes":  liste,
		"output_changes":    cikti,
	})
	return ham, degisenler, err
}

// degisim plan özetine giden bir kaynak değişikliğidir (değer yok).
type degisim struct {
	Adres string
	Tur   string
	Ad    string
	Eylem string
}

func eylemListesi(v any) []string {
	var e []string
	if l, ok := v.([]any); ok {
		for _, x := range l {
			if s, ok := x.(string); ok {
				e = append(e, s)
			}
		}
	}
	return e
}

func degisimKur(adres string, rc map[string]any, eylemler []string, iceAktarma bool) degisim {
	tur, _ := rc["type"].(string)
	ad, _ := rc["name"].(string)
	e := strings.Join(eylemler, "+")
	switch {
	case slices.Equal(eylemler, []string{"create"}):
		e = "oluştur"
	case slices.Equal(eylemler, []string{"update"}):
		e = "güncelle"
	case slices.Equal(eylemler, []string{"delete"}):
		e = "sil"
	case slices.Equal(eylemler, []string{"delete", "create"}), slices.Equal(eylemler, []string{"create", "delete"}):
		e = "sil ve yeniden kur"
	case slices.Equal(eylemler, []string{"read"}):
		e = "oku"
	case slices.Equal(eylemler, []string{"forget"}):
		e = "yönetimden çıkar"
	case slices.Equal(eylemler, []string{"no-op"}) && iceAktarma:
		e = "içe aktar"
	}
	if iceAktarma && e != "içe aktar" {
		e = "içe aktar ve " + e
	}
	return degisim{Adres: adres, Tur: tur, Ad: ad, Eylem: e}
}

// enCokSatir plan özetine yazılan kaynak satırı sınırıdır; fazlası sayıyla yazılır.
const enCokSatir = 40

// planSatirlari plan özetinin public satırlarıdır: kaynak türü, adı ve eylemi; değer yok. Adres noktalarla değil
// boşlukla yazılır (rapor süzgeci 24 karakterden uzun tek parçayı geçirmez); uymayan satır "[ayrıntı sunucu
// günlüğünde]" olur.
func planSatirlari(motor string, d []degisim) []rapor.Satir {
	var s []rapor.Satir
	for i, x := range d {
		if i == enCokSatir {
			s = append(s, rapor.Yeni("plan", motor, rapor.Bilgi, fmt.Sprintf("ve %d kaynak daha", len(d)-enCokSatir)))
			break
		}
		s = append(s, rapor.Yeni("plan", motor, rapor.Bilgi, okunurAdres(x.Adres)+": "+x.Eylem))
	}
	return s
}

// okunurAdres kaynak adresini rapor satırına uygun yazar: noktalar boşluk, dizin anahtarındaki tırnaklar atılır.
func okunurAdres(a string) string {
	a = strings.NewReplacer(`["`, " [", `"]`, "]", ".", " ").Replace(a)
	return a
}
