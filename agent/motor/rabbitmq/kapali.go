package rabbitmq

import (
	"context"
	"errors"

	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

// SonDegisim yolu en son değiştiren commit'i verir; arama commit'in kendisinden geriye doğrudur.
type SonDegisim func(ctx context.Context, commit, yol string) (string, error)

// Kapali ajanda açılmamış bir ortamın yerini tutar. Broker'a hiç bakmaz ve hiçbir şey uygulamaz; onaylayıcı ve sonucu
// okuyan, o ortamın tanımlarının uygulanmadığını görür. Commit tanımları değiştiriyorsa motor durmuş sayılır: iş başarılı
// bitmez.
type Kapali struct {
	Ortam      string
	SonDegisim SonDegisim
}

// Ad motorun adıdır.
func (k *Kapali) Ad() string { return Yeni(k.Ortam).Ad() }

// Planla commit'in tanımları değiştirip değiştirmediğine bakar.
func (k *Kapali) Planla(ctx context.Context, g motor.Girdi) (motor.Plan, error) {
	p := motor.Plan{Motor: k.Ad(), Ham: []byte("kapalı"), Bos: true, Kapali: true}
	for _, d := range tanimDosyalari {
		c, err := k.SonDegisim(ctx, g.Commit, Dizin+"/"+d)
		if err != nil {
			return motor.Plan{}, err
		}
		if c == g.Commit {
			p.Bos, p.Durdu = false, true
		}
	}
	s := rapor.Yeni("plan", k.Ad(), rapor.Atlandi, "kapalı; "+Dizin+"/ değişiklikleri uygulanmaz")
	if p.Durdu {
		s = rapor.Yeni("plan", k.Ad(), rapor.Kaldi, "kapalı; bu commit'in "+Dizin+"/ değişikliği uygulanmaz")
	}
	p.Satirlar = []rapor.Satir{s}
	return p, nil
}

// Uygula hiçbir zaman uygulamaz.
func (k *Kapali) Uygula(context.Context, motor.Girdi, motor.Plan) error {
	return errors.Join(motor.ErrDurdu, errors.New("motor kapalı"))
}

// Drift Planla ile aynıdır.
func (k *Kapali) Drift(ctx context.Context, g motor.Girdi) (motor.Plan, error) {
	return k.Planla(ctx, g)
}
