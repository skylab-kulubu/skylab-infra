package ajan

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/gocisi"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/kilit"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

// sahteKosucu göç kabını açan parçadır; çağrıldığında girişin açık olduğunu denetler.
type sahteKosucu struct {
	s          *sahipDunya
	kos, topla func(ctx context.Context) error
	cagri      []string
}

func (k *sahteKosucu) Hazirla(context.Context, politika.Urun, string) error {
	if k.cagri = append(k.cagri, "hazirla"); k.s.durum.Acik() {
		k.s.t.Error("imaj çekilirken sahip girişi açık")
	}
	return nil
}

func (k *sahteKosucu) Kos(ctx context.Context, _ politika.Urun, _ string, g veritabani.SahipGirisi) error {
	if k.cagri = append(k.cagri, "kos"); !k.s.durum.Acik() || g.Rol != "skynotify_owner" {
		k.s.t.Errorf("giriş %+v, rol %q", k.s.durum, g.Rol)
	}
	if k.kos != nil {
		return k.kos(ctx)
	}
	return nil
}

func (k *sahteKosucu) Topla(ctx context.Context, _ politika.Urun) error {
	k.cagri = append(k.cagri, "topla")
	if k.topla != nil {
		return k.topla(ctx)
	}
	return nil
}

// giris SahipGirisiyle'nin döndüğüdür.
type girisIsi struct {
	*sahipDunya
	is func(ctx context.Context, is func(context.Context, veritabani.SahipGirisi) error) error
}

func (g girisIsi) SahipGirisiyle(ctx context.Context, _ string, is func(context.Context, veritabani.SahipGirisi) error) error {
	return g.is(ctx, is)
}

func yeniGocIsi(t *testing.T) (*sahipDunya, *sahteKosucu, gocIsi, politika.Urun) {
	t.Helper()
	s := yeniSahip(t)
	kl, err := kilit.Dene(s.a.OrtakKilit) // yayın akışı ortak kilidi tutarken çağırır
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kl.Birak() })
	k := &sahteKosucu{s: s}
	u, _ := politika.UrunBul(ayriAd)
	u.Veritabani.Duzen = politika.GocAyriIs
	return s, k, gocIsi{s.a, k}, u
}

// bekIs işin hatasını denetler: metin boşsa hata yoktur.
func bekIs(t *testing.T, err error, metin string, belirsiz bool) {
	t.Helper()
	var h *gocisi.Hata
	if metin == "" && err == nil {
		return
	}
	if !errors.As(err, &h) || h.Neden != metin || h.Belirsiz != belirsiz {
		t.Errorf("hata %v, beklenen %q (belirsiz %v)", err, metin, belirsiz)
	}
}

// Giriş yalnız kap koşarken açıktır; işin sonucu ile girişin sonucu ayrı söylenir.
func TestGocIsi(t *testing.T) {
	is := &gocisi.Hata{Neden: "göç komutu 1 koduyla bitti"}
	kosar := func(sonra error) func(context.Context, func(context.Context, veritabani.SahipGirisi) error) error {
		return func(ctx context.Context, f func(context.Context, veritabani.SahipGirisi) error) error {
			return errors.Join(f(ctx, veritabani.SahipGirisi{Rol: "skynotify_owner"}), sonra)
		}
	}
	acik := fmt.Errorf("x: %w", &veritabani.AcikKaldi{Neden: errors.New("Postgres: gizli ayrıntı")})
	for ad, tc := range map[string]struct {
		giris    func(context.Context, func(context.Context, veritabani.SahipGirisi) error) error
		kos      error
		metin    string
		belirsiz bool
		posta    int
	}{
		"tutar":                       {kosar(nil), nil, "", false, 0},
		"iş düşer":                    {kosar(nil), is, is.Neden, false, 0},
		"iş düşer, giriş kapatılamaz": {kosar(acik), is, is.Neden, false, 1},
		"iş tutar, giriş kapatılamaz": {kosar(acik), nil, "sahip girişi kapatılamadı", true, 1},
		"iş tutar, roller bozulmuş":   {kosar(&veritabani.RolSapmasi{}), nil, "göç işinden sonra veritabanının rolleri bozuk: " + (&veritabani.RolSapmasi{}).Kisa(), false, 0},
		"iş tutar, roller okunamıyor": {kosar(errors.New("Postgres: 57P03")), nil, "göç işinden sonra veritabanının rolleri denetlenemedi", true, 0},
		"giriş açılamaz": {func(context.Context, func(context.Context, veritabani.SahipGirisi) error) error {
			return errors.New("Postgres: 57P03")
		}, nil, "sahip girişi açılamadı", true, 0},
		"giriş açılamaz, açık kalmıştır": {func(context.Context, func(context.Context, veritabani.SahipGirisi) error) error { return acik }, nil, "sahip girişi kapatılamadı", true, 1},
	} {
		t.Run(ad, func(t *testing.T) {
			s, k, g, u := yeniGocIsi(t)
			s.durum.Giris = true // sahteKosucu.Kos bakar
			s.a.Sahip = girisIsi{s, tc.giris}
			k.kos = func(context.Context) error { return tc.kos }
			bekIs(t, g.Kos(t.Context(), u, hedef), tc.metin, tc.belirsiz)
			if len(s.postalar) != tc.posta || strings.Contains(s.cikti.String()+strings.Join(s.postalar, ""), "gizli ayrıntı") {
				t.Errorf("posta %v\n%s", s.postalar, s.cikti)
			}
		})
	}

	s, k, g, u := yeniGocIsi(t)
	if err := errors.Join(g.Hazirla(t.Context(), u, hedef), g.Kos(t.Context(), u, hedef)); err != nil {
		t.Fatal(err)
	}
	if strings.Join(k.cagri, " ") != "hazirla kos" || s.durum.Acik() || s.kapatma != 1 {
		t.Errorf("%v, giriş %+v", k.cagri, s.durum)
	}
	// Ürünün anahtarı kapalıysa giriş açılmaz, kap koşmaz.
	s.a.Canli.Urunler, k.cagri = nil, nil
	bekIs(t, g.Kos(t.Context(), u, hedef), "sahip girişi açılamadı", true)
	if k.cagri != nil || s.durum.Acik() {
		t.Errorf("%v", k.cagri)
	}
}

// Ajan iş sürerken ölmüş: aynı kap beklenir, giriş ondan sonra kapatılır. Ajan yeniden duruyorsa giriş kabındır, açık kalır.
func TestGocIsiTopla(t *testing.T) {
	is := &gocisi.Hata{Neden: "göç komutu 1 koduyla bitti"}
	for ad, tc := range map[string]struct {
		topla, kapat error
		metin        string
		belirsiz     bool
		posta        int
	}{
		"tutmuş":                         {nil, nil, "", false, 0},
		"düşmüş":                         {is, nil, is.Neden, false, 0},
		"tutmuş, giriş kapatılamıyor":    {nil, errors.New("Postgres: 57P03"), "sahip girişi kapatılamadı", true, 1},
		"düşmüş, giriş de kapatılamıyor": {is, errors.New("Postgres: 57P03"), is.Neden, false, 1},
	} {
		t.Run(ad, func(t *testing.T) {
			s, k, g, u := yeniGocIsi(t)
			s.durum, s.kapatHat = veritabani.SahipDurumu{Giris: true, Oturum: 1}, tc.kapat
			k.topla = func(context.Context) error {
				if s.kapatma != 0 {
					t.Error("giriş kap bitmeden kapatıldı")
				}
				return tc.topla
			}
			bekIs(t, g.Topla(t.Context(), u), tc.metin, tc.belirsiz)
			if s.kapatma != 1 || s.durum.Acik() != (tc.kapat != nil) || len(s.postalar) != tc.posta {
				t.Errorf("%d kapatma, giriş %+v, posta %v", s.kapatma, s.durum, s.postalar)
			}
		})
	}
	for ad, tc := range map[string]struct {
		kap     bool
		hata    error
		kapatma int
	}{
		"durdu, kap koşuyor":    {true, nil, 0},
		"durdu, kap okunamıyor": {false, errors.New("docker: HTTP 500"), 0},
		"durdu, kap bitmiş":     {false, nil, 1},
	} {
		t.Run(ad, func(t *testing.T) {
			s, k, g, u := yeniGocIsi(t)
			s.durum, s.kap, s.kapHata = veritabani.SahipDurumu{Giris: true, Oturum: 1}, tc.kap, tc.hata
			ctx, iptal := context.WithCancel(t.Context())
			k.topla = func(ctx context.Context) error { iptal(); return ctx.Err() }
			if err := g.Topla(ctx, u); !errors.Is(err, context.Canceled) || s.kapatma != tc.kapatma {
				t.Errorf("%v, %d kapatma", err, s.kapatma)
			}
		})
	}
}

// Göç işi tutmayan deneme yayın sayılmaz: kayıt sürer ve yayın yeniden denenir, üç denemede tutmazsa düşer.
func TestGocIsiTutmayanDeneme(t *testing.T) {
	for ad, tc := range map[string]struct {
		dusen int // işin düştüğü deneme sayısı
		alan  string
		kosan string
		son   func(neden string) string
	}{
		"ikincide tutuyor": {1, "@" + hedef, hedef, func(string) string { return basarili }},
		"hiç tutmuyor":     {3, "@" + onceki, onceki, func(neden string) string { return dustu(neden) }},
	} {
		t.Run(ad, func(t *testing.T) {
			g := yeniGocluUrun(t, "account-center", "0010", "0011")
			g.ayri = g.urun.Veritabani.Duzen == politika.GocAyriIs
			s := &sahipDunya{canliDunya: g.canliDunya}
			g.a.Sahip, g.a.GocKabi = s, func(context.Context, string) (bool, error) { return false, nil }
			n := 0
			g.a.Canli.GocIsi = &sahteKosucu{s: s, kos: func(context.Context) error {
				if n++; n <= tc.dusen {
					return &gocisi.Hata{Neden: "göç komutu 1 koduyla bitti"}
				}
				g.goc = g.sonra
				return nil
			}}
			g.tur()
			g.terfi()
			for i := 1; i <= tc.dusen; i++ {
				g.tur()
				k, b := g.kayit()
				if m, err := denemeler(k, adimIptal+g.urun.Ad); err != nil || m != i || urunSonucu(k, g.urun.Ad) != "" || i < baslamaDenemesi && b.Durum != gunluk.DurumSuruyor {
					t.Fatalf("%d. deneme: %d sayıldı, sonuç %q, kayıt %q, %v\n%s", i, m, urunSonucu(k, g.urun.Ad), b.Durum, err, g.cikti)
				}
			}
			g.tur()
			_, b := g.kayit()
			durum := gunluk.DurumBitti
			if tc.kosan == onceki {
				durum = gunluk.DurumKaldi
				if !strings.HasPrefix(b.Neden, "yayın 3 denemede başlamadı: göç komutu 1 koduyla bitti") {
					t.Errorf("neden %q", b.Neden)
				}
			}
			g.bek(durum, g.urun.Imaj+tc.alan, tc.kosan, terfiDurumu+" | "+tc.son(b.Neden))
		})
	}
}
