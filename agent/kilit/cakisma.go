package kilit

import (
	"context"
	"errors"
	"os/exec"
	"strings"
)

// Çakışma nedenleri: ajanın beklemesinin sabit, kısa adları (rapora aynen girer).
const (
	NedenRotasyon     = "openbao-rotasyonu"
	NedenYedek        = "gece-yedegi"
	NedenRotatorKilit = "rotator-kilidi"
	NedenSihirbaz     = "sihirbaz-birimi"
	NedenBakim        = "aylik-bakim"
	NedenOkunamadi    = "birimler-okunamadi"
	NedenOrtakKilit   = "ortak-kilit"
)

// Bilinen birimler.
const (
	BirimRotasyon = "openbao-rotate.service"
	BirimYedek    = "skylab-db-backup.service"
	// BakimOneki aylık bakım işinin birim adı önekidir (her ayın ilk pazartesi 22:00; işi bilet 29 ve 20 kurar).
	BakimOneki = "skylab-aylik-bakim"
	// SihirbazAciklamaOneki: kanonik sihirbaz kütüphanesi uzun adımları "SKY LAB <önek>: <adım>" açıklamalı geçici
	// systemd birimlerinde koşar (servis ya da geri alma zamanlayıcısı). Böyle bir birim etkinken bir sihirbaz sunucuya
	// yazıyor olabilir; ön plandaki sihirbaz ölse bile birim sürer.
	SihirbazAciklamaOneki = "SKY LAB "
	// AjanOneki ajanın kendisinin (skylab-deployer.service) ve yazan birimlerinin (skylab-deployer-<iş>.service)
	// önekidir; ajan kendi birimleri için beklemez. Salt okur birimler bu öneki almaz ve açıklamaları "SKY LAB " ile
	// başlamaz (sihirbazları boşuna bekletmesinler).
	AjanOneki = "skylab-deployer"
)

// Birim etkin bir systemd servisi ya da zamanlayıcısıdır.
type Birim struct {
	Ad       string
	Aciklama string
	Gecici   bool
}

// Systemd etkin birimleri okur. Komut verilmezse systemctl koşar (yalnız okur: list-units ve show).
type Systemd struct {
	Komut func(ctx context.Context, ad string, arg ...string) ([]byte, error)
}

func (s Systemd) koş(ctx context.Context, arg ...string) ([]byte, error) {
	if s.Komut != nil {
		return s.Komut(ctx, "systemctl", arg...)
	}
	return exec.CommandContext(ctx, "systemctl", arg...).Output()
}

// Etkin şu an etkin, başlayan ya da durmakta olan servis ve zamanlayıcı birimlerini verir. Zamanlayıcı: bazı
// sihirbazlar bağlantı koparsa ayarı kendiliğinden geri alan bir zamanlayıcı kurar; beklerken yalnız o etkindir.
func (s Systemd) Etkin(ctx context.Context) ([]Birim, error) {
	out, err := s.koş(ctx, "list-units", "--type=service,timer", "--state=active,activating,deactivating,reloading",
		"--plain", "--no-legend", "--no-pager", "--full")
	if err != nil {
		return nil, err
	}
	var birimler []Birim
	for satir := range strings.Lines(string(out)) {
		alan := strings.Fields(satir)
		if len(alan) == 0 {
			continue
		}
		if len(alan) < 5 {
			return nil, errors.New("systemctl eksik birim satırı döndürdü")
		}
		if !strings.HasSuffix(alan[0], ".service") && !strings.HasSuffix(alan[0], ".timer") {
			continue
		}
		switch alan[2] {
		case "active", "activating", "deactivating", "reloading":
		default:
			continue
		}
		// UNIT LOAD ACTIVE SUB sütunlarını atla, açıklamanın içindeki boşlukları koru.
		metin := strings.TrimSpace(satir)
		for _, sutun := range alan[:4] {
			metin = strings.TrimSpace(metin[len(sutun):])
		}
		b := Birim{Ad: alan[0], Aciklama: metin}
		if !strings.HasPrefix(b.Ad, AjanOneki) {
			if err := s.sihirbazDenetle(ctx, &b); err != nil {
				return nil, err
			}
		}
		birimler = append(birimler, b)
	}
	return birimler, nil
}

// SUB ile DESCRIPTION arasında JOB olabilir. Örneğin "stop" açıklamanın da ilk sözcüğü olabilir.
// İkisini ayırt etmek için gerçek açıklamayı sor. Liste bu sırada değiştiyse yazmaya başlama.
func (s Systemd) sihirbazDenetle(ctx context.Context, b *Birim) error {
	metin := b.Aciklama
	if !strings.HasPrefix(metin, SihirbazAciklamaOneki) && strings.Contains(metin, " "+SihirbazAciklamaOneki) {
		d, err := s.koş(ctx, "show", "--property=Description", "--value", "--", b.Ad)
		if err != nil {
			return err
		}
		b.Aciklama = strings.TrimSuffix(string(d), "\n")
		_, kalan, _ := strings.Cut(metin, " ")
		if b.Aciklama != metin && b.Aciklama != strings.TrimSpace(kalan) {
			return errors.New("systemctl açıklaması birim listesiyle uyuşmuyor")
		}
	}
	if !strings.HasPrefix(b.Aciklama, SihirbazAciklamaOneki) {
		return nil
	}
	g, err := s.koş(ctx, "show", "--property=Transient", "--value", "--", b.Ad)
	if err != nil {
		return err
	}
	switch strings.TrimSuffix(string(g), "\n") {
	case "yes":
		b.Gecici = true
	case "no":
	default:
		return errors.New("systemctl birimin geçici olup olmadığını bildirmedi")
	}
	return nil
}

// BirimOkuyucu etkin birimleri verir (Systemd; testte sahte).
type BirimOkuyucu interface {
	Etkin(ctx context.Context) ([]Birim, error)
}

// Kapilar sunucudaki çakışma kapılarıdır.
type Kapilar struct {
	Birimler BirimOkuyucu
	// ProcLocks ve RotatorKilidi testte değişir.
	ProcLocks     string
	RotatorKilidi string
}

// Karar kapıların sonucudur. Bekle doğruysa ajan yazmaya başlamaz; Nedenler sabit adlardır.
type Karar struct {
	Bekle    bool
	Nedenler []string
}

// Denetle o an koşan bir işin ajanı bekletip bekletmeyeceğini söyler. Birimler okunamazsa bekler (yazmak için emin
// olmak gerekir).
func (k Kapilar) Denetle(ctx context.Context) Karar {
	var kr Karar
	ekle := func(n string) {
		kr.Bekle = true
		for _, x := range kr.Nedenler {
			if x == n {
				return
			}
		}
		kr.Nedenler = append(kr.Nedenler, n)
	}
	birimler, err := k.Birimler.Etkin(ctx)
	if err != nil {
		ekle(NedenOkunamadi)
	}
	for _, b := range birimler {
		switch {
		case b.Ad == BirimRotasyon:
			ekle(NedenRotasyon)
		case b.Ad == BirimYedek:
			ekle(NedenYedek)
		case strings.HasPrefix(b.Ad, BakimOneki) && strings.HasSuffix(b.Ad, ".service"):
			// Bakımın zamanlayıcısı hep etkindir (sıradaki ayı bekler); yalnız işin kendisi koşarken beklenir.
			ekle(NedenBakim)
		case b.Gecici && strings.HasPrefix(b.Aciklama, SihirbazAciklamaOneki) && !strings.HasPrefix(b.Ad, AjanOneki):
			ekle(NedenSihirbaz)
		}
	}
	pl, rk := k.ProcLocks, k.RotatorKilidi
	if pl == "" {
		pl = ProcLocks
	}
	if rk == "" {
		rk = RotatorKilidi
	}
	if d := TutuluMu(rk, pl); d != Bos {
		ekle(NedenRotatorKilit)
	}
	return kr
}
