package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

// Dağıtım durumu değerleri (GitHub). Ajan yalnız bunları yazar.
var durumlar = []string{"queued", "in_progress", "success", "failure", "error", "inactive"}

// yaz POST ile JSON gönderir. Yalnız canlı kipte, yazma izinli token'la kullanılır; gölge kipin token'ı okumadır.
func (i *Istemci) yaz(ctx context.Context, yol string, govde any) error {
	return i.gonder(ctx, http.MethodPost, yol, govde, http.StatusCreated)
}

// gonder yalnız beklenen kodu başarı sayar.
func (i *Istemci) gonder(ctx context.Context, yontem, yol string, govde any, beklenen int) error {
	b, err := json.Marshal(govde)
	if err != nil {
		return err
	}
	req, err := i.istek(ctx, yontem, yol, bytes.NewReader(b))
	if err != nil {
		return err
	}
	res, err := i.http().Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", yontem, yolAdi(yol), err)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, enCokGovde))
	if res.StatusCode != beklenen {
		return &HTTPHatasi{Yontem: yontem, Yol: yolAdi(yol), Kod: res.StatusCode}
	}
	return nil
}

// temizSatir satırı public metne uygun hale getirir: iletisi kurala uymazsa gizlenir.
func temizSatir(s rapor.Satir) rapor.Satir {
	if rapor.Temiz(s.Ileti) != nil {
		s.Ileti = rapor.GizliIleti
	}
	return s
}

// DurumYaz kaydın durumunu yazar; açıklama satırdan üretilir (en çok 140 karakter).
func (i *Istemci) DurumYaz(ctx context.Context, id int64, durum string, s rapor.Satir) error {
	if !slices.Contains(durumlar, durum) {
		return errors.New("bilinmeyen dağıtım durumu")
	}
	return i.durumYaz(ctx, id, durum, rapor.DurumAciklamasi(temizSatir(s)))
}

var rePlanOzeti = regexp.MustCompile(`^[0-9a-f]{64}$`)

// PlanOzetiYaz plan kaydını, açıklamasında ayar planının tam özetiyle kapatır; ayar iş akışı özeti buradan okuyup ayar
// kaydına koyar. DurumYaz 64 haneyi uzun tek parça diye gizler.
func (i *Istemci) PlanOzetiYaz(ctx context.Context, id int64, ozet string) error {
	if !rePlanOzeti.MatchString(ozet) {
		return errors.New("plan özeti geçersiz")
	}
	return i.durumYaz(ctx, id, "success", "plan "+ozet)
}

func (i *Istemci) durumYaz(ctx context.Context, id int64, durum, aciklama string) error {
	return i.yaz(ctx, fmt.Sprintf("%s/deployments/%d/statuses", i.depoYolu(), id), map[string]any{
		"state": durum, "description": aciklama, "auto_inactive": false,
	})
}

// KontrolYaz kaydın commit'ine bitmiş bir check run yazar: başlık ve madde madde özet, yalnız izinli satırlar.
func (i *Istemci) KontrolYaz(ctx context.Context, sha, ad string, basarili bool, baslik rapor.Satir, satirlar []rapor.Satir) error {
	// Check run adı da public metindir: izinli değilse sabit ad.
	if rapor.Temiz(ad) != nil || ad == "" || strings.HasPrefix(ad, "-") {
		ad = "skylab-deployer"
	}
	sonuc := "failure"
	if basarili {
		sonuc = "success"
	}
	temiz := make([]rapor.Satir, 0, len(satirlar))
	for _, s := range satirlar {
		temiz = append(temiz, temizSatir(s))
	}
	return i.yaz(ctx, i.depoYolu()+"/check-runs", map[string]any{
		"name": ad, "head_sha": sha, "status": "completed", "conclusion": sonuc,
		"output": map[string]any{"title": rapor.DurumAciklamasi(temizSatir(baslik)), "summary": rapor.Ozet(temiz)},
	})
}
