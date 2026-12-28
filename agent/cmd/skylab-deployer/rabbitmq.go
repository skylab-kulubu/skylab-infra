package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/skylab-kulubu/skylab-infra/agent/kilit"
	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/rabbitmq"
)

// rabbitmqYonetim broker'ın yönetim kullanıcılarının adlarıdır; depo herkese açık olduğu için yalnız sunucuda durur.
const rabbitmqYonetim = "/etc/skylab-infra/rabbitmq-yerel.json"

// rabbitmqMotorlari -rabbitmq ile verilen ortamların motorlarıdır; sandbox hep önce gelir. -canli-ayar yokken yalnız
// planlarlar. -canli-ayar varken verilmeyen ortamın yerini Kapali tutar: tanımı değişen ama uygulanmayan ortam planda ve
// sonuçta görünür.
func rabbitmqMotorlari(a ayar, kapilar kilit.Kapilar, sonDegisim rabbitmq.SonDegisim, gunluk func(string, ...any)) ([]motor.Motor, error) {
	var istenen []string
	if a.rabbitmq != "" {
		istenen = strings.Split(a.rabbitmq, ",")
	}
	if len(istenen) > 0 && !a.tofu {
		return nil, errors.New("-rabbitmq, -tofu kapalıyken çalışmaz")
	}
	var l []motor.Motor
	for _, o := range rabbitmq.Ortamlar {
		if i := slices.Index(istenen, o); i >= 0 {
			istenen = slices.Delete(istenen, i, i+1)
			m := rabbitmq.Yeni(o)
			m.Durum, m.YonetimDosyasi, m.Gunluk = filepath.Join(filepath.Dir(a.gunluk), "rabbitmq"), rabbitmqYonetim, gunluk
			if a.canliAyar {
				m.Yaz, m.Kapi = true, func(ctx context.Context) error {
					if k := kapilar.Denetle(ctx); k.Bekle {
						return errors.New(strings.Join(k.Nedenler, "; "))
					}
					return nil
				}
			}
			l = append(l, m)
		} else if a.canliAyar {
			l = append(l, &rabbitmq.Kapali{Ortam: o, SonDegisim: sonDegisim})
		}
	}
	if len(istenen) > 0 {
		return nil, errors.New("-rabbitmq yalnız sandbox ve production alır, her birini bir kez")
	}
	return l, nil
}

// rabbitmqPlan bir ortamın broker'ını verilen dizindeki tanımlarla karşılaştırır ve farkı yazar. Hiçbir şey yazmaz; servise,
// OpenBao'ya ve GitHub'a ihtiyacı yoktur. Çıkış: 0 fark yok, 3 eklenecek ya da silinecek nesne var, 1 motorun durduğu bir fark ya da hata.
func rabbitmqPlan(arg []string, cikti, hata io.Writer) int {
	fs := flag.NewFlagSet("rabbitmq-plan", flag.ContinueOnError)
	fs.SetOutput(hata)
	ortam := fs.String("ortam", "", "sandbox ya da production")
	dizin := fs.String("dizin", "", "içinde rabbitmq/ bulunan depo dizini")
	yonetim := fs.String("yonetim", rabbitmqYonetim, "yönetim kullanıcılarının adları")
	if err := fs.Parse(arg); err != nil || *dizin == "" || fs.NArg() > 0 {
		fmt.Fprintln(hata, "kullanım: skylab-deployer rabbitmq-plan -ortam sandbox|production -dizin <depo>")
		return 64
	}
	ctx, dur := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer dur()
	m := rabbitmq.Yeni(*ortam)
	m.YonetimDosyasi = *yonetim
	m.Gunluk = func(f string, a ...any) { fmt.Fprintf(hata, f+"\n", a...) }
	p, err := m.Planla(ctx, motor.Girdi{Dizin: *dizin})
	if err != nil {
		fmt.Fprintln(hata, "skylab-deployer:", err)
		return 1
	}
	for _, s := range p.Satirlar {
		fmt.Fprintln(cikti, s.Metin())
	}
	switch {
	case p.Durdu:
		return 1
	case !p.Bos:
		return 3
	}
	return 0
}
