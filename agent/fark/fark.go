// Package fark, her sabah canlı ayarların depodaki istenen hâlden ayrılıp ayrılmadığını toplar. Ayar motorlarının yalnız
// salt okur yarısını (Drift) ve sunucudaki başka gece denetimlerinin sonuç dosyalarını okur; hiçbir ayarı düzeltmez.
//
// Fark bir kez postalanır ve platform deposunda tek issue olur; kapanınca issue da kapanır. Depo herkese açık olduğu için
// issue'da yalnız kaynağın ve değişen nesnenin adı durur. Okunamayan kaynak "fark yok" sayılmaz.
package fark

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

// Durum bir kaynağın o geceki durumudur.
type Durum int

const (
	// Okunamadi sıfır değerdir: doldurulmamış bir sonuç "fark yok" diye okunmasın.
	Okunamadi Durum = iota
	FarkYok
	Fark
	Kapali
)

// Sonuc bir kaynağın o geceki sonucudur.
type Sonuc struct {
	Durum Durum
	// Iz farkın kimliğidir: aynı fark her gece aynı izi verir.
	Iz string
	// Neden kaynağın neden kapalı olduğu ya da okunamadığıdır.
	Neden string
	// Satirlar postaya giden ayrıntıdır.
	Satirlar []rapor.Satir
	// Acik issue'ya yazılabilecek satırlardır. Boşsa issue yalnız kaynağın adını söyler.
	Acik []string
}

// Kaynak her gece bakılan bir yerdir.
type Kaynak struct {
	// Ad küçük harf, rakam ve "-" taşır; issue başlığında ve günlükte görünür, sonradan değişmez.
	Ad string
	// KendiPostasi: kaynağın kendi gece denetimi zaten posta gönderiyor.
	KendiPostasi bool
	Bak          func(ctx context.Context) (Sonuc, error)
}

// KapaliKaynak henüz bakılamayan bir kaynağın yerini tutar: listede görünür, hata sayılmaz.
func KapaliKaynak(ad, neden string) Kaynak {
	return Kaynak{Ad: ad, Bak: func(context.Context) (Sonuc, error) { return Sonuc{Durum: Kapali, Neden: neden}, nil }}
}

func (s Sonuc) satir(ad string) rapor.Satir {
	switch s.Durum {
	case FarkYok:
		return rapor.Yeni("fark", ad, rapor.Gecti, "fark yok")
	case Fark:
		return rapor.Yeni("fark", ad, rapor.Kaldi, "canlı ayar istenen hâlden farklı")
	case Kapali:
		return rapor.Yeni("fark", ad, rapor.Atlandi, "kapalı: "+s.Neden)
	}
	return rapor.Yeni("fark", ad, rapor.Bekle, "okunamadı: "+s.Neden)
}

// Defter platform deposundaki issue'lardır.
type Defter interface {
	// AcikIssuelar ajanın açtığı açık issue'lardır (başlık → numara).
	AcikIssuelar(ctx context.Context) (map[string]int64, error)
	// IssueYaz issue'nun metnini yazar; numara 0 ise yeni issue açar.
	IssueYaz(ctx context.Context, no int64, baslik string, satirlar []string) error
	IssueKapat(ctx context.Context, no int64) error
}

const (
	// Toplama 07.00'de başlar: gece işleri (yedek 02.20, parola değişimi 03.30, politika denetimi 04.40, Keycloak denetimi
	// 06.00) o saate kadar biter.
	baslama = 7
	// Öğlene kadar sunucunun boş olması beklenir ve düşen tur saat başı yenilenir. Öğleden sonra beklenmez: takılı kalmış
	// bir kayıt denetimi sessizce kapatmasın.
	ogle         = 12
	kaynakSuresi = 10 * time.Minute
	// Okunamayan kaynağın issue'su olmadığı için postası haftada bir yinelenir (bir saat pay).
	hatirlatma = 7*24*time.Hour - time.Hour
)

// İstanbul bütün yıl UTC+3'tür; sunucuda saat dilimi verisi gerekmez.
var istanbul = time.FixedZone("Europe/Istanbul", 3*60*60)

// kayit bir kaynağın önceki turdan kalan izidir.
type kayit struct {
	// Postalanan son postalanan farkın izidir; IssueIz issue'ya yazılanın.
	Postalanan string `json:"postalanan,omitempty"`
	IssueIz    string `json:"issue_iz,omitempty"`
	// Okunamayan kaynağın okunamadığının son postalandığı andır.
	Okunamayan time.Time `json:"okunamayan,omitzero"`
	Kapali     bool      `json:"kapali,omitempty"`
}

type durum struct {
	Sonraki   time.Time        `json:"sonraki"`
	Kaynaklar map[string]kayit `json:"kaynaklar"`
}

// Toplayici gece farkını toplar. Alanları ilk Tur'dan sonra değişmez; Tur tek iş parçasından çağrılır.
type Toplayici struct {
	Dosya     string
	Kaynaklar []Kaynak
	Posta     rapor.Uyari
	// Defter nil ise issue yazılmaz.
	Defter Defter
	// Mesgul sunucuda ölçümü bozabilecek bir iş (yedek, sihirbaz) koşup koşmadığıdır.
	Mesgul  func(ctx context.Context) bool
	Yaz     func(...rapor.Satir)
	Ayrinti func(bicim string, a ...any)
	Saat    func() time.Time

	d     *durum
	olcum chan []Sonuc
	bozuk bool
}

// Tur ajanın döngüsünün her turunda çağrılır ve beklemez: ölçüm ayrı iş parçasında koşar. isVar o turda bir kaydın
// işlendiğidir; ölçüm o sırada başlamaz, sürüyorsa sonucu atılır (yarım yayın fark gibi görünür).
func (t *Toplayici) Tur(ctx context.Context, isVar bool) {
	simdi := t.Saat()
	saat := simdi.In(istanbul).Hour()
	mesgul := func() bool { return saat < ogle && (isVar || t.Mesgul(ctx)) }
	if t.olcum != nil {
		t.bozuk = t.bozuk || mesgul()
		select {
		case l := <-t.olcum:
			t.olcum = nil
			if t.bozuk || !t.isle(ctx, l) {
				t.d.Sonraki = yenidenDene(simdi)
			} else {
				t.d.Sonraki = sonrakiSabah(simdi)
			}
			t.sakla()
		default:
		}
		return
	}
	if t.d == nil {
		t.oku()
	}
	if t.d.Sonraki.IsZero() {
		t.d.Sonraki = sonrakiSabah(simdi)
		t.sakla()
	}
	// Dün gece kapalı kalan ajan gece işlerinin ortasında açılırsa sabahı bekler.
	if saat < baslama || simdi.Before(t.d.Sonraki) || mesgul() {
		return
	}
	kanal := make(chan []Sonuc, 1)
	t.olcum, t.bozuk = kanal, false
	go func() { kanal <- t.Olc(ctx) }()
}

func sonrakiSabah(t time.Time) time.Time {
	y := t.In(istanbul)
	s := time.Date(y.Year(), y.Month(), y.Day(), baslama, 0, 0, 0, istanbul)
	if !s.After(t) {
		s = s.AddDate(0, 0, 1)
	}
	return s
}

func yenidenDene(t time.Time) time.Time {
	if s := t.Add(time.Hour); s.In(istanbul).Hour() < ogle {
		return s
	}
	return sonrakiSabah(t)
}

// Olc bütün kaynaklara sırayla bakar; sonuçlar Kaynaklar'ın sırasındadır. Hiçbir şey yazmaz.
func (t *Toplayici) Olc(ctx context.Context) []Sonuc {
	l := make([]Sonuc, len(t.Kaynaklar))
	for i, k := range t.Kaynaklar {
		c, iptal := context.WithTimeout(ctx, kaynakSuresi)
		s, err := k.Bak(c)
		iptal()
		if err != nil {
			t.Ayrinti("gece farkı %s: %v", k.Ad, err)
			s = Sonuc{Neden: "ayrıntı sunucu günlüğünde"}
		}
		l[i] = s
		t.Yaz(append([]rapor.Satir{s.satir(k.Ad)}, s.Satirlar...)...)
	}
	return l
}

// isle sonuçları postaya ve issue'lara çevirir. İkisinden biri yazılamazsa false döner; o kısım yeniden denenir.
func (t *Toplayici) isle(ctx context.Context, sonuclar []Sonuc) bool {
	simdi := t.Saat()
	yeniler := map[string]kayit{}
	var adlar []string
	var bas, kalan []rapor.Satir
	for i, k := range t.Kaynaklar {
		s := sonuclar[i]
		e, bilinen := t.d.Kaynaklar[k.Ad]
		y, haber := kayit{IssueIz: e.IssueIz}, false
		switch s.Durum {
		case FarkYok:
		case Fark:
			haber = !k.KendiPostasi && e.Postalanan != s.Iz
			y.Postalanan = s.Iz
		case Kapali:
			// İlk kez görülen kaynağın kapalı olması haber değildir; açık bir kaynağın kapanması haberdir.
			haber = bilinen && !e.Kapali
			y.Postalanan, y.Kapali = e.Postalanan, true
		default:
			haber = !k.KendiPostasi && simdi.Sub(e.Okunamayan) >= hatirlatma
			y.Postalanan, y.Okunamayan = e.Postalanan, e.Okunamayan
			if haber {
				y.Okunamayan = simdi
			}
		}
		yeniler[k.Ad] = y
		if haber {
			adlar = append(adlar, k.Ad)
			bas = append(append(bas, s.satir(k.Ad)), s.Satirlar...)
		} else {
			kalan = append(kalan, s.satir(k.Ad))
		}
	}
	tamam := true
	if len(bas) > 0 {
		konu := "Gece farkı: " + strings.Join(adlar, ", ")
		if len(adlar) > 3 {
			konu = fmt.Sprintf("Gece farkı: %d kaynak", len(adlar))
		}
		c, iptal := context.WithTimeout(ctx, 2*time.Minute)
		defer iptal()
		if err := t.Posta.Gonder(c, konu, append(bas, kalan...)); err != nil {
			t.Ayrinti("gece farkı postası gönderilemedi: %v", err)
			tamam = false
		}
	}
	if tamam {
		t.d.Kaynaklar = yeniler
	}
	return t.issuelar(ctx, sonuclar) && tamam
}

// issuelar her fark için tek issue tutar. Elle kapatılan issue, fark değişmedikçe yeniden açılmaz.
func (t *Toplayici) issuelar(ctx context.Context, sonuclar []Sonuc) bool {
	if t.Defter == nil {
		return true
	}
	acik, err := t.Defter.AcikIssuelar(ctx)
	if err != nil {
		t.Ayrinti("gece farkı issue'ları okunamadı: %v", err)
		return false
	}
	tamam := true
	for i, k := range t.Kaynaklar {
		s, y := sonuclar[i], t.d.Kaynaklar[k.Ad]
		baslik := "Gece farkı: " + k.Ad
		no, var_ := acik[baslik]
		switch {
		case s.Durum == Fark && y.IssueIz != s.Iz:
			err, y.IssueIz = t.Defter.IssueYaz(ctx, no, baslik, govde(s)), s.Iz
		case s.Durum == FarkYok && var_:
			err, y.IssueIz = t.Defter.IssueKapat(ctx, no), ""
		case s.Durum == FarkYok:
			err, y.IssueIz = nil, ""
		default:
			continue
		}
		if err != nil {
			t.Ayrinti("gece farkı %s: issue yazılamadı: %v", k.Ad, err)
			tamam = false
			continue
		}
		t.d.Kaynaklar[k.Ad] = y
	}
	return tamam
}

func govde(s Sonuc) []string {
	l := []string{
		"Canlı ayar, depodaki istenen hâlden farklı. Ya birleşmiş bir değişiklik henüz uygulanmadı ya da canlı ayar dışarıdan değişti.",
		"",
	}
	for _, a := range s.Acik {
		l = append(l, "- "+a)
	}
	if len(s.Acik) > 0 {
		l = append(l, "")
	}
	return append(l, "Ayrıntı yalnız işletme kayıtlarında durur. Fark kendiliğinden düzeltilmez; kapanınca bu issue da kapanır.")
}

// oku durum dosyasını okur. Dosya bozuksa baştan başlanır: en kötüsü aynı farkın bir kez daha postalanmasıdır.
func (t *Toplayici) oku() {
	t.d = &durum{}
	b, err := os.ReadFile(t.Dosya)
	if err == nil {
		err = json.Unmarshal(b, t.d)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Ayrinti("gece farkının durum dosyası okunamadı: %v", err)
		t.d = &durum{}
	}
	if t.d.Kaynaklar == nil {
		t.d.Kaynaklar = map[string]kayit{}
	}
}

func (t *Toplayici) sakla() {
	if err := yazAtomik(t.Dosya, t.d); err != nil {
		t.Ayrinti("gece farkının durum dosyası yazılamadı: %v", err)
	}
}

func yazAtomik(yol string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(yol), "."+filepath.Base(yol)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(b); err != nil {
		return errors.Join(err, f.Close())
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return fmt.Errorf("durum dosyası: %w", err)
	}
	return os.Rename(f.Name(), yol)
}
