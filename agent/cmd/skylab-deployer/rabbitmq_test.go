package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/kilit"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/rabbitmq"
)

// Motor varsayılan olarak yoktur; açılınca da ayar anahtarı olmadan yalnız planlar ve sandbox production'dan önce gelir.
func TestRabbitmqMotorlari(t *testing.T) {
	a := ayar{tofu: true, gunluk: "/var/lib/skylab-deployer/gunluk"}
	if l, err := rabbitmqMotorlari(a, kilit.Kapilar{}, nil, nil); err != nil || len(l) != 0 {
		t.Fatalf("varsayılan kapalı olmalı: %v, %v", l, err)
	}
	a.rabbitmq = "production,sandbox"
	l, err := rabbitmqMotorlari(a, kilit.Kapilar{}, nil, nil)
	if err != nil || len(l) != 2 || l[0].Ad() != "rabbitmq-sandbox" || l[1].Ad() != "rabbitmq-production" {
		t.Fatalf("önce sandbox: %v, %v", l, err)
	}
	for _, m := range l {
		if m := m.(*rabbitmq.Motor); m.Yaz || m.Kapi != nil || m.Durum != "/var/lib/skylab-deployer/rabbitmq" {
			t.Errorf("%s yalnız planlamalı ve durumu ajanın dizininde olmalı: %+v", m.Ad(), m.Durum)
		}
	}
	a.canliAyar = true
	l, _ = rabbitmqMotorlari(a, kilit.Kapilar{Birimler: birimler{{Ad: kilit.BirimYedek}}}, nil, nil)
	for _, m := range l {
		if m := m.(*rabbitmq.Motor); !m.Yaz || m.Kapi == nil || m.Kapi(t.Context()) == nil {
			t.Errorf("%s: ayar anahtarı yazmayı açmalı, koşan yedek kapıyı kapatmalı", m.Ad())
		}
	}
	// Ayar anahtarı açıkken verilmeyen ortam sessizce kaybolmaz: yerini kapalı motor tutar.
	for acik, bek := range map[string][2]bool{"": {true, true}, "sandbox": {false, true}, "production": {true, false}} {
		a.rabbitmq = acik
		l, err := rabbitmqMotorlari(a, kilit.Kapilar{}, nil, nil)
		if err != nil || len(l) != 2 || l[0].Ad() != "rabbitmq-sandbox" || l[1].Ad() != "rabbitmq-production" {
			t.Fatalf("%q: %v, %v", acik, l, err)
		}
		for i, m := range l {
			if _, kapali := m.(*rabbitmq.Kapali); kapali != bek[i] {
				t.Errorf("%q: %s kapalı %v", acik, m.Ad(), kapali)
			}
		}
	}
	for _, yanlis := range []string{"test", "sandbox,sandbox", "sandbox,", " sandbox"} {
		a.rabbitmq = yanlis
		if _, err := rabbitmqMotorlari(a, kilit.Kapilar{}, nil, nil); err == nil {
			t.Errorf("%q reddedilmeli", yanlis)
		}
	}
	a.rabbitmq, a.tofu = "sandbox", false
	if _, err := rabbitmqMotorlari(a, kilit.Kapilar{}, nil, nil); err == nil {
		t.Error("onaylı içeriği indiren motor kapalıyken açılmamalı")
	}
}

type birimler []kilit.Birim

func (b birimler) Etkin(context.Context) ([]kilit.Birim, error) { return b, nil }

func TestRabbitmqPlanKullanim(t *testing.T) {
	var cikti, hata bytes.Buffer
	for _, arg := range [][]string{nil, {"-ortam", "sandbox"}, {"-ortam", "sandbox", "-dizin", ".", "fazla"}, {"-yaz"}} {
		if k := rabbitmqPlan(arg, &cikti, &hata); k != 64 {
			t.Errorf("%v: çıkış %d, 64 olmalı", arg, k)
		}
	}
	if k := rabbitmqPlan([]string{"-ortam", "baska", "-dizin", "../../.."}, &cikti, &hata); k != 1 || !strings.Contains(hata.String(), "bilinmeyen ortam") {
		t.Errorf("bilinmeyen ortam reddedilmeli: %d %s", k, hata.String())
	}
	if cikti.Len() > 0 {
		t.Errorf("çıktı boş olmalı: %s", cikti.String())
	}
}
