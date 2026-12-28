package akis

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/etiket"
	"github.com/skylab-kulubu/skylab-infra/toplu/hazirlik"
	"github.com/skylab-kulubu/skylab-infra/toplu/kapi"
	"github.com/skylab-kulubu/skylab-infra/toplu/urun"
)

var (
	// Okuyucunun ham hatası public iş özetine ya da günlüğüne taşınmaz.
	// Yanına yalnız duran kapının sabit listedeki adı ve varsa açık nedeni eklenir.
	ErrKanit = errors.New("ürünün kapsamı, testleri, imaj kanıtı veya sandbox doğrulanamadı")
	// ErrDegisiklikYok bir arıza değildir, plan işi bu durumda başarıyla biter.
	ErrDegisiklikYok = hazirlik.ErrDegisiklikYok
	errAyniKaynak    = hazirlik.ErrAyniKaynak

	errGirdi   = errors.New("koşu veya yayın girdileri geçersiz")
	errPlan    = errors.New("işin kimliği, planın özeti veya geçerlilik süresi uyuşmuyor")
	errDegisti = errors.New("onaylanan plan veya kapsam değişti, yeni plan gerekiyor")

	sha       = regexp.MustCompile(`^[0-9a-f]{40}$`)
	ozet      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	kullanici = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)
)

// Hazirla yalnız okur. Onay ekranı ve yapıt aynı okumadan üretilir.
func Hazirla(ctx context.Context, g Girdi, o Okuyucu) (Cikti, error) {
	ortam, err := g.ortam()
	if err != nil {
		return Cikti{}, err
	}
	return hesapla(ctx, g, o, ortam, g.Simdi.UTC())
}

// Dogrula onay sonrası yeniden seçim yapmaz. Önce onaya sunulan baytları
// ve koşu kimliğini doğrular, ardından sabit kaynakların kapılarını yeniden
// denetler. Tam yeniden koşu yeni bir plan ve yeni bir onay gerektirir.
func Dogrula(ctx context.Context, g Girdi, o Okuyucu, ham []byte, beklenen, kanitOzeti string) (Cikti, error) {
	ortam, err := g.ortam()
	if err != nil {
		return Cikti{}, err
	}
	if len(ham) > politika.EnBuyukPlan || plan.Ozet(ham) != beklenen || !ozet.MatchString(kanitOzeti) {
		return Cikti{}, errPlan
	}
	p, err := plan.Ayristir(ham)
	if err != nil || p.Tur != string(politika.Toplu) || p.Ortam != ortam || p.Kosu != g.Kosu ||
		p.Deneme != g.Deneme || p.KaynakCommit != g.KaynakCommit || p.AjanSurumu != g.AjanSurumu ||
		g.Simdi.Before(p.Olusturma) || !g.Simdi.Before(p.SonGecerlilik) || len(p.Urunler) != len(g.Urunler) {
		return Cikti{}, errPlan
	}
	g.Urunler = slices.Clone(g.Urunler)
	for i, u := range p.Urunler {
		if !g.Urunler[i].eslesir(u) {
			return Cikti{}, errPlan
		}
		g.Urunler[i].KaynakSHA = u.KaynakSHA
	}
	c, err := hesapla(ctx, g, o, ortam, p.Olusturma)
	if err != nil {
		return Cikti{}, err
	}
	if !bytes.Equal(c.Plan, ham) || c.KanitOzeti != kanitOzeti {
		return Cikti{}, errDegisti
	}
	return c, nil
}

func (g Girdi) ortam() (string, error) {
	if g.Kosu <= 0 || g.Deneme < 1 || !sha.MatchString(g.KaynakCommit) || g.AjanSurumu != AjanSurumu ||
		g.Simdi.IsZero() || len(g.Urunler) == 0 || len(g.Ekip) == 0 {
		return "", errGirdi
	}
	for _, ad := range g.Ekip {
		if !kullanici.MatchString(ad) {
			return "", errGirdi
		}
	}
	var ortam string
	goruldu := make(map[string]bool)
	for _, u := range g.Urunler {
		p, ok := politika.UrunBul(u.Ad)
		hedef, tabloda := urun.Bul(u.Ad)
		if !ok || !tabloda || p.Goc != (hedef.Goc != nil) || !p.Goc && len(g.YasakGoc) != 0 || goruldu[u.Ad] || (ortam != "" && ortam != p.Ortam) ||
			((g.GeriAl || u.KaynakSHA != "") && !sha.MatchString(u.KaynakSHA)) {
			return "", errGirdi
		}
		goruldu[u.Ad], ortam = true, p.Ortam
	}
	return ortam, nil
}

func (i Istek) eslesir(u plan.Urun) bool {
	return i.Ad == u.Ad && (i.KaynakSHA == "" || i.KaynakSHA == u.KaynakSHA)
}

func (k Kanit) gecerli() bool {
	if len(k.Kapsam) == 0 || k.UyariSayisi < 0 ||
		!slices.EqualFunc(k.Gocler, k.Urun.Gocler.Liste(), func(a Goc, b plan.Goc) bool { return a.Surum == b.Surum && a.SHA256 == b.SHA256 }) {
		return false
	}
	numaralar := make(map[int]bool)
	for _, pr := range k.Kapsam {
		if pr.No <= 0 || numaralar[pr.No] || !pr.AdlarGecerli() ||
			!sha.MatchString(pr.SHA) || !sha.MatchString(pr.BasSHA) || !ozet.MatchString(pr.KanitOzeti) {
			return false
		}
		numaralar[pr.No] = true
	}
	for _, no := range k.Girmeyen {
		if no <= 0 || numaralar[no] {
			return false
		}
		numaralar[no] = true
	}
	return k.Kapsam[len(k.Kapsam)-1].SHA == k.Urun.KaynakSHA
}

func hesapla(ctx context.Context, g Girdi, o Okuyucu, ortam string, zaman time.Time) (Cikti, error) {
	if o == nil || ctx.Err() != nil {
		return Cikti{}, ErrKanit
	}
	kanitlar, err := o.Oku(ctx, g)
	for _, bilinen := range []error{ErrDegisiklikYok, errAyniKaynak} {
		if errors.Is(err, bilinen) {
			return Cikti{}, bilinen
		}
	}
	if ad := kapi.Adi(err); ad != "" {
		if neden := kapi.AcikNeden(err); neden != "" {
			return Cikti{}, fmt.Errorf("%w (duran kapı: %s). %s", ErrKanit, ad, neden)
		}
		return Cikti{}, fmt.Errorf("%w (duran kapı: %s)", ErrKanit, ad)
	}
	if err != nil || ctx.Err() != nil || len(kanitlar) != len(g.Urunler) {
		return Cikti{}, ErrKanit
	}
	p := plan.Plan{
		Surum: plan.Surum, Tur: string(politika.Toplu), Ortam: ortam,
		Kosu: g.Kosu, Deneme: g.Deneme, KaynakCommit: g.KaynakCommit, AjanSurumu: g.AjanSurumu,
		Olusturma: zaman, SonGecerlilik: zaman.Add(politika.EnUzunPlanOmru),
	}
	kanitlar = slices.Clone(kanitlar)
	for i := range kanitlar {
		// Düzeltme işareti kaynaklardan okunmaz, yayını başlatan kişinin seçimidir.
		kanitlar[i].Urun.Duzeltme = g.Urunler[i].Duzeltme
		k := kanitlar[i]
		if !g.Urunler[i].eslesir(k.Urun) || !k.gecerli() || !g.GeriAl && (k.Surum == "" || k.SandboxSorunu != "") {
			return Cikti{}, ErrKanit
		}
		p.Urunler = append(p.Urunler, k.Urun)
	}
	ham, err := json.Marshal(p)
	if err != nil {
		return Cikti{}, errPlan
	}
	if _, err := plan.Ayristir(ham); err != nil {
		return Cikti{}, errPlan
	}
	c := Cikti{Plan: ham, Ozet: plan.Ozet(ham), Ortam: ortam, Kanitlar: kanitlar}
	// Ajanın plan biçimi ek alanları reddeder. Kapsam, geri alma kipi,
	// yayının gerçek olup olmadığı ve etiket denetiminin ekip listesi aynı işte ikinci bir özetle bağlanır.
	// Kaynak sınırından sonra birleşen PR'lar ve geri almada sandbox'ın hali bilgi amaçlıdır.
	bagli := slices.Clone(kanitlar)
	for i := range bagli {
		bagli[i].Girmeyen, bagli[i].SandboxSorunu = nil, ""
	}
	kanit, err := json.Marshal(struct {
		Plan     string
		GeriAl   bool
		Gercek   bool `json:",omitempty"`
		Ekip     []string
		Kanitlar []Kanit
	}{c.Ozet, g.GeriAl, g.Gercek, g.Ekip, bagli})
	if err != nil {
		return Cikti{}, ErrKanit
	}
	c.KanitOzeti = plan.Ozet(kanit)
	c.OnayMetni = onayMetni(c, p, g, kanitlar)
	return c, nil
}

func onayMetni(c Cikti, p plan.Plan, g Girdi, kanitlar []Kanit) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Plan SHA-256 `%s`\n\nKanıt SHA-256 `%s`\n\n", c.Ozet, c.KanitOzeti)
	kip := " · gölge pilot"
	if g.Gercek {
		kip = ""
	}
	fmt.Fprintf(&b, "## Toplu yayın%s\n\nKoşu %d, deneme %d, ortam `%s`, ajan `%s`. Plan %s anına kadar geçerli.\n\n",
		kip, p.Kosu, p.Deneme, p.Ortam, p.AjanSurumu, p.SonGecerlilik.Format(time.RFC3339))
	if g.Gercek {
		b.WriteString("**Onay verilince bu plan canlıya çıkar.** Production dalı ilerler, test edilmiş imaj terfi eder, sunucu yeni imaja geçer.\n\n")
	}
	if g.GeriAl {
		b.WriteString("**Geri alma yayını.** Hedef önceki bir kaynak ağacıdır.\n\n")
	}
	for _, k := range kanitlar {
		u := k.Urun
		fmt.Fprintf(&b, "### %s\n\nKaynak `%s`, ağaç `%s`.\n\nProduction başı `%s`.\n\nİmaj `%s` → `%s`.\n\n",
			u.Ad, u.KaynakSHA, u.Agac, u.OncekiProduction, u.OncekiOzet, u.HedefOzet)
		if u.Duzeltme {
			b.WriteString("**Düzeltme yayını: site şu an sağlıksız.** Yayından önceki sağlık denetimi yalnız bilgi olarak yazılır, yayını durdurmaz. " +
				"Yayın tutmazsa önceki imaja kendiliğinden dönülmez, bir kişinin bakması gerekir. Ajan siteyi sağlıklı bulursa yayını başlatmaz.\n\n")
		}
		b.WriteString("**Kapsam**\n\n")
		for _, pr := range k.Kapsam {
			fmt.Fprintf(&b, "- [#%d](https://github.com/%s/%s/pull/%d) · Yazar `%s` · Birleştiren `%s` · `%.12s`\n",
				pr.No, politika.Sahip, u.Ad, pr.No, pr.Yazar, pr.Birlestiren, pr.SHA)
		}
		b.WriteString("\n" + baskasininkiler(k.Kapsam) + "\n**Girmeyen PR'lar**")
		if len(k.Girmeyen) == 0 {
			b.WriteString(" yok")
		}
		for _, no := range k.Girmeyen {
			fmt.Fprintf(&b, " #%d", no)
		}
		b.WriteString("\n\n" + gocMetni(k))
		if g.GeriAl && u.Gocler != nil {
			b.WriteString("Göçler geri alınmaz, veritabanı bugünkü şemasında kalır.\n\n")
		}
		hedef, _ := urun.Bul(u.Ad)
		if len(hedef.YanImajlar) > 0 {
			fmt.Fprintf(&b, "**Öteki imajlar** · Aynı kaynaktan çıkan %s de `production` etiketini alır. Bu yayın onları sunucuya koymaz.\n\n",
				kod(strings.Join(hedef.YanImajlar, ", ")))
		}
		sandbox := ", imaj kanıtı ve sandbox geçti."
		switch {
		case hedef.SandboxSaglik == "":
			sandbox = " ve imaj kanıtı geçti. Ürünün sandbox'ı yok, yayın önce orada denenmedi."
		case hedef.SandboxSayfa == "":
			sandbox = ", imaj kanıtı ve sandbox sağlığı geçti. Sandbox'ın hangi derlemeyi çalıştırdığı okunamıyor."
		}
		if k.SandboxSorunu != "" {
			sandbox = " ve imaj kanıtı geçti. Sandbox " + k.SandboxSorunu + " (geri almada yalnız bilgi)."
		}
		fmt.Fprintf(&b, "**Kapı sonuçları** · Kaynak geçmişi, kapsam, etiketler, bağımlılıklar, CI%s Uyarı sayısı %d.\n\n", sandbox, k.UyariSayisi)
	}
	for _, k := range kanitlar {
		switch {
		case g.GeriAl:
			b.WriteString("**Sürüm** · Geri alma yeni sürüm açmaz.\n\n")
		case k.SurumNotu == "":
			fmt.Fprintf(&b, "**Sürüm** · Kaynağın sürümü zaten açık: `%s`.\n\n", k.Surum)
		default: // Her satırı "- ", "### " ya da sabit bir metinle başladığından not kod bloğunu kapatamaz.
			fmt.Fprintf(&b, "**Sürüm** · Yayın doğrulanınca `%s` açılır. Notun tam metni:\n\n```text\n%s```\n\n", k.Surum, k.SurumNotu)
		}
	}
	if g.Gercek {
		if slices.ContainsFunc(kanitlar, func(k Kanit) bool { return k.Urun.Gocler.Var() }) {
			b.WriteString(gocluSon(kanitlar, func(ad string) bool {
				u, _ := politika.UrunBul(ad)
				return u.Veritabani.Duzen == politika.GocAyriIs
			}))
			return b.String()
		}
		b.WriteString("**Beklenen kesinti** · Yeni kopya sağlıklı olunca eskisi kapanır, kesinti beklenmez.\n\n")
		b.WriteString("**Geri alma planı** · Yeni imaj sunucuda tutmazsa ajan önceki özete döner (düzeltme yayınında dönmez). Sonradan geri almak için iş akışı `geri_al` ile çalıştırılır.\n")
		return b.String()
	}
	b.WriteString("**Beklenen kesinti** · Gölge doğrulama ürünlere yazmaz ve kesinti oluşturmaz.\n\n")
	b.WriteString("**Geri alma planı** · Bu koşu dağıtım yapmaz. Gerçek yayında doğrulama başarısızsa önceki imaj özeti ve sağlık durumu doğrulanır.\n")
	return b.String()
}

const gocluGeriAlma = "**Beklenen kesinti** · Eski kopya, göçler bitip yeni kopya sağlıklı olana kadar çalışır. " +
	"Göç, dokunduğu tabloyu kilitlediği sürece o tabloyu kullanan istekler bekler. Ağır göçte bu uzun sürebilir.\n\n" +
	"**Geri alma planı** · Yayın göç taşıdığı için yeni imaj sunucuda tutmazsa ajan önceki imaja **kendiliğinden dönmez**. " +
	"Durur, adımları dağıtım kaydına, komutların tamamını sunucuya yazar. Bir kişi oradan sürdürür. Göçler geri alınmaz. " +
	"Önceki imajın yeni şemayla **açıldığı** kendi kaynağından doğrulandı, sorgularının çalıştığı doğrulanmadı: " +
	"sütun, tablo ya da işlev kaldıran bir göçten sonra önceki imaj açılsa da hata verebilir. Yayından önce veritabanının şifreli dökümü alınır. " +
	"Sonradan geri almak için iş akışı `geri_al` ile çalıştırılır.\n"

const ayriIsGeriAlma = "**Beklenen kesinti** · Göçler dağıtımdan önce ayrı bir işte uygulanır, o sırada eski kopya çalışır. " +
	"Göç, dokunduğu tabloyu kilitlediği sürece o tabloyu kullanan istekler bekler. Yeni kopya sağlıklı olunca eskisi kapanır.\n\n" +
	"**Geri alma planı** · Göç işi tutmazsa yeni imaj **hiç dağıtılmaz**, eski kopya çalışmayı sürdürür. Göç yarıda kaldıysa ajan durur, " +
	"adımları dağıtım kaydına, komutların tamamını sunucuya yazar, bir kişi oradan sürdürür. Göçler bittikten sonra yeni imaj tutmazsa ajan " +
	"önceki imaja kendiliğinden döner. Ağır göç taşıyan yayında ve düzeltme yayınında dönmez. Göçler geri alınmaz. " +
	"Önceki imajın yeni şemayla **açıldığı** kendi kaynağından doğrulandı, sorgularının çalıştığı doğrulanmadı: " +
	"sütun, tablo ya da işlev kaldıran bir göçten sonra önceki imaj açılsa da hata verebilir. Yayından önce veritabanının şifreli dökümü alınır. " +
	"Sonradan geri almak için iş akışı `geri_al` ile çalıştırılır.\n"

// gocluSon göç taşıyan yayının onay metninin sonudur. Yalnız iki düzen aynı yayında birleşirse ürünler ayrı ayrı yazılır.
func gocluSon(kanitlar []Kanit, ayri func(ad string) bool) string {
	var acilista, ayriIs []string
	for _, k := range kanitlar {
		switch {
		case !k.Urun.Gocler.Var():
		case ayri(k.Urun.Ad):
			ayriIs = append(ayriIs, kod(k.Urun.Ad))
		default:
			acilista = append(acilista, kod(k.Urun.Ad))
		}
	}
	switch {
	case len(ayriIs) == 0:
		return gocluGeriAlma
	case len(acilista) == 0:
		return ayriIsGeriAlma
	}
	return "**Göçünü açılırken uygulayanlar** · " + strings.Join(acilista, ", ") + "\n\n" + gocluGeriAlma +
		"\n**Göçü ayrı işte uygulananlar** · " + strings.Join(ayriIs, ", ") + "\n\n" + ayriIsGeriAlma
}

// gocMetni ürünün göçlerini ve göç denetiminin sonuçlarını listeler. Gerekçeler göç dosyasından gelir.
func gocMetni(k Kanit) string {
	g := k.Urun.Gocler
	if len(k.Gocler) == 0 && (g == nil || len(g.Yasak) == 0) {
		return "**Göçler ve lint** · Göç yok, lint gerekmiyor.\n\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**Göçler ve lint** · Production dalının son göçü `%s`.\n\n", g.ProductionSon)
	for _, x := range k.Gocler {
		ne := "yeni"
		if x.KaynaktaYok {
			ne = "bu kaynakta yok, veritabanında kalmış olabilir"
		} else if x.Surum <= g.ProductionSon {
			ne = "production dalında, sunucuda doğrulanmadı"
		}
		kilit := "yazılmamış, bütün tablolara bakılır"
		if len(x.Kilit) > 0 {
			kilit = kod(strings.Join(x.Kilit, ", "))
		}
		lint := "geçti"
		if x.LintDisi {
			lint = "**bakılmadı** (denetimden önce birleşmiş)"
		}
		fmt.Fprintf(&b, "- %s · %s · dosya SHA-256 `%s` · kilitlediği tablolar: %s · lint %s · doğrulama sorgusu var\n",
			kod(x.Dosya), ne, x.SHA256, kilit, lint)
		if x.Agir {
			b.WriteString("  - **Ağır olabilir:** tablosunu uzun süre kilitleyebilir\n")
		}
		for _, i := range x.Istisnalar {
			fmt.Fprintf(&b, "  - Kilit kuralından muaf: %s\n", kod(i))
		}
	}
	for _, x := range g.Yasak {
		fmt.Fprintf(&b, "- Yasak göç `%s`: bu yayında yok, ajan veritabanında da olmadığını denetler\n", x.Surum)
	}
	return b.String() + "\n"
}

// kod depodan gelen metni onay ekranında düz metin olarak gösterir.
func kod(s string) string {
	s = strings.Join(strings.Fields(strings.ReplaceAll(s, "`", "'")), " ")
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return "`" + s + "`"
}

// baskasininkiler onaylayana, kendisinin yazmadığı ya da birleştirmediği değişiklikleri söyler. İzinli botların PR'ları
// yazar yönünden sayılmaz.
func baskasininkiler(kapsam []PR) string {
	var b strings.Builder
	for _, pr := range kapsam {
		bot := slices.ContainsFunc(etiket.VarsayilanBotlar, func(ad string) bool { return strings.EqualFold(ad, pr.Yazar) })
		if (bot || politika.OnaylayiciAdi(pr.Yazar)) && politika.OnaylayiciAdi(pr.Birlestiren) {
			continue
		}
		fmt.Fprintf(&b, " #%d (`%s`, birleştiren `%s`)", pr.No, pr.Yazar, pr.Birlestiren)
	}
	if b.Len() == 0 {
		return "**Başkasının değişikliği** yok\n"
	}
	return "**Başkasının değişikliği**" + b.String() + ". Yayından önce sahibine sorun.\n"
}
