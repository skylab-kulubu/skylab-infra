package sunucu

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

// satirli, göç aracı göç başına satır tutan bir üründür: eski ve son production'da, yeni1 ve yeni2 yayının göçleri.
type satirli struct {
	u                              politika.Urun
	eski, son, yeni1, yeni2, yasak string
}

func satirliUrunler(t *testing.T) []satirli {
	t.Helper()
	core, _ := politika.UrunBul("core-backend")
	hesap, _ := politika.UrunBul("account-center")
	if core.Veritabani.Duzen != politika.GocAcilista || hesap.Veritabani.Duzen != politika.GocAyriIs {
		t.Fatal(core.Veritabani, hesap.Veritabani)
	}
	return []satirli{{core, "20261226030000", son0, goc1, goc2, yasak1}, {hesap, "0009", "0010", "0011", "0012", "0013"}}
}

func (x satirli) plan() plan.Urun {
	return plan.Urun{Gocler: &plan.Gocler{ProductionSon: x.son, Onceki: []string{x.eski, x.son}, OncekiAcilir: true,
		Yeni:  []plan.Goc{{Surum: x.yeni1, Kilit: []string{"mail_queue"}, Dogrulama: x.yeni1}, {Surum: x.yeni2, Kilit: []string{"mail_queue"}, Dogrulama: x.yeni2}},
		Yasak: []plan.YasakGoc{{Surum: x.yasak, Dogrulama: x.yasak}}}}
}

// kayit verilen sürümlerin kayıtlı ve nesnelerinin yerinde olduğu veritabanıdır.
func (x satirli) kayit(surumler ...string) *sahteGoc {
	s := iyiGoc()
	s.ad = x.u.Veritabani.Ad
	k := veritabani.GocKaydi{Uygulanan: append([]string{}, surumler...)}
	for _, v := range surumler {
		s.var_[v], k.Surum = true, v
	}
	s.kayitlar = []veritabani.GocKaydi{k}
	return s
}

// Göç başına satır tutan araç kayıtta olmayan her göçü uygular. Kayıt küme olarak karşılaştırılır: son sürümü doğru görünen
// bir kayıtta eksik kalan göç ne yayından önce ne sonra gözden kaçar.
func TestSatirKaydiKapilari(t *testing.T) {
	for _, x := range satirliUrunler(t) {
		u := x.u
		for ad, d := range map[string]struct {
			kayit         []string
			boz           func(s *sahteGoc, p *plan.Gocler)
			gecti, gecici bool
			metin         string
			sonraGecti    bool
			sonraMetin    string
		}{
			"göçler bekliyor": {[]string{x.eski, x.son}, nil, true, false, "0 göç yerinde, 2 göç bekliyor, 1 yasak göç yok",
				false, "göç " + x.yeni1 + " kayıtta yok; yayının 2 göçü uygulanmamış"},
			"ilki önceki denemede uygulanmış": {[]string{x.eski, x.son, x.yeni1}, nil, true, false, "farklı; plan bu sürümü biliyor",
				false, "göç " + x.yeni2 + " kayıtta yok; yayının 1 göçü uygulanmamış"},
			"hepsi uygulanmış": {[]string{x.eski, x.son, x.yeni1, x.yeni2}, nil, true, false, "uygulanacak göç yok",
				true, "2 göç yerinde, 0 göç bekliyor, 1 yasak göç yok"},
			"aralarında boşluk": {[]string{x.eski, x.son, x.yeni2}, nil, true, false, "göç " + x.yeni1 + " kayıtta atlanmış; araç onu da uygular",
				false, "göç " + x.yeni1 + " kayıtta yok; yayının 1 göçü uygulanmamış"},
			"eski bir göç kayıtsız": {[]string{x.son, x.yeni1, x.yeni2}, nil, false, false, "göç " + x.eski + " kayıtta yok",
				false, "göç kaydı plana uymuyor: göç " + x.eski},
			"kayıtta planda olmayan göç": {[]string{x.eski, x.son, x.yeni1, x.yeni2, x.yasak}, func(_ *sahteGoc, p *plan.Gocler) { p.Yasak = nil }, false, false, "planda yok",
				false, "göç kaydı plana uymuyor: "},
			"kayıt boş":     {nil, nil, false, false, "kayıtta yok", false, "göç kaydı plana uymuyor: "},
			"kilit tutulu":  {[]string{x.eski, x.son}, func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].KilitTutan = 1 }, false, true, "göç sürüyor", false, "göç sürüyor"},
			"okunamıyor":    {[]string{x.eski, x.son}, func(s *sahteGoc, _ *plan.Gocler) { s.hata["kayit"] = errors.New("Postgres: 42703 column") }, false, true, "Postgres 42703", false, "Postgres 42703"},
			"nesnesi eksik": {[]string{x.eski, x.son, x.yeni1, x.yeni2}, func(s *sahteGoc, _ *plan.Gocler) { s.var_[x.yeni1] = false }, false, false, "nesneleri yerinde değil", false, "nesneleri yerinde değil"},
		} {
			t.Run(u.Ad+"/"+ad, func(t *testing.T) {
				s, p := x.kayit(d.kayit...), x.plan()
				if d.boz != nil {
					d.boz(s, p.Gocler)
				}
				den := &Denetci{Dokploy: &sahte{}, Goc: s.kaynaklar()}
				if u.Veritabani.Duzen == politika.GocAyriIs {
					s.kip = "off"
				}
				r := den.GocOncesi(t.Context(), u, p, "hazirlik", false)
				if r.Gecti != d.gecti || r.Gecici != d.gecici || !strings.Contains(metin(r), d.metin) {
					t.Errorf("önce: geçti %v geçici %v\n%s", r.Gecti, r.Gecici, metin(r))
				}
				temizMi(t, r)
				s.okuma = 0
				r = den.GocSonrasi(t.Context(), u, p, false)
				if r.Gecti != d.sonraGecti || !strings.Contains(metin(r), d.sonraMetin) || strings.Contains(metin(r), "dirty") {
					t.Errorf("sonra: geçti %v geçici %v\n%s", r.Gecti, r.Gecici, metin(r))
				}
				temizMi(t, r)
			})
		}
	}
}

// Göçü bekleten iş, aracın kendi kayıt tablosunda da aranır.
func TestSatirKaydininTablosu(t *testing.T) {
	for _, x := range satirliUrunler(t) {
		s := x.kayit(x.eski, x.son)
		if (&Denetci{Dokploy: &sahte{}, Goc: s.kaynaklar()}).GocOncesi(t.Context(), x.u, x.plan(), "hazirlik", false); strings.Join(s.mesgulTablolar, " ") != "mail_queue "+x.u.Veritabani.GocTablosu {
			t.Errorf("%s: %q", x.u.Ad, s.mesgulTablolar)
		}
	}
}

// core-backend göç kipi yazılı değilken de açılışta göç uygular: yazılı olmaması yayını durdurmaz, başka bir değer durdurur.
// account-center'ın böyle bir ayarı yoktur, aranmaz; göç işinin süresi kendi sınırıyla ölçülür.
func TestKipYazisiz(t *testing.T) {
	l := satirliUrunler(t)
	core, hesap := l[0], l[1]
	sky, _ := politika.UrunBul("skynotify-backend")
	for ad, d := range map[string]struct {
		u     politika.Urun
		s     *sahteGoc
		p     plan.Urun
		boz   func(s *sahteGoc)
		gecti bool
		metin string
	}{
		"core, yazılı değil":      {core.u, core.kayit(core.eski, core.son), core.plan(), func(s *sahteGoc) { s.yazisiz = true }, true, "göç kipi serviste ve Dokploy kaydında apply"},
		"core, apply":             {core.u, core.kayit(core.eski, core.son), core.plan(), func(*sahteGoc) {}, true, "göç kipi serviste ve Dokploy kaydında apply"},
		"core, off":               {core.u, core.kayit(core.eski, core.son), core.plan(), func(s *sahteGoc) { s.kip = "off" }, false, "apply olmalı"},
		"skynotify, yazılı değil": {sky, iyiGoc(), gocPlani(), func(s *sahteGoc) { s.yazisiz = true }, false, "apply olmalı"},
		"account-center, ayarı yok": {hesap.u, hesap.kayit(hesap.eski, hesap.son), hesap.plan(), func(s *sahteGoc) {
			s.pay, s.hata["docker"], s.hata["dokploy"] = time.Second, errors.New("bakılmamalıydı"), errors.New("bakılmamalıydı")
		}, true, "göç işine 15m0s tanınıyor"},
	} {
		d.boz(d.s)
		r := (&Denetci{Dokploy: &sahte{}, Goc: d.s.kaynaklar()}).GocOncesi(t.Context(), d.u, d.p, "hazirlik", false)
		if r.Gecti != d.gecti || !strings.Contains(metin(r), d.metin) {
			t.Errorf("%s: geçti %v\n%s", ad, r.Gecti, metin(r))
		}
	}
}

func TestYarimIndeks(t *testing.T) {
	l := satirliUrunler(t)
	sky, _ := politika.UrunBul("skynotify-backend")
	for ad, d := range map[string]struct {
		u    politika.Urun
		x    veritabani.Indeksler
		hata error
		bek  bool
	}{
		"yok":                               {l[0].u, veritabani.Indeksler{}, nil, false},
		"kuruluyor":                         {l[0].u, veritabani.Indeksler{Kurulan: 1, Gecersiz: []string{"i"}}, nil, false},
		"yarım":                             {l[1].u, veritabani.Indeksler{Gecersiz: []string{"i"}}, nil, true},
		"okunamıyor":                        {l[0].u, veritabani.Indeksler{Gecersiz: []string{"i"}}, errors.New("x"), false},
		"dirty işareti olan araçta aranmaz": {sky, veritabani.Indeksler{Gecersiz: []string{"i"}}, nil, false},
	} {
		s := iyiGoc()
		s.indeks, s.hata["indeks"] = d.x, d.hata
		if v, err := (&Denetci{Goc: s.kaynaklar()}).YarimIndeks(t.Context(), d.u); v != d.bek || (err != nil) != (d.hata != nil) {
			t.Errorf("%s: %v %v", ad, v, err)
		}
	}
}

// Düşen göç için yazılan adımlar ürünün kaydına uyar: o kayıtta "dirty" yoktur ve hiçbir satırı elle değiştirilmez.
func TestSatirKaydiOnarimi(t *testing.T) {
	yeni, eski := "sha256:"+strings.Repeat("d", 64), "sha256:"+strings.Repeat("e", 64)
	const (
		drop = "DROP INDEX CONCURRENTLY IF EXISTS mail_queue_due_idx;"
		bak  = "applied_at FROM "
	)
	for _, x := range satirliUrunler(t) {
		u, donus := x.u, DonusVar
		if u.Veritabani.Duzen == politika.GocAyriIs {
			donus = DonusGoc
		}
		for ad, d := range map[string]struct {
			kayit     []string
			boz       func(s *sahteGoc, p *plan.Gocler)
			var_, yok []string
		}{
			"hepsi uygulanmış":          {[]string{x.eski, x.son, x.yeni1, x.yeni2}, nil, []string{"Kayıt " + x.yeni2 + " ve temiz", "uygulanmamış göçü: 0. Onarım gerekmez"}, []string{drop, bak}},
			"ilk göç düştü":             {[]string{x.eski, x.son}, nil, []string{"uygulanmamış göçü: 2, ilki " + x.yeni1, "kayıt onarımı yoktur"}, []string{drop, bak}},
			"ikinci göç düştü":          {[]string{x.eski, x.son, x.yeni1}, nil, []string{"uygulanmamış göçü: 1, ilki " + x.yeni2}, []string{drop}},
			"boşluktaki göç":            {[]string{x.eski, x.son, x.yeni2}, nil, []string{"uygulanmamış göçü: 1, ilki " + x.yeni1}, []string{drop}},
			"indeks yarım":              {[]string{x.eski, x.son}, func(s *sahteGoc, _ *plan.Gocler) { s.indeks.Gecersiz = []string{"mail_queue_due_idx"} }, []string{"ilki " + x.yeni1, "Tamamlanmamış indeks: mail_queue_due_idx. Bu adımda düşürülmez", yarimIndeksSorgusu}, []string{"REINDEX"}},
			"indeks yarım, göç kayıtlı": {[]string{x.eski, x.son, x.yeni1}, func(s *sahteGoc, _ *plan.Gocler) { s.indeks.Gecersiz = []string{"mail_queue_due_idx"} }, []string{"ilki " + x.yeni2, yarimIndeksSorgusu}, []string{"REINDEX"}},
			"indeks kuruluyor":          {[]string{x.eski, x.son}, func(s *sahteGoc, _ *plan.Gocler) { s.indeks.Kurulan = 1 }, []string{"hâlâ sürüyor", bak}, []string{drop}},
			"kayıt yazılamamış":         {[]string{x.eski, x.son}, func(s *sahteGoc, _ *plan.Gocler) { s.var_[x.yeni1] = true }, []string{"kayıtta yok ama nesneleri yerinde", bak}, []string{drop}},
			"kaydı var, nesnesi yok": {[]string{x.eski, x.son, x.yeni1}, func(s *sahteGoc, _ *plan.Gocler) { s.var_[x.yeni1] = false },
				[]string{"kayıtlı ama nesneleri yerinde değil: " + x.yeni1, bak}, []string{drop, "Onarım gerekmez"}},
			"uygulanmış, indeksi yarım": {[]string{x.eski, x.son, x.yeni1, x.yeni2}, func(s *sahteGoc, _ *plan.Gocler) { s.indeks.Gecersiz = []string{"mail_queue_due_idx"} },
				[]string{"REINDEX INDEX CONCURRENTLY mail_queue_due_idx;"}, []string{drop, "Onarım gerekmez"}},
			"göç sürüyor":       {[]string{x.eski, x.son}, func(s *sahteGoc, _ *plan.Gocler) { s.kayitlar[0].KilitTutan = 1 }, []string{"göç hâlâ sürüyor", bak}, []string{drop}},
			"eski göç kayıtsız": {[]string{x.son}, nil, []string{"plana uymuyor: göç " + x.eski, bak}, []string{drop}},
			"kayıt okunamıyor":  {nil, func(s *sahteGoc, _ *plan.Gocler) { s.hata["kayit"] = errors.New("x") }, []string{"Göç kaydı okunamadı", bak}, []string{drop}},
			"nesne okunamıyor":  {[]string{x.eski, x.son}, func(s *sahteGoc, _ *plan.Gocler) { s.hata["dogrula"] = errors.New("x") }, []string{"okunamadı", bak}, []string{drop}},
			"indeks okunamıyor": {[]string{x.eski, x.son}, func(s *sahteGoc, _ *plan.Gocler) { s.hata["indeks"] = errors.New("x") }, []string{"okunamadı", bak}, []string{drop}},
			"kaynakta yok, uygulanmış": {[]string{x.eski, x.son, x.yeni1}, func(_ *sahteGoc, p *plan.Gocler) {
				p.Taban, p.Arada, p.Yeni = x.son, []plan.Goc{{Surum: x.yeni1, Dogrulama: x.yeni1, KaynaktaYok: true}}, nil
			}, []string{"Onarım gerekmez"}, []string{drop, bak}},
		} {
			t.Run(u.Ad+"/"+ad, func(t *testing.T) {
				s, p := x.kayit(d.kayit...), x.plan()
				p.HedefOzet, p.OncekiOzet = yeni, eski
				if d.boz != nil {
					d.boz(s, p.Gocler)
				}
				m := (&Denetci{Goc: s.kaynaklar()}).GeriAlmaKomutlari(t.Context(), u, p, "neden", donus, nil, "/x")
				for _, v := range append(d.var_, "     "+u.Imaj+"@"+eski+"\n", "Göçler geri alınmaz") {
					if !strings.Contains(m, v) {
						t.Errorf("%q yok", v)
					}
				}
				for _, v := range append(d.yok, "dirty", "UPDATE ", "INSERT", "DELETE", "down ") {
					if strings.Contains(m, v) {
						t.Errorf("%q var", v)
					}
				}
				// Yarım indeksi yalnız sürüm satırı tutan araç kendisi yeniden kurar; dosya adı tutanınkine dokunulmaz.
				kurar := u.Veritabani.Kayit == politika.KayitSurumSatiri
				for v, bek := range map[string]bool{"kendisi düşürüp yeniden kurar": kurar, "kimin bıraktığı anlaşılmadan dokunulmaz": !kurar} {
					if strings.Contains(m, v) != (bek && strings.HasPrefix(ad, "indeks yarım")) {
						t.Errorf("%q: yanlış yerde ya da eksik", v)
					}
				}
				// Silme komutu yalnız göçü yeniden deneyen kalmayınca, indeksin hâlâ geçersiz olduğu sorulduktan sonra verilir.
				once, sonra, var_ := strings.Cut(m, drop)
				if donme := strings.Index(once, "2) ÖNCEKİ İMAJ\n"); var_ && (donme < 0 || !strings.Contains(once[donme:], "önceki özetteyken yeniden sorulur") || !strings.Contains(once[donme:], yarimIndeksSorgusu)) ||
					var_ && strings.Contains(sonra, drop) || var_ != (strings.HasPrefix(ad, "indeks yarım") && donus == DonusVar) {
					t.Error("indeks silme komutunun yeri")
				}
				if t.Failed() {
					t.Log(m)
				}
				kabukAyristirir(t, m)
			})
		}
		// Herkese açık rapora giren satırlar: tablonun uzun adı satırı gizletmemeli.
		p := x.plan()
		p.OncekiOzet, p.HedefOzet = eski, yeni
		for _, k := range []*veritabani.GocKaydi{nil, {Uygulanan: []string{}}, {Surum: x.son, Uygulanan: []string{x.eski, x.son}}, {Surum: x.son, Uygulanan: []string{x.son}, KilitTutan: 1}} {
			_, satirlar := GeriAlma(u, p, k)
			for _, r := range append(satirlar, GocDurdu(u, k)...) {
				if r.Ileti == rapor.GizliIleti || rapor.Temiz(r.Ileti) != nil || strings.Contains(r.Ileti, "dirty") {
					t.Errorf("%s: %q", u.Ad, r.Ileti)
				}
			}
		}
		if s := gocOzeti(&veritabani.GocKaydi{Surum: x.son, Uygulanan: []string{x.eski, x.son}}); s != "son göç "+x.son+", 2 göç kayıtlı" {
			t.Error(s)
		}
	}
}

// Göç taşımayan yayında kayıt planın beklediği kümeyse şema iki imaj için de aynıdır ve ajan kendisi dönebilir; eksik bir
// satır bunu bozar.
func TestSatirKaydiGeriAlma(t *testing.T) {
	yeni, eski := "sha256:"+strings.Repeat("d", 64), "sha256:"+strings.Repeat("e", 64)
	for _, x := range satirliUrunler(t) {
		p := x.plan()
		p.Gocler.Yeni, p.HedefOzet, p.OncekiOzet = nil, yeni, eski
		for ad, d := range map[string]struct {
			k   veritabani.GocKaydi
			bek bool
		}{
			"tam":   {veritabani.GocKaydi{Surum: x.son, Uygulanan: []string{x.eski, x.son}}, true},
			"eksik": {veritabani.GocKaydi{Surum: x.son, Uygulanan: []string{x.son}}, false},
			"boş":   {veritabani.GocKaydi{Uygulanan: []string{}}, false},
		} {
			if o, _ := GeriAlma(x.u, p, &d.k); o != d.bek {
				t.Errorf("%s, %s: kendiliğinden %v", x.u.Ad, ad, o)
			}
		}
	}
}
