package ajan

import "context"

// farkTopla gece farkı toplayıcısına sıra verir. Kayıt işlenirken canlı ayar ara bir hâldedir: toplayıcı ölçümünü o
// sırada başlatmaz, sürüyorsa atar.
func (a *Ajan) farkTopla(ctx context.Context, islenen []int64) {
	if a.Fark == nil {
		return
	}
	suren, err := a.Gunluk.Suren()
	a.Fark.Tur(ctx, len(islenen) > 0, err != nil || len(suren) > 0)
}
