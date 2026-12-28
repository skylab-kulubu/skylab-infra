// Package motor, platform ayarlarını uygulayan motorların ortak arayüzüdür (Dokploy ve Cloudflare için OpenTofu,
// sunucu dosyaları için Ansible, RabbitMQ tanımları, Keycloak uzlaştırıcıları, OpenBao politika planı). Her motor
// agent/motor/<ad> paketinde yazılır ve aynı sözleşmeye uyar: önce plan (ne değişecek; hiçbir şey yazmaz), onaylayıcının
// onayından sonra aynı planın uygulanması, sonra plan boş olmalı; her gece drift (canlı, istenen durumdan sapmış mı).
// Sonraki biletler kendi motor paketinde çalışır; bu çekirdek dosyaya dokunan değişiklik aynı anda tek bilette olur.
package motor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

// Girdi motorun okuduğu istenen durumdur: platform deposunun onaylı commit'i, salt okur açılmış hali.
type Girdi struct {
	Commit string
	// Dizin commit'in salt okur açıldığı yerel dizin (çekirdek hazırlar).
	Dizin string
	// Onayli onaydan sonraki planlamada, onaylanan plandaki her motorun durmuş olup olmadığıdır; plan kaydında nil'dir.
	Onayli map[string]bool
}

// Plan bir motorun hesapladığı farktır.
type Plan struct {
	Motor string
	// Ham normalleştirilmiş plan: aynı canlı durum ve aynı istenen durum her zaman aynı baytları verir (değerler dahil).
	// Ajanın sunucusunda kalır; GitHub'a gitmez.
	Ham []byte
	// Satirlar plan özetinin public satırlarıdır (kaynak adı ve değişiklik türü; değer yok).
	Satirlar []rapor.Satir
	// Bos: değişiklik yok.
	Bos bool
	// Durdu: canlıda motorun kendi başına gidermeyeceği bir fark var; Satirlar nedenini söyler. Böyle bir plan uygulanmaz.
	// Hata değildir: aynı commit'in öteki motorlarının planı yine onaya gider.
	Durdu bool
	// Kapali: motor bu ajanda açılmamış; plan canlıya bakmadı, hiçbir şey uygulanmaz.
	Kapali bool
}

// ErrDurdu Uygula'nın hiçbir şey yazmadan durduğunu söyler (hatanın içinde sarılıdır). Başka her hata yazımın yarım
// kalmış olabileceği anlamına gelir.
var ErrDurdu = errors.New("motor durdu; hiçbir şey yazılmadı")

// Ozet planın sha256'sıdır (motor adı + boş mu, durdu mu + ham plan). Onaylanan plan ile onaydan sonra yeniden hesaplanan plan bu özetle
// karşılaştırılır; aynı değilse uygulanmaz (canlı arada değişti; yeni onay gerekir).
func (p Plan) Ozet() string {
	h := sha256.New()
	h.Write([]byte(p.Motor))
	h.Write([]byte{0})
	switch {
	case p.Durdu:
		h.Write([]byte{'k'})
	case p.Bos:
		h.Write([]byte{'b'})
	default:
		h.Write([]byte{'d'})
	}
	h.Write(p.Ham)
	return hex.EncodeToString(h.Sum(nil))
}

// Motor bir ayar motorudur.
type Motor interface {
	// Ad küçük harfli kısa addır (paket adıyla aynı).
	Ad() string
	// Planla istenen durumla canlıyı karşılaştırır; hiçbir şey yazmaz.
	Planla(ctx context.Context, g Girdi) (Plan, error)
	// Uygula onaylanmış planı uygular. Çağıran, hemen önce yeniden hesaplanan planın özetinin onaylananla aynı
	// olduğunu doğrulamıştır. Gölge kipte hiç çağrılmaz.
	Uygula(ctx context.Context, g Girdi, p Plan) error
	// Drift gece denetimidir: Planla ile aynı, yalnız okur; boş olmayan plan sapmadır.
	Drift(ctx context.Context, g Girdi) (Plan, error)
}

var (
	mu       sync.Mutex
	kayitlar = map[string]Motor{}
)

// Kaydet bir motoru kaydeder (motor paketlerinin init'inde). Aynı ad iki kez kaydedilemez.
func Kaydet(m Motor) error {
	mu.Lock()
	defer mu.Unlock()
	ad := m.Ad()
	if ad == "" || strings.ToLower(ad) != ad {
		return errors.New("motor adı küçük harf olmalı")
	}
	if _, var_ := kayitlar[ad]; var_ {
		return errors.New("motor iki kez kaydedildi: " + ad)
	}
	kayitlar[ad] = m
	return nil
}

// Motorlar kayıtlı motorlardır, ad sırasıyla.
func Motorlar() []Motor {
	mu.Lock()
	defer mu.Unlock()
	adlar := make([]string, 0, len(kayitlar))
	for a := range kayitlar {
		adlar = append(adlar, a)
	}
	slices.Sort(adlar)
	m := make([]Motor, 0, len(adlar))
	for _, a := range adlar {
		m = append(m, kayitlar[a])
	}
	return m
}

// BirlesikOzet bütün motorların planlarının tek özetidir (onay ekranına ve ayar kaydına giden plan özeti). Motor
// sırası ad sırasıdır; motor eklemek ya da çıkarmak özeti değiştirir.
func BirlesikOzet(planlar []Plan) string {
	p := slices.Clone(planlar)
	slices.SortFunc(p, func(a, b Plan) int { return strings.Compare(a.Motor, b.Motor) })
	h := sha256.New()
	for _, x := range p {
		h.Write([]byte(x.Ozet()))
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// HepsiniPlanla bütün kayıtlı motorların planını hesaplar. Bir motor düşerse hata döner (eksik plan onaya gitmez).
func HepsiniPlanla(ctx context.Context, motorlar []Motor, g Girdi) ([]Plan, error) {
	if len(motorlar) == 0 {
		// Hiç motor yokken "boş plan" onaylanmasın: onay bir şeye verilir.
		return nil, errors.New("kayıtlı motor yok")
	}
	var planlar []Plan
	for _, m := range motorlar {
		p, err := m.Planla(ctx, g)
		if err != nil {
			return nil, errors.Join(errors.New("motor "+m.Ad()+" planlayamadı"), err)
		}
		p.Motor = m.Ad()
		planlar = append(planlar, p)
	}
	return planlar, nil
}
