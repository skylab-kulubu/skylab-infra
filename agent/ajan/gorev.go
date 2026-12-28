package ajan

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/adim"
	"github.com/skylab-kulubu/skylab-infra/agent/gorev"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/kilit"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

// Onaylı tek seferlik görev tek adımda koşar: tanım onaylı commit'ten alınır, özeti onaylananla karşılaştırılır, ortak
// yayın kilidi altında bir kez koşulur, tanımda sayılan çıktıları yazılır.
//
// Yarıda kesilen betik kendiliğinden yeniden koşulmaz: ne kadarını yaptığı bilinmez. Teşhis hiçbir şey yazmadığı için
// yeniden koşabilir.

// Gorev görevleri koşan parçalardır. Canli'de nil ise görev anahtarı kapalıdır.
type Gorev struct {
	// Teshis onaylı sorguyu salt okur koşar (veritabani.Istemci.Teshis).
	Teshis func(ctx context.Context, veritabani, sorgu string) ([]string, error)
	Betik  BetikKosucu
	// Sir görevlere ayrılmış OpenBao yolundan bir sır okur.
	Sir func(ctx context.Context, ad string) (string, error)
}

// BetikKosucu görev betiğini yalıtımlı birimde koşar (gorev.Kosucu).
type BetikKosucu interface {
	Kos(ctx context.Context, id int64, t gorev.Tanim, dizin string, sirlar map[string]string) (gorev.Sonuc, error)
	Durdur(ctx context.Context) error
}

const (
	adimGorev = "gorev"
	adimCikti = "cikti-" // görevin yazdığı bir değer
)

// GorevDurdur ölen bir ajandan kalmış görev birimini durdurur. Ajan başlarken, ilk işinden önce çağrılır. Ortak kilit
// başka bir süreçteyse dokunmaz: birim, o an görev koşan ikinci bir ajan sürecinin olabilir. Artık birimse kaydı
// sürülürken, kilit alınınca durdurulur.
func (a *Ajan) GorevDurdur(ctx context.Context) {
	if a.Canli == nil || a.Canli.Gorev == nil {
		return
	}
	kl, err := kilit.Dene(a.OrtakKilit)
	if err != nil {
		a.tam("önceki görev birimine bakılmadı: %v", err)
		return
	}
	defer kl.Birak()
	if err := a.Canli.Gorev.Betik.Durdur(ctx); err != nil {
		a.tam("önceki görev birimi durdurulamadı: %v", err)
	}
}

func (a *Ajan) gorevAdimi(k *gunluk.Kayit, b gunluk.Bilgi) adim.Adim {
	return adim.Adim{Ad: adimGorev, Yazar: true,
		Kos: func(ctx context.Context) (string, error) {
			p, t, dizin, err := a.gorevTanimi(ctx, k, b)
			if err != nil {
				return "", err
			}
			return t.Ad, a.evre(ctx, k, b, adimGorev, func(ctx context.Context) error { return a.gorevKos(ctx, k, b, p, t, dizin) })
		},
		Kanit: func(context.Context) (bool, error) { return a.gecti(k, adimGorev) }}
}

// golgeGorevAdimi tanımı alır ve onaylananla karşılaştırır; koşmaz.
func (a *Ajan) golgeGorevAdimi(k *gunluk.Kayit, b gunluk.Bilgi) adim.Adim {
	return adim.Adim{Ad: adimGorev, Kos: func(ctx context.Context) (string, error) {
		_, t, _, err := a.gorevTanimi(ctx, k, b)
		if err != nil {
			return "", err
		}
		a.yaz(k.ID, rapor.Yeni(adimGorev, "", rapor.Gecti, t.Ad+" tanımı onaylananla aynı; canlı kipte koşulurdu"))
		return "tanım onaylananla aynı", nil
	}}
}

// gorevTanimi görevin planını, onaylı commit'teki tanımını ve dizinini verir.
func (a *Ajan) gorevTanimi(ctx context.Context, k *gunluk.Kayit, b gunluk.Bilgi) (*plan.Plan, gorev.Tanim, string, error) {
	dur := func(neden string) (*plan.Plan, gorev.Tanim, string, error) {
		a.yaz(k.ID, rapor.Yeni(adimGorev, "", rapor.Kaldi, neden))
		return nil, gorev.Tanim{}, "", &durma{neden}
	}
	ham, err := k.Plan()
	var p *plan.Plan
	if err == nil {
		p, err = plan.Ayristir(ham)
	}
	if err != nil {
		a.tam("[%d] plan: %v", k.ID, err)
		return dur("günlükteki plan okunamadı")
	}
	kok, err := a.icerikAl(ctx, k.ID, b, a.GorevIcerik, adimGorev)
	if err != nil {
		return nil, gorev.Tanim{}, "", err
	}
	kok = filepath.Join(kok, gorev.Dizin)
	t, err := gorev.Oku(kok, p.Gorev.Ad)
	switch {
	case err != nil:
		a.tam("[%d] %v", k.ID, err)
		return dur("görevin tanımı okunamadı ya da kurallara uymuyor")
	case t.Ozet != p.Gorev.Ozet:
		return dur("görevin tanımı onaylananla aynı değil")
	}
	return p, t, filepath.Join(kok, t.Ad), nil
}

// gorevKos görevi ortak kilit altında koşar ve çıktılarını günlüğe yazar.
func (a *Ajan) gorevKos(ctx context.Context, k *gunluk.Kayit, b gunluk.Bilgi, p *plan.Plan, t gorev.Tanim, dizin string) error {
	g := a.Canli.Gorev
	bitti, err := a.gecti(k, adimUrunSonuc+adimGorev)
	_, basladi, err2 := k.SonAdim(adimYazim + adimGorev)
	switch {
	case err != nil || err2 != nil:
		a.tam("[%d] günlük okunamadı: %v", k.ID, errors.Join(err, err2))
		return &durma{"günlük okunamadı"}
	case bitti: // ajan sonucu yazdıktan sonra, adımı kapatmadan öldü
		return nil
	}
	if t.Kip == gorev.Betik {
		if err := g.Betik.Durdur(ctx); err != nil {
			a.tam("[%d] görev birimi: %v", k.ID, err)
			return &durma{"önceki görev birimi durdurulamadı"}
		}
	}
	if basladi {
		return &durma{"görev yarıda kesildi, bir kısmı yapılmış olabilir; " + yeniKosu}
	}
	if !a.simdi().Before(p.SonGecerlilik) {
		return &durma{"planın süresi doldu"}
	}
	if err := a.yarimYayinYok(k.ID, b); err != nil {
		return err
	}
	// O an okunamayan bir kaynak görevi bir saat bekletebilir, sonra düşürür.
	okunamadi := func(neden string, err error) error {
		a.tam("[%d] %s: %v", k.ID, neden, err)
		if ctx.Err() == nil && a.simdi().Before(b.Alindi.Add(time.Hour)) {
			return &adim.Bekle{Neden: neden + "; yeniden denenecek"}
		}
		return &durma{neden}
	}

	var satirlar []string
	neden := ""
	if t.Kip == gorev.Teshis {
		satirlar, err = g.Teshis(ctx, t.Veritabani, t.Metin)
		if errors.Is(err, veritabani.ErrSorgu) {
			a.tam("[%d] teşhis: %v", k.ID, err)
			return &durma{"teşhis sorgusu hata verdi"}
		} else if errors.Is(err, veritabani.ErrTeshisRolu) {
			a.tam("[%d] %v", k.ID, err)
			return &durma{veritabani.ErrTeshisRolu.Error()}
		} else if err != nil {
			return okunamadi("teşhis sorgusu koşulamadı", err)
		}
	} else {
		sirlar := map[string]string{}
		for _, ad := range t.Sirlar {
			if sirlar[ad], err = g.Sir(ctx, ad); err != nil {
				return okunamadi("görevin sırrı okunamadı", err)
			}
		}
		if err := k.AdimYaz(adimYazim+adimGorev, gunluk.SonucBasladi, ""); err != nil {
			a.tam("[%d] günlüğe yazılamadı: %v", k.ID, err)
			return &durma{"günlük yazılamadı"}
		}
		s, err := g.Betik.Kos(ctx, k.ID, t, dizin, sirlar)
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			a.tam("[%d] betik: %v", k.ID, err)
			return &durma{"betik başlatılamadı"}
		case s.SureDoldu:
			neden = fmt.Sprintf("betik %d dakikada bitmedi ve durduruldu", t.SureDk)
		case s.Kod != 0:
			neden = fmt.Sprintf("betik %d koduyla bitti", s.Kod)
		}
		if s.Hata != "" {
			a.tam("[%d] betiğin hata metni:\n%s", k.ID, s.Hata)
		}
		satirlar = s.Satirlar
	}

	degerler, err := t.Degerler(satirlar)
	for _, d := range degerler {
		// Günlükteki değer check run'a da yazılır (GitHub'da herkese açık). Sorgunun verdiği sayı veritabanından gelir: yalnız
		// sunucudaki tam günlüğe yazılır, dışarıya önceden yazılmış sınıf adları çıkar.
		if t.Kip == gorev.Teshis && !t.Sinifli(d.Ad) {
			a.tam("[%d] çıktı %s: %s", k.ID, d.Ad, d.Deger)
			d.Deger = "sayı sunucudaki tam günlükte"
		}
		if err := k.AdimYaz(adimCikti+d.Ad, gunluk.SonucGecti, d.Deger); err != nil {
			a.tam("[%d] çıktı günlüğe yazılamadı: %v", k.ID, err)
			return &durma{"günlük yazılamadı"}
		}
		a.yaz(k.ID, rapor.Yeni("cikti", d.Ad, rapor.Bilgi, d.Deger))
	}
	switch {
	case neden != "":
		return &durma{neden + ", bir kısmı yapılmış olabilir; " + yeniKosu}
	case err != nil: // tanınmayan satır hiçbir yere yazılmaz: kişi ya da sır taşıyabilir
		return &durma{fmt.Sprintf("görev bitti ama çıktısı tanımına uymuyor (%d değerin %d tanesi geçerli)", len(t.Cikti), len(degerler))}
	}
	if err := k.AdimYaz(adimUrunSonuc+adimGorev, gunluk.SonucGecti, ""); err != nil {
		a.tam("[%d] sonuç günlüğe yazılamadı: %v", k.ID, err)
		return &durma{"günlük yazılamadı"}
	}
	return nil
}
