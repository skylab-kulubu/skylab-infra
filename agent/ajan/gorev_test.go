package ajan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/gorev"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/kilit"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

const (
	gorevNo    = 601
	gorevSirri = "sifre-gibi-bir-deger"
)

// gorevDunya onaylı görev kaydını, onaylı commit'in içeriğini ve görevi koşan parçaları oynar.
type gorevDunya struct {
	*ayarDunya
	kok      string
	ham      []byte
	ac       time.Time // plan yapıtının zamanı
	sonuc    gorev.Sonuc
	kosunca  func()
	hata     error // koşucunun ya da sorgunun hatası
	sirHatas error
	durdurma error
}

func gorevKur(t *testing.T, tanim, dosya, metin string) *gorevDunya {
	t.Helper()
	w := &gorevDunya{ayarDunya: ayarKur(t), kok: t.TempDir()}
	dizin := filepath.Join(w.kok, gorev.Dizin, "olgu")
	if err := errors.Join(os.MkdirAll(dizin, 0o755), os.WriteFile(filepath.Join(dizin, "gorev.json"), []byte(tanim), 0o644),
		os.WriteFile(filepath.Join(dizin, dosya), []byte(metin), 0o644)); err != nil {
		t.Fatal(err)
	}
	w.a.Canli.Ayar = false
	w.a.Canli.Gorev = &Gorev{Teshis: w.teshis, Betik: w, Sir: func(_ context.Context, ad string) (string, error) {
		w.olaylar = append(w.olaylar, "sır "+ad)
		return gorevSirri, w.sirHatas
	}}
	w.yenidenBaslat()
	return w
}

const (
	betikTanimi = `{"surum": 1, "aciklama": "Deneme.", "kip": "betik", "sirlar": ["anahtar"], "sure_dk": 5,
  "cikti": [{"ad": "silinen"}, {"ad": "durum", "sinif": ["temiz", "bozuk"]}]}`
	teshisTanimi = `{"surum": 1, "aciklama": "Deneme.", "kip": "teshis", "veritabani": "skynotify", "cikti": [{"ad": "silinen"}, {"ad": "durum", "sinif": ["temiz", "bozuk"]}]}`
)

func betikKur(t *testing.T) *gorevDunya {
	w := gorevKur(t, betikTanimi, "betik.sh", "echo silinen 3\n")
	w.sonuc.Satirlar = []string{"silinen 3", "durum temiz", ""}
	return w
}

func teshisKur(t *testing.T) *gorevDunya {
	w := gorevKur(t, teshisTanimi, "sorgu.sql", "SELECT 'silinen', 3\n")
	w.sonuc.Satirlar = []string{"silinen 3", "durum temiz"}
	return w
}

func (w *gorevDunya) yenidenBaslat() {
	w.ayarDunya.yenidenBaslat()
	w.a.GitHub, w.a.Dogrulayici.GitHub, w.a.GorevIcerik = w, w, &sahteIcerik{dizin: w.kok}
	w.a.GorevDurdur(w.t.Context())
	w.olaylar = slices.DeleteFunc(w.olaylar, func(o string) bool { return o == "durdur" })
}

// onayla planı tanımın o anki haliyle yazar ve onaylı kaydı açar.
func (w *gorevDunya) onayla() {
	w.t.Helper()
	x, err := gorev.Oku(filepath.Join(w.kok, gorev.Dizin), "olgu")
	if err != nil {
		w.t.Fatal(err)
	}
	w.ac = w.simdi
	w.ham, _ = json.Marshal(plan.Plan{Surum: 1, Tur: string(politika.Gorev), Ortam: politika.OrtamProductionConfig, Kosu: kosuNo, Deneme: 1, KaynakCommit: sha,
		AjanSurumu: ajanSurumu, Olusturma: w.ac, SonGecerlilik: w.ac.Add(12 * time.Hour), Gorev: &plan.Gorev{Ad: "olgu", Ozet: x.Ozet}})
	w.kayitAc(gorevNo, politika.OrtamProductionConfig, "deploy:gorev", plan.Ozet(w.ham))
}

// bek kaydın sonucunu, görevin kaç kez koştuğunu ve check run'ın metnini karşılaştırır.
func (w *gorevDunya) bek(durum string, kosu int, satirlar ...string) {
	w.t.Helper()
	k, err := w.a.Gunluk.Kayit(gorevNo)
	if err != nil {
		w.t.Fatalf("%v\n%s", err, w.cikti)
	}
	b, _ := k.Bilgi()
	kontrol := w.kontroller["skylab-deployer-gorev"]
	n := 0
	for _, o := range w.olaylar {
		if o == "betik" || o == "teshis" {
			n++
		}
	}
	gh := ""
	if l := w.durumlar[gorevNo]; len(l) > 0 {
		gh = l[0].Durum
	}
	if b.Durum != durum || n != kosu || gh != map[string]string{gunluk.DurumBitti: "success", gunluk.DurumKaldi: "failure"}[durum] {
		w.t.Errorf("durum %s (GitHub %q), %d kez koştu; beklenen %s, %d\n%s", b.Durum, gh, n, durum, kosu, w.cikti)
	}
	if posta := slices.Contains(w.olaylar, fmt.Sprintf("posta Tek seferlik görev durdu, kayıt %d", gorevNo)); posta != (durum == gunluk.DurumKaldi) {
		w.t.Errorf("posta: %v", w.olaylar)
	}
	for _, s := range satirlar {
		if !strings.Contains(kontrol, s) {
			w.t.Errorf("check run'da %q yok:\n%s", s, kontrol)
		}
	}
}

// tamGunluk yalnız sunucuda duran günlüktür.
func (w *gorevDunya) tamGunluk() (metin string) {
	yollar, _ := filepath.Glob(filepath.Join(w.a.Tam.Dizin, "*"))
	for _, yol := range yollar {
		b, err := os.ReadFile(yol)
		if err != nil {
			w.t.Fatal(err)
		}
		metin += string(b)
	}
	return metin
}

func (w *gorevDunya) Kosu(context.Context, int64) (github.Kosu, error) {
	depo := &github.Depo{TamAd: politika.TamDepo}
	return github.Kosu{ID: kosuNo, Yol: ".github/workflows/gorev.yml", Olay: "workflow_dispatch", Dal: "main", SHA: sha, Deneme: 1, Baslama: saat0, Depo: depo, BasDepo: depo}, nil
}

func (w *gorevDunya) KosuDenemesi(ctx context.Context, id int64, _ int) (github.Kosu, error) {
	return w.Kosu(ctx, id)
}

func (w *gorevDunya) DenemeIsleri(ctx context.Context, id int64, n int) ([]github.Is, error) {
	l, err := w.ayarDunya.DenemeIsleri(ctx, id, n)
	for i := range l {
		l[i].Ad = "gorev"
	}
	return l, err
}

func (w *gorevDunya) Yapitlar(context.Context, int64, string) ([]github.Yapit, error) {
	y := github.Yapit{ID: 1, Ad: "plan-1", Boyut: 100, Olusturma: w.ac}
	y.Kosu.ID, y.Kosu.BasSHA = kosuNo, sha
	return []github.Yapit{y}, nil
}

func (w *gorevDunya) YapitDosyasi(context.Context, int64, string, int64) ([]byte, error) {
	return w.ham, nil
}

func (w *gorevDunya) kos(ad string) {
	w.olaylar = append(w.olaylar, ad)
	if _, err := kilit.Dene(w.a.OrtakKilit); !errors.Is(err, kilit.ErrTutuluyor) {
		w.t.Errorf("%s ortak kilit alınmadan koştu: %v", ad, err)
	}
	if w.kosunca != nil {
		w.kosunca()
	}
}

func (w *gorevDunya) teshis(_ context.Context, db, sorgu string) ([]string, error) {
	if db != "skynotify" || sorgu != "SELECT 'silinen', 3\n" {
		w.t.Errorf("sorgu %q, veritabanı %q", sorgu, db)
	}
	w.kos("teshis")
	return w.sonuc.Satirlar, w.hata
}

func (w *gorevDunya) Kos(_ context.Context, id int64, x gorev.Tanim, dizin string, sirlar map[string]string) (gorev.Sonuc, error) {
	if id != gorevNo || x.Ad != "olgu" || dizin != filepath.Join(w.kok, gorev.Dizin, "olgu") || len(sirlar) != 1 || sirlar["anahtar"] != gorevSirri {
		w.t.Errorf("betik: %d %+v %s, %d sır", id, x, dizin, len(sirlar))
	}
	w.kos("betik")
	return w.sonuc, w.hata
}

func (w *gorevDunya) Durdur(context.Context) error {
	w.olaylar = append(w.olaylar, "durdur")
	return w.durdurma
}

func TestGorevUctanUca(t *testing.T) {
	for ad, w := range map[string]*gorevDunya{"betik": betikKur(t), "teshis": teshisKur(t)} {
		w.onayla()
		w.tur()
		// Sorgunun verdiği sayı dışarıya çıkmaz, yalnız sunucudaki tam günlüktedir.
		sayi := map[string]string{"betik": "3", "teshis": "sayı sunucudaki tam günlükte"}[ad]
		w.bek(gunluk.DurumBitti, 1, "true gorev: GEÇTİ — görev tamamlandı", "gorev: GEÇTİ — olgu", "cikti silinen: BİLGİ — "+sayi+"\n", "cikti durum: BİLGİ — temiz")
		if tam := w.tamGunluk(); strings.Contains(tam, "çıktı silinen: 3\n") != (ad == "teshis") {
			t.Errorf("%s: tam günlük\n%s", ad, tam)
		}
		once := map[string]string{"betik": "durdur, sır anahtar, "}[ad]
		if o := strings.Join(w.olaylar, ", "); o != once+ad+", durum success, kontrol skylab-deployer-gorev" {
			t.Errorf("%s: %s", ad, o)
		}
		for range 3 {
			w.yenidenBaslat()
			w.tur()
		}
		w.bek(gunluk.DurumBitti, 1)
	}
}

func TestGorevDurur(t *testing.T) {
	const telefon = "5321234567"
	for ad, d := range map[string]struct {
		kur  func(t *testing.T) *gorevDunya
		boz  func(w *gorevDunya)
		sure time.Duration // kayıttan sonra geçen
		kosu int
		bek  string
	}{
		"betik hata koduyla bitti": {betikKur, func(w *gorevDunya) { w.sonuc.Kod = 3 }, 0, 1, "betik 3 koduyla bitti, bir kısmı yapılmış olabilir; yeni koşu ve yeni onay gerekir"},
		"betik süresini aştı":      {betikKur, func(w *gorevDunya) { w.sonuc.Kod, w.sonuc.SureDoldu = 1, true }, 0, 1, "betik 5 dakikada bitmedi ve durduruldu"},
		"betik başlatılamadı":      {betikKur, func(w *gorevDunya) { w.hata = errors.New("yok") }, 0, 1, "betik başlatılamadı"},
		"çıktı fazla": {betikKur, func(w *gorevDunya) { w.sonuc.Satirlar = append(w.sonuc.Satirlar, "telefon "+telefon) }, 0, 1,
			"görev bitti ama çıktısı tanımına uymuyor (2 değerin 2 tanesi geçerli)"},
		"çıktı eksik": {teshisKur, func(w *gorevDunya) { w.sonuc.Satirlar = w.sonuc.Satirlar[:1] }, 0, 1, "(2 değerin 1 tanesi geçerli)"},
		"sayı yerine telefon": {teshisKur, func(w *gorevDunya) { w.sonuc.Satirlar[0] = "silinen " + telefon }, 0, 1,
			"(2 değerin 1 tanesi geçerli)"},
		"sorgu bozuk":         {teshisKur, func(w *gorevDunya) { w.hata = veritabani.ErrSorgu }, 0, 1, "teşhis sorgusu hata verdi"},
		"teşhis rolü yok":     {teshisKur, func(w *gorevDunya) { w.hata = veritabani.ErrTeshisRolu }, 0, 1, "teşhis rolü kurulu değil ya da yetkisi fazla"},
		"artık birim durmadı": {betikKur, func(w *gorevDunya) { w.durdurma = errors.New("yok") }, 0, 0, "önceki görev birimi durdurulamadı"},
		"tanım onaydan sonra başka": {betikKur, func(w *gorevDunya) {
			if err := os.WriteFile(filepath.Join(w.kok, gorev.Dizin, "olgu", "betik.sh"), []byte("curl x\n"), 0o644); err != nil {
				w.t.Fatal(err)
			}
		}, 0, 0, "görevin tanımı onaylananla aynı değil"},
		"tanım yok":           {betikKur, func(w *gorevDunya) { w.kok = w.t.TempDir(); w.yenidenBaslat() }, 0, 0, "görevin tanımı okunamadı ya da kurallara uymuyor"},
		"sır okunamadı":       {betikKur, func(w *gorevDunya) { w.sirHatas = errors.New("yok") }, 2 * time.Hour, 0, "görevin sırrı okunamadı"},
		"sorguya ulaşılamadı": {teshisKur, func(w *gorevDunya) { w.hata = errors.New("bağlantı") }, 2 * time.Hour, 2, "teşhis sorgusu koşulamadı"},
		"plan eskidi":         {betikKur, func(w *gorevDunya) { w.sirHatas = errors.New("yok") }, 13 * time.Hour, 0, "planın süresi doldu"},
	} {
		w := d.kur(t)
		w.onayla()
		d.boz(w)
		w.tur()
		if d.sure > 0 {
			if k, _ := w.a.Gunluk.Kayit(gorevNo); k != nil {
				if b, _ := k.Bilgi(); b.Durum != gunluk.DurumSuruyor {
					t.Errorf("%s: beklemeden kapandı: %s", ad, b.Durum)
				}
			}
			w.simdi = w.simdi.Add(d.sure)
			w.tur()
		}
		t.Log(ad)
		w.bek(gunluk.DurumKaldi, d.kosu, "false gorev: KALDI — ", d.bek)
		tam := w.tamGunluk()
		metin := w.cikti.String() + w.kontroller["skylab-deployer-gorev"] + tam
		if tam == "" || strings.Contains(metin, telefon) || strings.Contains(metin, gorevSirri) {
			t.Errorf("%s: tanınmayan çıktı ya da sır yazıldı\n%s", ad, metin)
		}
	}
}

// Ajan görev koşarken ölür. Kalan birim durdurulur; betik yeniden koşmaz, teşhis koşar.
func TestGorevYaridaKesilir(t *testing.T) {
	for ad, d := range map[string]struct {
		kur   func(t *testing.T) *gorevDunya
		sonra func(k *gunluk.Kayit) error // ölmeden önce yazılmış son adım
		durum string
		kosu  int
		bek   string
	}{
		"betik koşarken": {betikKur, nil, gunluk.DurumKaldi, 1, "görev yarıda kesildi, bir kısmı yapılmış olabilir; yeni koşu ve yeni onay gerekir"},
		"betiğin sonucu yazılmışken": {betikKur, func(k *gunluk.Kayit) error { return k.AdimYaz("sonuc-gorev", gunluk.SonucGecti, "") },
			gunluk.DurumBitti, 1, "görev tamamlandı"},
		"teşhis koşarken": {teshisKur, nil, gunluk.DurumBitti, 2, "görev tamamlandı"},
	} {
		w := d.kur(t)
		w.kosunca = func() { panic(surecOldu{}) }
		w.onayla()
		w.tur()
		w.kosunca = nil
		if d.sonra != nil {
			k, err := w.a.Gunluk.Kayit(gorevNo)
			if err != nil {
				t.Fatal(err)
			}
			if err := d.sonra(k); err != nil {
				t.Fatal(err)
			}
		}
		w.olaylar = append(w.olaylar, "öldü")
		w.yenidenBaslat()
		w.tur()
		t.Log(ad)
		w.bek(d.durum, d.kosu, d.bek)
		if d.durum == gunluk.DurumKaldi && !strings.Contains(strings.Join(w.olaylar, ", "), "öldü, durdur, durum failure") {
			t.Errorf("%s: kalan birim durdurulmadı: %v", ad, w.olaylar)
		}
	}
}

// Açılışta kalan birim durdurulur; ortak kilit başka bir süreçteyken birim onun olabilir, dokunulmaz.
func TestGorevAcilistaDurdurur(t *testing.T) {
	w := betikKur(t)
	kl, err := kilit.Dene(w.a.OrtakKilit)
	if err != nil {
		t.Fatal(err)
	}
	w.a.GorevDurdur(t.Context())
	if len(w.olaylar) != 0 {
		t.Errorf("kilit başkasındayken durdurdu: %v", w.olaylar)
	}
	if err := kl.Birak(); err != nil {
		t.Fatal(err)
	}
	w.a.GorevDurdur(t.Context())
	if !slices.Equal(w.olaylar, []string{"durdur"}) {
		t.Errorf("durdurmadı: %v", w.olaylar)
	}
	if k, err := kilit.Dene(w.a.OrtakKilit); err != nil {
		t.Errorf("kilit bırakılmadı: %v", err)
	} else if err := k.Birak(); err != nil {
		t.Error(err)
	}
	w.a.Canli.Gorev = nil
	w.a.GorevDurdur(t.Context())
}

// Yarım kalmış bir ürün yayını varken görev başlamaz.
func TestGorevYarimYayindaBekler(t *testing.T) {
	w := betikKur(t)
	w.yarimYayin()
	w.onayla()
	w.tur()
	if slices.Contains(w.olaylar, "betik") || !strings.Contains(w.cikti.String(), "önceki yayın sürüyor; yeniden denenecek") {
		t.Fatalf("beklemedi: %v\n%s", w.olaylar, w.cikti)
	}
	k, err := w.a.Gunluk.Kayit(77)
	if err == nil {
		err = k.YarimSil()
	}
	if err != nil {
		t.Fatal(err)
	}
	w.tur()
	w.bek(gunluk.DurumBitti, 1)
}

// Görev anahtarı kapalıyken (gölge kipte ya da başka bir anahtar açıkken) görev koşmaz: tanım yalnız doğrulanır.
func TestGorevAnahtariKapali(t *testing.T) {
	for ad, kapat := range map[string]func(w *gorevDunya){
		"gölge":     func(w *gorevDunya) { w.a.Canli = nil },
		"ayar açık": func(w *gorevDunya) { w.a.Canli.Gorev, w.a.Canli.Ayar = nil, true },
	} {
		w := betikKur(t)
		kapat(w)
		w.onayla()
		w.tur()
		k, err := w.a.Gunluk.Kayit(gorevNo)
		if err != nil {
			t.Fatal(ad, err)
		}
		if b, _ := k.Bilgi(); b.Durum != gunluk.DurumBitti || b.Kip != gunluk.KipGolge || len(w.olaylar) != 0 ||
			!strings.Contains(w.cikti.String(), "gorev: GEÇTİ — olgu tanımı onaylananla aynı; canlı kipte koşulurdu") {
			t.Errorf("%s: %+v %v\n%s", ad, b, w.olaylar, w.cikti)
		}
	}

	// Anahtar görev beklerken kapanırsa kayda dokunulmaz.
	w := betikKur(t)
	w.sirHatas = errors.New("yok")
	w.onayla()
	w.tur()
	w.a.Canli.Gorev, w.sirHatas, w.olaylar = nil, nil, nil
	w.simdi = w.simdi.Add(13 * time.Hour)
	w.tur()
	k, _ := w.a.Gunluk.Kayit(gorevNo)
	if b, _ := k.Bilgi(); b.Durum != gunluk.DurumSuruyor || len(w.olaylar) != 0 {
		t.Errorf("kapalı anahtarla dokunuldu: %s %v", b.Durum, w.olaylar)
	}
}
