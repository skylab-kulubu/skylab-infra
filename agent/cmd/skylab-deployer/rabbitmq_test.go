package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/motor/rabbitmq"
)

// Motor varsayılan olarak yoktur; açılınca da yalnız planlar ve sandbox production'dan önce gelir.
func TestRabbitmqMotorlari(t *testing.T) {
	a := ayar{tofu: true, gunluk: "/var/lib/skylab-deployer/gunluk"}
	if l, err := rabbitmqMotorlari(a, nil); err != nil || len(l) != 0 {
		t.Fatalf("varsayılan kapalı olmalı: %v, %v", l, err)
	}
	a.rabbitmq = "production,sandbox"
	l, err := rabbitmqMotorlari(a, nil)
	if err != nil || len(l) != 2 || l[0].Ad() != "rabbitmq-sandbox" || l[1].Ad() != "rabbitmq-production" {
		t.Fatalf("önce sandbox: %v, %v", l, err)
	}
	for _, m := range l {
		if m := m.(*rabbitmq.Motor); m.Yaz || m.Kapi != nil || m.Durum != "/var/lib/skylab-deployer/rabbitmq" {
			t.Errorf("%s yalnız planlamalı ve durumu ajanın dizininde olmalı: %+v", m.Ad(), m.Durum)
		}
	}
	for _, yanlis := range []string{"test", "sandbox,sandbox", "sandbox,", " sandbox"} {
		a.rabbitmq = yanlis
		if _, err := rabbitmqMotorlari(a, nil); err == nil {
			t.Errorf("%q reddedilmeli", yanlis)
		}
	}
	a.rabbitmq, a.tofu = "sandbox", false
	if _, err := rabbitmqMotorlari(a, nil); err == nil {
		t.Error("onaylı içeriği indiren motor kapalıyken açılmamalı")
	}
}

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
