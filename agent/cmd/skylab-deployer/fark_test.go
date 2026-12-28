package main

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/fark"
	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/rabbitmq"
)

// Bütün kaynaklar her zaman listededir; açık olmayan "kapalı" görünür ve hiçbir yere sorulmaz.
func TestFarkKaynaklari(t *testing.T) {
	hepsi := []string{"ansible", "github-ayarlari", "keycloak-eslemeler", "openbao-politika", "rabbitmq-production", "rabbitmq-sandbox",
		"tofu-cloudflare", "tofu-dokploy"}
	sordu := 0
	bas := func(context.Context, string) (string, error) { sordu++; return "", errors.New("yok") }
	for _, o := range []struct {
		motorlar []motor.Motor
		acik     string
	}{
		{nil, ""},
		{[]motor.Motor{&rabbitmq.Kapali{Ortam: rabbitmq.Production}}, ""},
		{[]motor.Motor{rabbitmq.Yeni(rabbitmq.Sandbox)}, "rabbitmq-sandbox"},
	} {
		sordu = 0
		var adlar []string
		for _, k := range farkKaynaklari(o.motorlar, bas, nil) {
			adlar = append(adlar, k.Ad)
			s, err := k.Bak(t.Context())
			if !k.KendiPostasi && (s.Durum == fark.Kapali) == (k.Ad == o.acik) || k.Ad == o.acik && err == nil {
				t.Errorf("%s: %+v %v", k.Ad, s, err)
			}
		}
		if (sordu == 1) != (o.acik != "") {
			t.Errorf("%q: main'in başı %d kez soruldu", o.acik, sordu)
		}
		slices.Sort(adlar)
		if !slices.Equal(adlar, hepsi) {
			t.Errorf("kaynaklar %q", adlar)
		}
	}
}
