package fark

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

type posta struct {
	dus     bool
	konular []string
	govde   []string
}

func (p *posta) Gonder(_ context.Context, konu string, l []rapor.Satir) error {
	if p.dus {
		return errors.New("posta yok")
	}
	var b strings.Builder
	for _, s := range l {
		b.WriteString(s.Metin() + "\n")
	}
	p.konular, p.govde = append(p.konular, konu), append(p.govde, b.String())
	return nil
}

type defter struct {
	dus   bool
	acik  map[string]int64
	son   int64
	govde map[int64]string
	yazim int
}

func (d *defter) AcikIssuelar(context.Context) (map[string]int64, error) {
	if d.dus {
		return nil, errors.New("GitHub yok")
	}
	return d.acik, nil
}

func (d *defter) IssueYaz(_ context.Context, no int64, baslik string, l []string) error {
	d.yazim++
	if no == 0 {
		d.son++
		no = d.son
		d.acik[baslik] = no
	}
	d.govde[no] = strings.Join(l, "\n")
	return nil
}

func (d *defter) IssueKapat(_ context.Context, no int64) error {
	for b, n := range d.acik {
		if n == no {
			delete(d.acik, b)
		}
	}
	return nil
}

// dunya iki kaynaklı bir toplayıcıdır; ikincisi kendi postasını gönderir.
type dunya struct {
	*Toplayici
	t      *testing.T
	saat   time.Time
	posta  *posta
	defter *defter
	mesgul bool
	olcum  int
	sonuc  map[string]Sonuc
	hata   map[string]error
}

var sabah = time.Date(2026, 12, 29, baslama, 0, 0, 0, istanbul)

func yeniDunya(t *testing.T) *dunya {
	d := &dunya{t: t, saat: sabah.Add(-10 * time.Hour), posta: &posta{}, sonuc: map[string]Sonuc{}, hata: map[string]error{},
		defter: &defter{acik: map[string]int64{}, govde: map[int64]string{}}}
	d.Toplayici = &Toplayici{Dosya: filepath.Join(t.TempDir(), "gece-farki.json"), Posta: d.posta, Defter: d.defter,
		Mesgul: func(context.Context) bool { return d.mesgul }, Yaz: func(...rapor.Satir) {},
		Ayrinti: func(string, ...any) {}, Saat: func() time.Time { return d.saat }}
	for _, ad := range []string{"a", "b"} {
		d.sonuc[ad] = Sonuc{Durum: FarkYok}
		d.Kaynaklar = append(d.Kaynaklar, Kaynak{Ad: ad, KendiPostasi: ad == "b", Bak: func(context.Context) (Sonuc, error) {
			d.olcum++
			return d.sonuc[ad], d.hata[ad]
		}})
	}
	d.Tur(t.Context(), false, false)
	return d
}

// bak o anda bir tur atar; ölçüm başladıysa bitmesini bekleyip sonucu işletir.
func (d *dunya) bak() {
	d.t.Helper()
	d.Tur(d.t.Context(), false, false)
	for son := time.Now().Add(5 * time.Second); d.Toplayici.olcum != nil || d.yazim != nil; time.Sleep(time.Millisecond) {
		if time.Now().After(son) {
			d.t.Fatal("ölçüm bitmedi")
		}
		d.Tur(d.t.Context(), false, false)
	}
}

func (d *dunya) gece(n int) { d.saat = sabah.AddDate(0, 0, n); d.bak() }

// geceSonu o sabahın bütün denemelerini yapar.
func (d *dunya) geceSonu(n int) {
	d.gece(n)
	for d.saat.In(istanbul).Hour() < ogle {
		d.saat = d.saat.Add(time.Hour)
		d.bak()
	}
}

func farkli(iz string) Sonuc {
	return Sonuc{Durum: Fark, Iz: iz, Acik: []string{"kuyruk eklenir: " + iz},
		Satirlar: []rapor.Satir{rapor.Yeni("plan", "a", rapor.Bilgi, "kuyruk eklenir: "+iz)}}
}

func TestFarkBirKezPostalanir(t *testing.T) {
	d := yeniDunya(t)
	d.gece(0)
	if len(d.posta.konular)+d.defter.yazim != 0 {
		t.Fatalf("fark yokken yazıldı: %v", d.posta.konular)
	}
	d.sonuc["a"], d.sonuc["b"] = farkli("x"), farkli("y")
	d.gece(1)
	d.gece(2)
	if !slices.Equal(d.posta.konular, []string{"Gece farkı: a"}) || !strings.Contains(d.posta.govde[0], "eklenir: x") ||
		strings.Contains(d.posta.govde[0], "eklenir: y") || !strings.Contains(d.posta.govde[0], "fark b: KALDI") {
		t.Fatalf("tek posta bekleniyordu: %v %v", d.posta.konular, d.posta.govde)
	}
	if d.defter.yazim != 2 || len(d.defter.acik) != 2 || !strings.Contains(d.defter.govde[1], "eklenir: x") {
		t.Fatalf("kaynak başına bir issue bekleniyordu: %+v", d.defter)
	}
	d.sonuc["a"] = farkli("z")
	d.gece(3)
	if len(d.posta.konular) != 2 || d.defter.yazim != 3 || !strings.Contains(d.defter.govde[1], "eklenir: z") || d.defter.son != 2 {
		t.Fatalf("değişen fark aynı issue'ya yazılmalı: %v %+v", d.posta.konular, d.defter)
	}
	d.sonuc["a"] = Sonuc{Durum: FarkYok}
	d.gece(4)
	if _, var_ := d.defter.acik["Gece farkı: a"]; var_ || len(d.defter.acik) != 1 || len(d.posta.konular) != 2 {
		t.Fatalf("kapanan farkın issue'su kapanmalı: %+v", d.defter)
	}
	d.sonuc["a"] = farkli("z")
	d.gece(5)
	if len(d.posta.konular) != 3 || d.defter.son != 3 {
		t.Fatal("geri gelen fark yeniden bildirilmeli")
	}
}

// Okunamayan kaynak "fark yok" sayılmaz: issue açık kalır, sonraki aynı fark yeniden postalanmaz.
func TestOkunamayanKaynak(t *testing.T) {
	d := yeniDunya(t)
	d.sonuc["a"] = farkli("x")
	d.gece(0)
	d.hata["a"], d.hata["b"] = errors.New("10.0.0.5 yanıt vermedi"), errors.New("yok")
	d.gece(1)
	if len(d.posta.konular) != 1 || d.olcum != 4 || !d.d.Sonraki.Equal(d.saat.Add(time.Hour)) {
		t.Fatalf("kısa kesinti postalandı ya da yeniden denenmiyor: %v %s", d.posta.konular, d.d.Sonraki)
	}
	for i := range 8 {
		d.geceSonu(1 + i)
	}
	if d.olcum != 2*(1+8*5) {
		t.Fatalf("sabah başına beş deneme bekleniyordu: %d", d.olcum)
	}
	if len(d.posta.konular) != 3 || !strings.Contains(d.posta.govde[1], "fark a: BEKLE — okunamadı") || !strings.Contains(d.posta.govde[1], "fark b: BEKLE — okunamadı") || strings.Contains(d.posta.govde[1], "10.0") {
		t.Fatalf("ilk gece ve bir hafta sonra posta bekleniyordu: %v %v", d.posta.konular, d.posta.govde)
	}
	if len(d.defter.acik) != 1 {
		t.Fatal("okunamayan kaynağın issue'su kapandı")
	}
	clear(d.hata)
	d.gece(9)
	if len(d.posta.konular) != 3 {
		t.Fatal("aynı fark yeniden postalandı")
	}
	// Doldurulmamış sonuç da okunamadı sayılır.
	d.sonuc["a"] = Sonuc{}
	d.geceSonu(21)
	if len(d.posta.konular) != 4 {
		t.Fatal("boş sonuç fark yok sayıldı")
	}
}

// Yazım öğleden önceki son denemenin sınırını aşsa da okunamayan kaynak ya postalanır ya yeniden denenir.
func TestYazimSaatSinirinda(t *testing.T) {
	d := yeniDunya(t)
	d.hata["a"] = errors.New("yok")
	var gecti atomic.Bool // yazım ayrı iş parçasında
	d.Defter = yavasDefter{d.defter, func() { gecti.Store(true) }}
	d.Saat = func() time.Time {
		if gecti.Load() {
			return sabah.Add(4*time.Hour + 15*time.Second)
		}
		return sabah.Add(4*time.Hour - 15*time.Second)
	}
	d.bak()
	if len(d.posta.konular) == 0 && d.d.Sonraki.After(sabah.Add(5*time.Hour)) {
		t.Fatalf("okunamayan kaynak o gün ne postalandı ne yeniden denenecek: %s", d.d.Sonraki)
	}
}

type yavasDefter struct {
	*defter
	bekle func()
}

func (y yavasDefter) AcikIssuelar(ctx context.Context) (map[string]int64, error) {
	y.bekle()
	return y.defter.AcikIssuelar(ctx)
}

func TestKapaliKaynak(t *testing.T) {
	d := yeniDunya(t)
	d.sonuc["a"] = Sonuc{Durum: Kapali, Neden: "motor yok"}
	d.gece(0)
	d.gece(1)
	if len(d.posta.konular) != 0 {
		t.Fatal("baştan kapalı kaynak haber sayıldı")
	}
	d.hata["a"] = errors.New("düştü")
	d.geceSonu(2)
	if len(d.posta.konular) != 1 {
		t.Fatal("açılıp okunamayan kaynak bildirilmeli")
	}
	d.hata["a"] = nil
	d.gece(3)
	if len(d.posta.konular) != 1 {
		t.Fatal("bir kez okunamayan kapalı kaynağın yine kapalı olması haber sayıldı")
	}
	d.sonuc["a"] = Sonuc{Durum: FarkYok}
	d.gece(4)
	d.sonuc["a"] = Sonuc{Durum: Kapali, Neden: "motor yok"}
	d.gece(5)
	d.gece(6)
	if len(d.posta.konular) != 2 || !strings.Contains(d.posta.govde[1], "fark a: ATLANDI — kapalı: motor yok") {
		t.Fatalf("açık kaynağın kapanması bir kez bildirilmeli: %v", d.posta.govde)
	}
}

// Gece işlerinin saatlerinde (03.15–04.00 dahil) ölçüm başlamaz; ajan gündüz açılırsa kaçan sabah telafi edilir.
func TestSaatler(t *testing.T) {
	d := yeniDunya(t)
	for dk := range 24 * 60 {
		d.saat = sabah.AddDate(0, 0, 1).Add(-7*time.Hour + time.Duration(dk)*time.Minute)
		once := d.olcum
		d.bak()
		if saat := d.saat.In(istanbul).Hour(); d.olcum != once && saat < baslama {
			t.Fatalf("%s: ölçüm başladı", d.saat)
		}
	}
	if d.olcum != 2 {
		t.Fatalf("günde bir ölçüm bekleniyordu: %d kaynak okundu", d.olcum)
	}
	d.saat = sabah.AddDate(0, 0, 5).Add(8 * time.Hour)
	d.bak()
	if d.olcum != 4 {
		t.Fatal("kaçan sabah telafi edilmedi")
	}
	if d.d.Sonraki.Sub(sabah.AddDate(0, 0, 6)) != 0 {
		t.Fatalf("sonraki tur %s", d.d.Sonraki)
	}
}

func TestIlkAcilistaBeklenir(t *testing.T) {
	d := yeniDunya(t)
	d.saat = sabah.Add(-time.Minute)
	d.bak()
	if d.olcum != 0 {
		t.Fatal("ilk açılışta ölçüldü")
	}
	// Durum diskte: yeniden açılan ajan aynı farkı yeniden postalamaz.
	d.sonuc["a"] = farkli("x")
	d.gece(0)
	d.Toplayici.d = nil
	d.gece(1)
	if len(d.posta.konular) != 1 || d.defter.yazim != 1 {
		t.Fatalf("yeniden açılınca tekrarlandı: %v", d.posta.konular)
	}
	if err := os.WriteFile(d.Dosya, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.Toplayici.d = nil
	d.gece(2)
	d.gece(3)
	if len(d.posta.konular) != 2 || d.defter.son != 1 {
		t.Fatalf("bozuk durumdan sonra var olan issue kullanılmalı: %v %+v", d.posta.konular, d.defter)
	}
}

// Sabah sunucu meşgulse ölçüm bekler, sürerken meşgul olursa sonucu atılır; öğleden sonra beklenmez.
func TestMesgulSunucu(t *testing.T) {
	d := yeniDunya(t)
	d.sonuc["a"] = farkli("x")
	d.saat = sabah
	d.Tur(t.Context(), true, false)
	d.Tur(t.Context(), false, true)
	d.mesgul = true
	d.Tur(t.Context(), false, false)
	if d.Toplayici.olcum != nil {
		t.Fatal("meşgulken ölçüm başladı")
	}
	d.mesgul = false
	d.Tur(t.Context(), false, false)
	if d.Toplayici.olcum == nil {
		t.Fatal("ölçüm başlamadı")
	}
	d.Tur(t.Context(), true, false)
	d.bak()
	if len(d.posta.konular) != 0 || !d.d.Sonraki.Equal(sabah.Add(time.Hour)) {
		t.Fatalf("yayın sırasındaki ölçüm kullanıldı: %v %s", d.posta.konular, d.d.Sonraki)
	}
	// Öğleden sonra takılı kalmış kayıt ve meşgul sunucu beklenmez; o turda işlenen kayıt yine beklenir.
	d.mesgul = true
	d.saat = sabah.Add(5 * time.Hour)
	d.Tur(t.Context(), true, true)
	if d.Toplayici.olcum != nil {
		t.Fatal("öğleden sonra kayıt işlenirken ölçüm başladı")
	}
	d.Tur(t.Context(), false, true)
	if d.Toplayici.olcum == nil {
		t.Fatal("öğleden sonra da bekliyor")
	}
	d.bak()
	if len(d.posta.konular) != 1 {
		t.Fatal("öğleden sonraki ölçüm kullanılmadı")
	}
}

func TestYazilamayanYenidenDenenir(t *testing.T) {
	d := yeniDunya(t)
	d.sonuc["a"] = farkli("x")
	d.posta.dus = true
	d.gece(0)
	if !d.d.Sonraki.Equal(sabah.Add(time.Hour)) || d.defter.yazim != 1 {
		t.Fatalf("posta düşünce bir saat sonra denenmeli: %s", d.d.Sonraki)
	}
	d.posta.dus, d.defter.dus = false, true
	d.sonuc["b"] = farkli("y")
	d.saat = sabah.Add(time.Hour)
	d.bak()
	d.defter.dus = false
	d.saat = sabah.Add(2 * time.Hour)
	d.bak()
	if len(d.posta.konular) != 1 || d.defter.yazim != 2 || !d.d.Sonraki.Equal(sabah.AddDate(0, 0, 1)) {
		t.Fatalf("%v %+v %s", d.posta.konular, d.defter, d.d.Sonraki)
	}
	d.posta.dus = true
	d.sonuc["a"] = farkli("z")
	d.saat = sabah.AddDate(0, 0, 1).Add(4 * time.Hour)
	d.bak()
	if !d.d.Sonraki.Equal(sabah.AddDate(0, 0, 2)) {
		t.Fatalf("öğleden sonraya deneme kaldı: %s", d.d.Sonraki)
	}
}

// Postası düşen haber yeniden denenir; o sabah haberi olmayan kaynağın kapanan farkı unutulmaz.
func TestDusenPostaOtekiKaynak(t *testing.T) {
	d := yeniDunya(t)
	d.Kaynaklar[1].KendiPostasi = false
	d.sonuc["a"] = farkli("x")
	d.gece(0)
	d.sonuc["a"], d.sonuc["b"], d.posta.dus = Sonuc{Durum: FarkYok}, farkli("y"), true
	d.geceSonu(1)
	d.sonuc["a"], d.posta.dus = farkli("x"), false
	d.gece(2)
	if len(d.posta.konular) != 2 || d.posta.konular[1] != "Gece farkı: a, b" {
		t.Fatalf("iki kaynak da haber olmalıydı: %v", d.posta.konular)
	}
	d.sonuc["a"], d.posta.dus = Sonuc{Durum: Kapali, Neden: "motor yok"}, true
	d.gece(3)
	d.posta.dus = false
	d.saat = d.saat.Add(time.Hour)
	d.bak()
	if len(d.posta.konular) != 3 || d.posta.konular[2] != "Gece farkı: a" {
		t.Fatalf("kapanan kaynağın düşen postası yeniden denenmeli: %v", d.posta.konular)
	}
}

// Posta gittikten sonra issue yazılırken ölen ajan açılınca aynı farkı yeniden postalamaz.
func TestPostadanSonraOlum(t *testing.T) {
	d := yeniDunya(t)
	d.sonuc["a"] = farkli("x")
	d.saat = sabah
	d.Toplayici.isle(t.Context(), sabah, []Sonuc{d.sonuc["a"], d.sonuc["b"]})
	d.Toplayici.d = nil
	d.gece(0)
	if len(d.posta.konular) != 1 {
		t.Fatalf("aynı fark iki kez postalandı: %v", d.posta.konular)
	}
}

// Ölçümde ya da yazımda panik ajanı düşürmez: kaynak okunamadı sayılır, öteki kaynaklar ölçülür, tur yeniden denenir.
func TestPanik(t *testing.T) {
	d := yeniDunya(t)
	bak := d.Kaynaklar[0].Bak
	d.Kaynaklar[0].Bak = func(context.Context) (Sonuc, error) { panic("kusur") }
	d.sonuc["b"] = farkli("y")
	d.geceSonu(0)
	if len(d.posta.konular) != 1 || !strings.Contains(d.posta.govde[0], "fark a: BEKLE — okunamadı") || len(d.defter.acik) != 1 {
		t.Fatalf("panik eden kaynak okunamadı sayılmalı: %v %+v", d.posta.govde, d.defter)
	}
	d.Kaynaklar[0].Bak = bak
	d.sonuc["a"] = farkli("x")
	d.Posta = nil // yazımda panik
	d.gece(1)
	if !d.d.Sonraki.Equal(d.saat.Add(time.Hour)) {
		t.Fatalf("yazılamayan tur yeniden denenmeli: %s", d.d.Sonraki)
	}
	d.Posta = d.posta
	d.saat = d.saat.Add(time.Hour)
	d.bak()
	if len(d.posta.konular) != 2 {
		t.Fatal("panikten sonra fark postalanmadı")
	}
}

func TestDefterKapali(t *testing.T) {
	d := yeniDunya(t)
	d.Defter = nil
	d.sonuc["a"] = farkli("x")
	d.gece(0)
	if len(d.posta.konular) != 1 {
		t.Fatal("posta gitmedi")
	}
	d.Defter = d.defter
	d.gece(1)
	if len(d.defter.acik) != 1 || len(d.posta.konular) != 1 {
		t.Fatal("anahtar açılınca süren farkın issue'su açılmalı, posta yinelenmemeli")
	}
}

// Elle kapatılan issue süren farkta yeniden açılmaz; fark kapanıp aynısı geri gelirse yeni issue açılır.
func TestElleKapatilanIssue(t *testing.T) {
	d := yeniDunya(t)
	d.sonuc["a"] = farkli("x")
	d.gece(0)
	clear(d.defter.acik)
	d.gece(1)
	if d.defter.yazim != 1 {
		t.Fatal("elle kapatılan issue yeniden açıldı")
	}
	d.sonuc["a"] = Sonuc{Durum: FarkYok}
	d.gece(2)
	d.sonuc["a"] = farkli("x")
	d.gece(3)
	if len(d.defter.acik) != 1 || d.defter.son != 2 {
		t.Fatalf("geri gelen farkın issue'su yok: %+v", d.defter)
	}
}

func TestPostaKonusu(t *testing.T) {
	d := yeniDunya(t)
	d.Kaynaklar = nil
	for i := range 4 {
		d.Kaynaklar = append(d.Kaynaklar, Kaynak{Ad: fmt.Sprintf("uzun-adli-kaynak-%d", i), Bak: func(context.Context) (Sonuc, error) { return farkli("x"), nil }})
	}
	d.gece(0)
	if !slices.Equal(d.posta.konular, []string{"Gece farkı: 4 kaynak"}) || rapor.Temiz(d.posta.konular[0]) != nil {
		t.Fatal(d.posta.konular)
	}
}

// Issue'nun sabit metni herkese açık süzgeçten geçmeli.
func TestGovdeTemiz(t *testing.T) {
	for _, s := range []Sonuc{{Durum: Fark}, farkli("x")} {
		for _, l := range govde(s) {
			if err := rapor.Temiz(l); err != nil {
				t.Errorf("%q: %v", l, err)
			}
		}
	}
}
