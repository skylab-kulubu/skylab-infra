package main

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/ajan"
	"github.com/skylab-kulubu/skylab-infra/agent/fark"
	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/ansible"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/rabbitmq"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

// sahteDepo sorulan yerleri sayar ve hiçbirine yanıt vermez.
type sahteDepo struct{ bas, oku int }

func (d *sahteDepo) DalBasi(context.Context, string) (string, error) {
	d.bas++
	return "", errors.New("yok")
}
func (d *sahteDepo) Oku(context.Context, string, any) error { d.oku++; return errors.New("yok") }

type sahteIcerik struct{}

func (sahteIcerik) Hazirla(context.Context, string) (string, error) { return "", errors.New("yok") }

// Bütün kaynaklar her zaman listededir; açık olmayan "kapalı" görünür ve hiçbir yere sorulmaz.
func TestFarkKaynaklari(t *testing.T) {
	hepsi := []string{"ansible", "github-ayarlari", "keycloak-eslemeler", "openbao-politika", "rabbitmq-production", "rabbitmq-sandbox",
		"tofu-cloudflare", "tofu-dokploy"}
	for _, o := range []struct {
		motorlar []motor.Motor
		sunucu   fark.Olcer
		icerik   ajan.Icerik
		acik     []string
	}{
		{nil, &ansible.Motor{}, nil, nil},
		{nil, &ansible.Motor{}, sahteIcerik{}, []string{"github-ayarlari", "ansible"}},
		{[]motor.Motor{&rabbitmq.Kapali{Ortam: rabbitmq.Production}}, nil, sahteIcerik{}, []string{"github-ayarlari"}},
		{[]motor.Motor{rabbitmq.Yeni(rabbitmq.Sandbox)}, nil, sahteIcerik{}, []string{"rabbitmq-sandbox", "github-ayarlari"}},
	} {
		d := &sahteDepo{}
		var adlar []string
		for _, k := range farkKaynaklari(o.motorlar, o.sunucu, d, o.icerik) {
			adlar = append(adlar, k.Ad)
			s, err := k.Bak(t.Context())
			if acik := slices.Contains(o.acik, k.Ad); !k.KendiPostasi && (s.Durum == fark.Kapali) == acik || acik && err == nil {
				t.Errorf("%s: %+v %v", k.Ad, s, err)
			}
		}
		if d.bas != len(o.acik) || d.oku != 0 {
			t.Errorf("%q: %+v", o.acik, d)
		}
		slices.Sort(adlar)
		if !slices.Equal(adlar, hepsi) {
			t.Errorf("kaynaklar %q", adlar)
		}
	}
}

type hazirDepo struct{ sahteDepo }

func (*hazirDepo) DalBasi(context.Context, string) (string, error) { return "abc", nil }

type hazirIcerik struct{}

func (hazirIcerik) Hazirla(context.Context, string) (string, error) { return "dizin", nil }

type farkliSunucu struct{}

func (farkliSunucu) Ad() string { return "ansible" }
func (farkliSunucu) Drift(context.Context, motor.Girdi) (motor.Plan, error) {
	return motor.Plan{Satirlar: []rapor.Satir{rapor.Yeni("plan", "ansible", rapor.Bilgi, "kuyruk eklenir: 1 fark")}}, nil
}

// Görev adı bir korumanın eksikliğini anlatabilir: postaya gider, herkese açık issue'ya gitmez.
func TestSunucuAyarlariIssueda(t *testing.T) {
	for _, k := range farkKaynaklari(nil, farkliSunucu{}, &hazirDepo{}, hazirIcerik{}) {
		if k.Ad != "ansible" {
			continue
		}
		s, err := k.Bak(t.Context())
		if err != nil || s.Durum != fark.Fark || len(s.Satirlar) != 1 || len(s.Acik) != 0 {
			t.Fatalf("%+v %v", s, err)
		}
		return
	}
	t.Fatal("ansible kaynağı yok")
}
