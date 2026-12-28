package main

import (
	"context"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/ajan"
	"github.com/skylab-kulubu/skylab-infra/agent/fark"
	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/rabbitmq"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/sabitler"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

type platformDeposu interface {
	fark.Okuyucu
	DalBasi(ctx context.Context, dal string) (string, error)
}

// farkKaynaklari gece bakılan kaynaklardır. Bu ajanda açılmamış ya da henüz yazılmamış olanlar da listededir, "kapalı"
// görünürler: listede olmayan bir kaynağın farkına bakılmadığı anlaşılmazdı. sunucuAyarlari anahtarı kapalıysa nil'dir.
func farkKaynaklari(motorlar []motor.Motor, sunucuAyarlari fark.Olcer, gh platformDeposu, ic ajan.Icerik) []fark.Kaynak {
	girdi := func(ctx context.Context) (motor.Girdi, error) {
		sha, err := gh.DalBasi(ctx, politika.AnaDal)
		if err != nil {
			return motor.Girdi{}, err
		}
		dizin, err := ic.Hazirla(ctx, sha)
		return motor.Girdi{Commit: sha, Dizin: dizin}, err
	}
	var l []fark.Kaynak
	acik := map[string]bool{}
	for _, m := range motorlar {
		if _, var_ := m.(*rabbitmq.Kapali); var_ {
			continue // aşağıda "kapalı" satırı alır; ona bakmak için GitHub'a sorulmaz
		}
		kisalt := func(string) string { return "" }
		switch {
		case strings.HasPrefix(m.Ad(), "tofu-"):
			kisalt = fark.TofuAcik
		case strings.HasPrefix(m.Ad(), "rabbitmq-"):
			kisalt = fark.RabbitmqAcik
		}
		l = append(l, fark.Motor(m, girdi, kisalt))
		acik[m.Ad()] = true
	}
	kapali := func(ad, neden string) {
		if !acik[ad] {
			l = append(l, fark.KapaliKaynak(ad, neden))
		}
	}
	for _, k := range sabitler.Kokler {
		kapali(k.Motor(), "motor bu ajanda açık değil")
	}
	for _, o := range rabbitmq.Ortamlar {
		kapali(rabbitmq.Yeni(o).Ad(), "motor bu ajanda açık değil")
	}
	kapali("tofu-cloudflare", "ayarlar henüz depoda değil")
	if ic == nil {
		kapali("github-ayarlari", "depo içeriği bu ajanda açılmıyor")
		kapali("ansible", "depo içeriği bu ajanda açılmıyor")
	} else {
		l = append(l, fark.GitHub(gh, girdi))
		if sunucuAyarlari == nil {
			kapali("ansible", "anahtarı kapalı")
		} else {
			// Görev adları erişim ayarlarını anlatabilir; herkese açık issue'da yalnız kaynağın adı kalır.
			l = append(l, fark.Motor(sunucuAyarlari, girdi, func(string) string { return "" }))
		}
	}
	return append(l, fark.OpenBao(fark.OpenBaoYolu, time.Now), fark.Keycloak(fark.KeycloakYolu, time.Now))
}
