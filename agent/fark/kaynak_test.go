package fark

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

// sahteMotor yalnız Drift'e izin verir: toplayıcı plan ya da uygulama yolunu kullanmamalı.
type sahteMotor struct {
	motor.Motor
	plan motor.Plan
	hata error
}

func (sahteMotor) Ad() string { return "rabbitmq-sandbox" }

func (m sahteMotor) Drift(_ context.Context, g motor.Girdi) (motor.Plan, error) {
	if g.Commit != "c" || g.Dizin != "d" {
		return motor.Plan{}, errors.New("girdi yanlış")
	}
	return m.plan, m.hata
}

func TestMotorKaynagi(t *testing.T) {
	girdi := func(context.Context) (motor.Girdi, error) { return motor.Girdi{Commit: "c", Dizin: "d"}, nil }
	satirlar := []rapor.Satir{
		{Ileti: "motor durdu; aşağıdakilerin hiçbiri uygulanmaz"}, {Ileti: "tanımda olmayan kullanıcı: 1"},
		{Ileti: "tanımda olmayan kuyruk: 2"}, {Ileti: "kuyruk eklenir: deneme"}, {Ileti: "forms: servis girişinin yönetim etiketi var"},
		{Ileti: "izin genişler: forms; yeni yazdığı: x; yeni okuduğu: y"},
	}
	for _, o := range []struct {
		plan  motor.Plan
		hata  error
		durum Durum
	}{
		{motor.Plan{Bos: true}, nil, FarkYok},
		{motor.Plan{Bos: true, Kapali: true}, nil, Kapali},
		{motor.Plan{Durdu: true, Kapali: true}, nil, Kapali},
		{motor.Plan{Satirlar: satirlar}, nil, Fark},
		{motor.Plan{Bos: true, Durdu: true, Satirlar: satirlar}, nil, Fark},
		{motor.Plan{Bos: true, Satirlar: []rapor.Satir{{Sonuc: rapor.Gecti, Ileti: "değişiklik yok"}}}, nil, FarkYok},
		{motor.Plan{}, errors.New("düştü"), Okunamadi},
	} {
		s, err := Motor(sahteMotor{plan: o.plan, hata: o.hata}, girdi, RabbitmqAcik).Bak(t.Context())
		if s.Durum != o.durum || (err != nil) != (o.hata != nil) {
			t.Errorf("%+v: %+v %v", o.plan, s, err)
		}
		if o.durum == Fark && (s.Iz == "" || len(s.Satirlar) != len(satirlar) ||
			!slices.Equal(s.Acik, []string{"tanımda olmayan kuyruk: 2", "kuyruk eklenir: deneme"})) {
			t.Errorf("fark %+v", s)
		}
	}
	// Canlıdan silinen servis girişini motor "bekliyor" diye yazar ve planı boş bırakır; liste değişince iz de değişir.
	izler := map[string]bool{}
	for _, bekleyen := range []string{"core (a)", "core (a), core (b)"} {
		for _, bos := range []bool{true, false} {
			s, err := Motor(sahteMotor{plan: motor.Plan{Bos: bos, Satirlar: []rapor.Satir{{Sonuc: rapor.Bekle, Ileti: "giriş bekliyor: " + bekleyen}}}},
				girdi, RabbitmqAcik).Bak(t.Context())
			if err != nil || s.Durum != Fark || len(s.Satirlar) != 1 || s.Acik != nil {
				t.Errorf("bekleyen giriş: %+v %v", s, err)
			}
			izler[s.Iz] = true
		}
	}
	if len(izler) != 4 {
		t.Errorf("izler ayrışmıyor: %v", izler)
	}
	dusen := func(context.Context) (motor.Girdi, error) { return motor.Girdi{}, errors.New("GitHub yok") }
	if _, err := Motor(sahteMotor{}, dusen, RabbitmqAcik).Bak(t.Context()); err == nil {
		t.Error("içerik alınamadı ama hata yok")
	}
}

func TestTofuAcik(t *testing.T) {
	for ileti, bek := range map[string]string{
		"dokploy_application skymail_frontend: güncelle (env, title)":                 "dokploy_application skymail_frontend: güncelle",
		"module web dokploy_domain ana (dizinli): sil ve yeniden kur (host)":          "module web dokploy_domain ana (dizinli): sil ve yeniden kur",
		"dokploy_mount x: içe aktar; OpenTofu dışında değişmişti, plan geri alabilir": "dokploy_mount x: içe aktar",
		rapor.GizliIleti:       "",
		"ve 3 kaynak daha":     "",
		"değişiklik yok (env)": "",
	} {
		if a := TofuAcik(ileti); a != bek {
			t.Errorf("%q → %q, beklenen %q", ileti, a, bek)
		}
	}
}

func TestRabbitmqAcik(t *testing.T) {
	for ileti, acik := range map[string]bool{
		"exchange eklenir: olaylar": true, "bağ silinir: a → b": true, "policy: x": true, "tanımda olmayan kuyruk: 2": true,
		"exchange (a): servis girişinin yönetim etiketi var": false, "kuyruklar": false, "izin genişler: forms": false,
	} {
		if (RabbitmqAcik(ileti) == ileti) != acik || !acik && RabbitmqAcik(ileti) != "" {
			t.Errorf("%q → %q", ileti, RabbitmqAcik(ileti))
		}
	}
}

func TestDosyaKaynaklari(t *testing.T) {
	simdi := time.Date(2026, 12, 29, 4, 0, 0, 0, time.UTC)
	saat := func() time.Time { return simdi }
	bu, dun := simdi.Add(-2*time.Hour), simdi.Add(-26*time.Hour)
	iz := strings.Repeat("ab", 32)
	bao := func(z time.Time, s string) string { return z.Format("2006-01-02T15:04:05Z") + " " + s + "\n" }
	kc := func(z time.Time, rc, fp string) string {
		return fmt.Sprintf("LAST_MAIL=1\nLAST_OK=%d\nFP=%s\nLAST_RC=%s\nOZET=x, alarm=2\n", z.Unix(), fp, rc)
	}
	for _, o := range []struct {
		ad    string
		kur   func(string, func() time.Time) Kaynak
		metin string
		durum Durum
	}{
		{"bao tamam", OpenBao, bao(bu, "TAMAM 12"), FarkYok},
		{"bao fark", OpenBao, bao(bu, "FARK 2"), Fark},
		{"bao eski", OpenBao, bao(dun, "TAMAM 12"), Okunamadi},
		{"bao gelecek", OpenBao, bao(simdi.Add(48*time.Hour), "TAMAM 12"), Okunamadi},
		{"bao bozuk", OpenBao, "TAMAM\n", Okunamadi},
		{"bao saat", OpenBao, "dün TAMAM 3\n", Okunamadi},
		{"bao boş", OpenBao, "", Okunamadi},
		{"keycloak tamam", Keycloak, kc(bu, "0", ""), FarkYok},
		{"keycloak fark", Keycloak, kc(bu, "1", iz), Fark},
		{"keycloak izsiz", Keycloak, kc(bu, "1", ""), Okunamadi},
		{"keycloak ölçülemedi", Keycloak, kc(bu, "2", iz), Okunamadi},
		{"keycloak eski", Keycloak, kc(dun, "0", ""), Okunamadi},
		{"keycloak hiç", Keycloak, "LAST_RC=2\n", Okunamadi},
	} {
		yol := filepath.Join(t.TempDir(), "son")
		if err := os.WriteFile(yol, []byte(o.metin), 0o600); err != nil {
			t.Fatal(err)
		}
		k := o.kur(yol, saat)
		s, err := k.Bak(t.Context())
		if s.Durum != o.durum || (err != nil) != (o.durum == Okunamadi) || (s.Durum == Fark) != (s.Iz != "") || !k.KendiPostasi {
			t.Errorf("%s: %+v %v", o.ad, s, err)
		}
	}
	// Denetim kurulu değilse kapalıdır; kurulu ama sonucu yoksa okunamadı.
	d := t.TempDir()
	if s, err := OpenBao(filepath.Join(d, "yok", "son"), saat).Bak(t.Context()); err != nil || s.Durum != Kapali {
		t.Errorf("kurulu değil: %+v %v", s, err)
	}
	if s, err := Keycloak(filepath.Join(d, "son"), saat).Bak(t.Context()); err == nil || s.Durum != Okunamadi {
		t.Errorf("sonuçsuz: %+v %v", s, err)
	}
}
