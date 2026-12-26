package dokploy

import (
	"context"
	"errors"
)

// Sira Dokploy'un dağıtım kuyruğudur. Kuyruk bütün uygulamalar için ortaktır ve varsayılan ayarda tek tek işlenir; bir
// isteğin dağıtım kaydı ancak sırası gelince açılır. Kayıt görünmüyorsa istek kaybolmuş değil, bekliyor olabilir.
type Sira struct {
	// Bekleyen: sorulan uygulamanın sırasını bekleyen bir isteği var. Calisan: isteği şu an işleniyor.
	Bekleyen, Calisan bool
	// Toplam kuyruktaki bütün işler (öbür uygulamalar dahil).
	Toplam int
}

// SiraOku kuyruğu okur (deployment.queueList).
func (i *Istemci) SiraOku(ctx context.Context, id string) (Sira, error) {
	var isler []struct {
		Durum string `json:"state"`
		Veri  struct {
			UygulamaID string `json:"applicationId"`
		} `json:"data"`
	}
	if err := i.al(ctx, "deployment.queueList", nil, &isler); err != nil {
		return Sira{}, err
	}
	if isler == nil {
		return Sira{}, errors.New("Dokploy kuyruğu: liste gelmedi")
	}
	s := Sira{Toplam: len(isler)}
	for _, x := range isler {
		if x.Durum != "waiting" && x.Durum != "active" {
			return Sira{}, errors.New("Dokploy kuyruğu: bilinmeyen iş durumu")
		}
		if x.Veri.UygulamaID != id {
			continue
		}
		s.Bekleyen = s.Bekleyen || x.Durum == "waiting"
		s.Calisan = s.Calisan || x.Durum == "active"
	}
	return s, nil
}

// SiradanCikar uygulamanın sırasını bekleyen isteklerini kuyruktan siler (application.cleanQueues). Başlamış dağıtıma
// ve öbür uygulamalara dokunmaz.
func (i *Istemci) SiradanCikar(ctx context.Context, id string) error {
	if !reKimlik.MatchString(id) {
		return errors.New("Dokploy kuyruğu: uygulama kimliği geçersiz")
	}
	return i.yaz(ctx, "application.cleanQueues", map[string]any{"applicationId": id})
}
