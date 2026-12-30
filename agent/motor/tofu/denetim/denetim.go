// Package denetim, depodaki OpenTofu yapılandırmasının güvenlik kurallarına uyup uymadığını denetler. Aynı denetim
// hem PR'da (CI) hem sunucuda, ajan bir commit'in yapılandırmasını OpenTofu'ya vermeden hemen önce koşar.
//
// Neden: ajan bu yapılandırmayı sunucuda, OpenBao ve Dokploy'a erişimi olan bir süreçle yorumlar. OpenTofu dili
// sunucudaki dosyaları okuyabilir (file, templatefile), dış komut koşabilir (external veri kaynağı, provisioner),
// başka adreslere istek atabilir (http veri kaynağı) ve state'in yerini ya da şifrelemesini değiştirebilir (backend,
// encryption). Bunların hiçbiri platform ayarı için gerekmez; hepsi yasak. Sağlayıcılar yalnız ajanın gömülü
// listesinden ve sabit sürümle gelir.
package denetim

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/sabitler"
)

// Bulgu bir kural ihlalidir. Dosya deponun köküne göre yoldur.
type Bulgu struct {
	Dosya string
	Satir int
	Kural string
	Ileti string
}

func (b Bulgu) String() string {
	// Dosya adı tırnaklı basılır: yeni satır taşıyan bir ad CI günlüğüne komut satırı sokamasın.
	if b.Satir > 0 {
		return fmt.Sprintf("%q:%d: [%s] %q", b.Dosya, b.Satir, b.Kural, b.Ileti)
	}
	return fmt.Sprintf("%q: [%s] %q", b.Dosya, b.Kural, b.Ileti)
}

// Kurallar (bulgu kimlikleri).
const (
	KuralDosya       = "dosya"       // izinsiz dosya türü, bağlantı ya da yer
	KuralSozdizimi   = "sozdizimi"   // HCL ayrıştırılamadı
	KuralBlok        = "blok"        // izinsiz blok türü
	KuralTerraform   = "terraform"   // terraform bloğu kuralı (backend, encryption, sürüm)
	KuralSaglayici   = "saglayici"   // izinsiz sağlayıcı ya da sürüm
	KuralKaynak      = "kaynak"      // izinsiz kaynak ya da veri kaynağı türü
	KuralProvisioner = "provisioner" // provisioner ya da connection
	KuralModul       = "modul"       // modül kaynağı yerel değil
	KuralIslev       = "islev"       // dosya okuyan işlevlerde güvensiz yol, yasak işlev
	KuralKimlik      = "kimlik"      // sağlayıcı ayarında sabit değer ya da gizli/geçici olmayan değişken
	KuralKilit       = "kilit"       // .terraform.lock.hcl
	KuralKok         = "kok"         // bilinmeyen kök ya da eksik kök
	KuralTekrar      = "tekrar"      // aynı blok birden çok kez
	KuralVeri        = "veri"        // veri taşıyan kaynak silinmeye karşı korunmuyor
	KuralImaj        = "imaj"        // Docker uygulamasının imajı yazılmamış ya da OpenTofu yönetiminde
	KuralIcKimlik    = "ic-kimlik"   // Dokploy kimliği depoda düz yazılmış ya da değişkeni gizli değil
)

// izinliUstBloklar bir .tf dosyasının üst düzeyinde olabilecek bloklardır.
var izinliUstBloklar = []string{"terraform", "provider", "resource", "data", "module", "variable", "output", "locals",
	"import", "moved", "removed", "check"}

// dosyaIslevleri ilk bağımsız değişkeni bir dosya yolu olan işlevlerdir.
var dosyaIslevleri = []string{"file", "filebase64", "filebase64sha256", "filebase64sha512", "filemd5", "filesha1",
	"filesha256", "filesha512", "fileexists"}

// yasakIslevler hiç kullanılamaz. pathexpand kullanıcının ev dizinini açar. templatefile ve templatestring bir metni
// şablon olarak yorumlar ve şablonun içinden her işlev çağrılabilir: depodaki bir metin dosyası ya da kaçışlı bir dize
// file("/etc/…") çağırıp yol kuralını aşardı.
// fileset deseni yolla birleştirir; desendeki ".." dizinin dışındaki dosya adlarını listeler.
// timestamp, plantimestamp, uuid ve bcrypt her planda farklı değer üretir: onaylanan plan hiçbir zaman yeniden aynı
// hesaplanamaz.
var yasakIslevler = []string{"pathexpand", "templatefile", "templatestring", "fileset", "timestamp", "plantimestamp",
	"uuid", "bcrypt"}

// Denetle depo kökündeki (depo) tofu/ dizinini denetler. Bulgular dosya ve satır sırasıyla döner; hata yalnız dosya
// sistemi okunamadığında döner.
func Denetle(depo string) ([]Bulgu, error) {
	d := &denetci{depo: depo, kokler: map[string]*kokDurumu{}, moduller: map[string]*modulDurumu{}}
	for _, k := range sabitler.Kokler {
		d.kokler[k.Dizin] = &kokDurumu{kok: k}
	}
	ayarDizini := filepath.Join(depo, filepath.FromSlash(sabitler.AyarDizini))
	if _, err := os.Lstat(ayarDizini); errors.Is(err, fs.ErrNotExist) {
		// Depoda OpenTofu yapılandırması yoksa denetlenecek bir şey yok; ama gömülü kökler eksik sayılır.
		for dz := range d.kokler {
			d.ekle(dz, 0, KuralKok, "kök dizini yok")
		}
		return d.sirali(), nil
	}
	err := filepath.WalkDir(ayarDizini, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		goreli, _ := filepath.Rel(depo, p)
		goreli = filepath.ToSlash(goreli)
		if e.Type()&fs.ModeSymlink != 0 {
			d.ekle(goreli, 0, KuralDosya, "sembolik bağlantı yasak")
			return nil
		}
		if e.IsDir() {
			if strings.HasPrefix(e.Name(), ".") && p != ayarDizini {
				d.ekle(goreli, 0, KuralDosya, "gizli dizin yasak (ör. .terraform)")
				return fs.SkipDir
			}
			return nil
		}
		if !e.Type().IsRegular() {
			d.ekle(goreli, 0, KuralDosya, "düz dosya değil")
			return nil
		}
		return d.dosya(goreli, p)
	})
	if err != nil {
		return nil, err
	}
	d.kokleriBitir()
	return d.sirali(), nil
}

type kokDurumu struct {
	kok        sabitler.Kok
	tfVar      bool
	terraform  int
	backend    bool
	encryption bool
	surum      bool
	gerekli    map[string]string // yerel ad → kaynak
	kilit      bool
	// degiskenler: değişken adı → gizli ve geçici mi; saglayiciDegiskenleri: sağlayıcı ayarında kullanılanlar.
	degiskenler           map[string]bool
	degiskenSayisi        map[string]int
	saglayiciDegiskenleri map[string]int
	// hassas: değişken adı → sensitive = true ve varsayılansız mı; kimlikDegiskenleri: iç kimlik taşıyanlar.
	hassas             map[string]bool
	kimlikDegiskenleri []string
	kaynakTurleri      []turKullanimi
}

type turKullanimi struct {
	dosya string
	satir int
	tur   string
	veri  bool
}

type denetci struct {
	depo     string
	kokler   map[string]*kokDurumu
	bulgular []Bulgu
	// moduller: modül dizini → kimlik taşıyan ve varsayılanı olan değişkenler; cagrilar: bütün modül çağrıları.
	moduller map[string]*modulDurumu
	cagrilar []modulCagrisi
}

type modulDurumu struct {
	kimlik     map[string]bool
	varsayilan map[string]int // değişken adı → satır
	dosyalar   map[string]string
}

type modulCagrisi struct {
	dosya, hedef string
	kok          *kokDurumu
	govde        *hclsyntax.Body
}

func (d *denetci) modul(dz string) *modulDurumu {
	m := d.moduller[dz]
	if m == nil {
		m = &modulDurumu{kimlik: map[string]bool{}, varsayilan: map[string]int{}, dosyalar: map[string]string{}}
		d.moduller[dz] = m
	}
	return m
}

func (d *denetci) ekle(dosya string, satir int, kural, ileti string) {
	// Bir iç kimliği birden çok denetim görebilir; satır başına bir bulgu yeter.
	if kural == KuralIcKimlik && satir > 0 && slices.ContainsFunc(d.bulgular, func(b Bulgu) bool {
		return b.Kural == kural && b.Dosya == dosya && b.Satir == satir
	}) {
		return
	}
	d.bulgular = append(d.bulgular, Bulgu{Dosya: dosya, Satir: satir, Kural: kural, Ileti: ileti})
}

func (d *denetci) sirali() []Bulgu {
	sort.SliceStable(d.bulgular, func(i, j int) bool {
		if d.bulgular[i].Dosya != d.bulgular[j].Dosya {
			return d.bulgular[i].Dosya < d.bulgular[j].Dosya
		}
		return d.bulgular[i].Satir < d.bulgular[j].Satir
	})
	return d.bulgular
}

// kokBul bir dosyanın ait olduğu kökü bulur; modül dizinindeyse modul=true.
func (d *denetci) kokBul(goreli string) (k *kokDurumu, modul bool) {
	dz := path.Dir(goreli)
	if strings.HasPrefix(dz+"/", sabitler.ModulDizini+"/") {
		return nil, true
	}
	return d.kokler[dz], false
}

func (d *denetci) dosya(goreli, tam string) error {
	ad := path.Base(goreli)
	// OpenTofu "." ile başlayan, "~" ile biten ve "#…#" biçimindeki dosyaları yok sayar. Denetim bunları okursa iki
	// taraf farklı yapılandırma görür (ör. değişkeni yalnız denetimin gördüğü bir dosyada gizli bildirmek).
	if (strings.HasPrefix(ad, ".") && ad != ".terraform.lock.hcl" && !(ad == ".tflint.hcl" && path.Dir(goreli) == sabitler.AyarDizini)) ||
		strings.HasSuffix(ad, "~") || (len(ad) > 1 && strings.HasPrefix(ad, "#") && strings.HasSuffix(ad, "#")) {
		d.ekle(goreli, 0, KuralDosya, "OpenTofu'nun yok saydığı dosya adı yasak (. ile başlayan, ~ ile biten, #…#)")
		return nil
	}
	switch {
	case strings.HasSuffix(ad, ".md"):
		b, err := os.ReadFile(tam)
		if err != nil {
			return err
		}
		d.kimlikGibi(goreli, b)
		return nil
	case ad == ".terraform.lock.hcl":
		k, _ := d.kokBul(goreli)
		if k == nil {
			d.ekle(goreli, 0, KuralKilit, "kilit dosyası yalnız kök dizininde olur")
			return nil
		}
		k.kilit = true
		return d.kilitDosyasi(goreli, tam)
	case ad == ".tflint.hcl" && path.Dir(goreli) == sabitler.AyarDizini:
		return nil
	case strings.HasSuffix(ad, ".tf"):
		if ad == "override.tf" || strings.HasSuffix(ad, "_override.tf") {
			d.ekle(goreli, 0, KuralDosya, "override dosyası yasak (yapılandırmayı gizlice değiştirir)")
			return nil
		}
	default:
		// .tofu ve .tofu.json, aynı adlı .tf dosyasını OpenTofu'da gizlice geçersiz kılar; .tf.json, .tfvars, state ve
		// plan dosyaları, başka her şey yasak.
		d.ekle(goreli, 0, KuralDosya, "izinsiz dosya türü (yalnız .tf, .md, .terraform.lock.hcl)")
		return nil
	}
	k, modul := d.kokBul(goreli)
	if k == nil && !modul {
		d.ekle(goreli, 0, KuralKok, "bu dizin ajanın bildiği bir kök ya da tofu/moduller altı değil")
		return nil
	}
	b, err := os.ReadFile(tam)
	if err != nil {
		return err
	}
	d.kimlikGibi(goreli, b)
	f, diags := hclsyntax.ParseConfig(b, goreli, hcl.InitialPos)
	if diags.HasErrors() {
		for _, x := range diags {
			satir := 0
			if x.Subject != nil {
				satir = x.Subject.Start.Line
			}
			d.ekle(goreli, satir, KuralSozdizimi, x.Summary)
		}
		return nil
	}
	if k != nil {
		k.tfVar = true
	}
	govde := f.Body.(*hclsyntax.Body)
	d.govde(goreli, govde, k, modul)
	return nil
}

func satirOf(r hcl.Range) int { return r.Start.Line }

func (d *denetci) govde(dosya string, g *hclsyntax.Body, k *kokDurumu, modul bool) {
	if len(g.Attributes) > 0 {
		for _, a := range g.Attributes {
			d.ekle(dosya, satirOf(a.SrcRange), KuralBlok, "üst düzeyde öznitelik olamaz")
		}
	}
	for _, b := range g.Blocks {
		if !slices.Contains(izinliUstBloklar, b.Type) {
			d.ekle(dosya, satirOf(b.TypeRange), KuralBlok, "izinsiz blok türü: "+b.Type)
			continue
		}
		switch b.Type {
		case "terraform":
			d.terraformBlogu(dosya, b, k, modul)
		case "provider":
			if modul {
				d.ekle(dosya, satirOf(b.TypeRange), KuralSaglayici, "modülde provider bloğu olamaz; sağlayıcıyı kök verir")
			}
			d.saglayiciBlogu(dosya, b, k)
		case "resource", "data":
			d.kaynakBlogu(dosya, b, k)
		case "module":
			d.modulBlogu(dosya, b, k)
		case "variable":
			d.degiskenBlogu(dosya, b, k)
		case "import":
			// İçe aktarma hedefinin türü de kökün izin listesinden geçer (ajan yapılandırma üretmez; yine de hedef türü
			// açıkça sınırlı).
			if a, ok := b.Body.Attributes["to"]; ok {
				t, diags := hcl.AbsTraversalForExpr(a.Expr)
				tur := ""
				if !diags.HasErrors() {
					tur = importTuru(t)
				}
				switch {
				case tur == "":
					d.ekle(dosya, satirOf(a.SrcRange), KuralKaynak, "import hedefi durağan bir kaynak adresi olmalı")
				case tur != "terraform_data" && !turIzinli(k, tur, false):
					d.ekle(dosya, satirOf(a.SrcRange), KuralKaynak, "import hedefi "+tur+": kökün izinli türler listesinde değil")
				}
				if id, ok := b.Body.Attributes["id"]; ok && strings.HasPrefix(tur, "dokploy_") {
					d.icKimlik(dosya, "import id", id.Expr, k)
				}
				if a, ok := b.Body.Attributes["identity"]; ok {
					d.ekle(dosya, satirOf(a.SrcRange), KuralIcKimlik, "import identity yasak; id = var.<ad> kullanılır")
				}
			}
		case "check":
			for _, ic := range b.Body.Blocks {
				switch ic.Type {
				case "data":
					d.kaynakBlogu(dosya, ic, k)
				case "assert":
				default:
					d.ekle(dosya, satirOf(ic.TypeRange), KuralBlok, "check içinde izinsiz blok: "+ic.Type)
				}
			}
		}
		d.icBloklar(dosya, b.Body)
		d.ifadeler(dosya, b.Body)
		d.duzKimlikler(dosya, b.Body)
	}
}

// icBloklar her derinlikte provisioner ve connection bloklarını yasaklar.
func (d *denetci) icBloklar(dosya string, g *hclsyntax.Body) {
	for _, b := range g.Blocks {
		tur := b.Type
		if tur == "dynamic" && len(b.Labels) == 1 {
			tur = b.Labels[0]
		}
		if tur == "provisioner" || tur == "connection" {
			d.ekle(dosya, satirOf(b.TypeRange), KuralProvisioner, tur+" yasak (sunucuda komut koşar ya da bağlanır)")
		}
		d.icBloklar(dosya, b.Body)
	}
}

func (d *denetci) terraformBlogu(dosya string, b *hclsyntax.Block, k *kokDurumu, modul bool) {
	if k != nil {
		k.terraform++
	}
	for ad, a := range b.Body.Attributes {
		switch ad {
		case "required_version":
			if k != nil {
				k.surum = true
			}
		default:
			d.ekle(dosya, satirOf(a.SrcRange), KuralTerraform, "terraform içinde izinsiz öznitelik: "+ad)
		}
	}
	for _, ic := range b.Body.Blocks {
		switch ic.Type {
		case "required_providers":
			d.gerekliSaglayicilar(dosya, ic, k)
		case "backend":
			if modul || k == nil {
				d.ekle(dosya, satirOf(ic.TypeRange), KuralTerraform, "modülde backend olamaz")
				continue
			}
			if len(ic.Labels) != 1 || ic.Labels[0] != "local" || len(ic.Body.Attributes) > 0 || len(ic.Body.Blocks) > 0 {
				d.ekle(dosya, satirOf(ic.TypeRange), KuralTerraform, `backend yalnız boş "local" olur; yolu ajan verir`)
				continue
			}
			k.backend = true
		case "encryption":
			if modul || k == nil {
				d.ekle(dosya, satirOf(ic.TypeRange), KuralTerraform, "modülde encryption olamaz")
				continue
			}
			if !zorunluSifreleme(ic.Body) {
				d.ekle(dosya, satirOf(ic.TypeRange), KuralTerraform,
					"encryption yalnız state { enforced = true } ve plan { enforced = true } taşır; anahtarı ve yöntemi ajan verir")
				continue
			}
			k.encryption = true
		default:
			// cloud, provider_meta, experiments ve bilinmeyen her şey.
			d.ekle(dosya, satirOf(ic.TypeRange), KuralTerraform, "terraform içinde izinsiz blok: "+ic.Type)
		}
	}
}

// zorunluSifreleme encryption gövdesinin tam olarak state ve plan için enforced = true olduğunu denetler.
func zorunluSifreleme(g *hclsyntax.Body) bool {
	if len(g.Attributes) != 0 || len(g.Blocks) != 2 {
		return false
	}
	gorulen := map[string]bool{}
	for _, b := range g.Blocks {
		if (b.Type != "state" && b.Type != "plan") || len(b.Labels) != 0 || gorulen[b.Type] || len(b.Body.Blocks) != 0 {
			return false
		}
		gorulen[b.Type] = true
		a, ok := b.Body.Attributes["enforced"]
		if !ok || len(b.Body.Attributes) != 1 {
			return false
		}
		v, diags := a.Expr.Value(nil)
		if diags.HasErrors() || v.Type() != cty.Bool || !v.IsKnown() || v.IsNull() || !v.True() {
			return false
		}
	}
	return gorulen["state"] && gorulen["plan"]
}

func (d *denetci) gerekliSaglayicilar(dosya string, b *hclsyntax.Block, k *kokDurumu) {
	if len(b.Body.Blocks) > 0 {
		d.ekle(dosya, satirOf(b.TypeRange), KuralSaglayici, "required_providers içinde blok olamaz")
	}
	for yerel, a := range b.Body.Attributes {
		v, diags := a.Expr.Value(nil)
		if diags.HasErrors() || !v.Type().IsObjectType() {
			d.ekle(dosya, satirOf(a.SrcRange), KuralSaglayici, yerel+": source ve version taşıyan sabit bir nesne olmalı")
			continue
		}
		dize := func(ad string) string {
			if !v.Type().HasAttribute(ad) {
				return ""
			}
			x := v.GetAttr(ad)
			if x.IsNull() || !x.IsKnown() || x.Type() != cty.String {
				return ""
			}
			return x.AsString()
		}
		for ad := range v.Type().AttributeTypes() {
			if ad != "source" && ad != "version" {
				d.ekle(dosya, satirOf(a.SrcRange), KuralSaglayici, yerel+": izinsiz alan "+ad)
			}
		}
		kaynak := dize("source")
		s, ok := sabitler.SaglayiciBul(kaynak)
		if !ok {
			d.ekle(dosya, satirOf(a.SrcRange), KuralSaglayici, yerel+": sağlayıcı ajanın izinli listesinde değil")
			continue
		}
		if yerel != s.Tur {
			d.ekle(dosya, satirOf(a.SrcRange), KuralSaglayici, yerel+": yerel ad sağlayıcının türüyle aynı olmalı ("+s.Tur+")")
		}
		if surum := dize("version"); surum != "= "+s.Surum {
			d.ekle(dosya, satirOf(a.SrcRange), KuralSaglayici, yerel+": sürüm tam olarak \"= "+s.Surum+"\" olmalı")
		}
		if k != nil {
			if !slices.Contains(k.kok.Saglayicilar, s.Kaynak) {
				d.ekle(dosya, satirOf(a.SrcRange), KuralSaglayici, yerel+": bu kök bu sağlayıcıyı kullanamaz")
			}
			if k.gerekli == nil {
				k.gerekli = map[string]string{}
			}
			k.gerekli[yerel] = s.Kaynak
		}
	}
}

func (d *denetci) saglayiciBlogu(dosya string, b *hclsyntax.Block, k *kokDurumu) {
	if len(b.Labels) != 1 {
		d.ekle(dosya, satirOf(b.TypeRange), KuralSaglayici, "provider bloğu tek etiket taşır")
		return
	}
	s, ok := saglayiciTuru(b.Labels[0])
	if !ok {
		d.ekle(dosya, satirOf(b.TypeRange), KuralSaglayici, "izinsiz sağlayıcı: "+b.Labels[0])
		return
	}
	for _, ic := range b.Body.Blocks {
		d.ekle(dosya, satirOf(ic.TypeRange), KuralKimlik, "provider bloğunda iç blok olamaz: "+ic.Type)
	}
	for ad, a := range b.Body.Attributes {
		if ad == "alias" {
			v, diags := a.Expr.Value(nil)
			if diags.HasErrors() || v.Type() != cty.String || v.IsNull() {
				d.ekle(dosya, satirOf(a.SrcRange), KuralKimlik, "alias sabit bir dize olmalı")
			}
			continue
		}
		// Sağlayıcı ayarı yalnız ajanın verdiği değişkenin kendisi olur (ifade, işlev, birleştirme yok): adresi ve
		// anahtarı başka bir yere yönlendirmek mümkün olmasın.
		beklenen, ok := s.Ayarlar[ad]
		if !ok {
			d.ekle(dosya, satirOf(a.SrcRange), KuralKimlik, ad+": bu sağlayıcıda izinli bir ayar değil")
			continue
		}
		t, diags := hcl.AbsTraversalForExpr(a.Expr)
		adi, isim := hcl.TraverseAttr{}, false
		if !diags.HasErrors() && len(t) == 2 && t.RootName() == "var" {
			adi, isim = t[1].(hcl.TraverseAttr)
		}
		if !isim || adi.Name != beklenen {
			d.ekle(dosya, satirOf(a.SrcRange), KuralKimlik, ad+": yalnız var."+beklenen+" olabilir (ifade ya da sabit değer yok)")
			continue
		}
		if k != nil {
			if k.saglayiciDegiskenleri == nil {
				k.saglayiciDegiskenleri = map[string]int{}
			}
			k.saglayiciDegiskenleri[adi.Name] = satirOf(a.SrcRange)
		}
	}
}

func saglayiciTuru(tur string) (sabitler.Saglayici, bool) {
	for _, s := range sabitler.Saglayicilar {
		if s.Tur == tur {
			return s, true
		}
	}
	return sabitler.Saglayici{}, false
}

func izinliTur(tur string) bool {
	for _, s := range sabitler.Saglayicilar {
		if s.Tur == tur {
			return true
		}
	}
	return false
}

func (d *denetci) kaynakBlogu(dosya string, b *hclsyntax.Block, k *kokDurumu) {
	if len(b.Labels) != 2 {
		d.ekle(dosya, satirOf(b.TypeRange), KuralBlok, b.Type+" bloğu iki etiket taşır")
		return
	}
	tur := b.Labels[0]
	veri := b.Type == "data"
	switch {
	case tur == "terraform_data" && !veri:
		// Yerleşik, yan etkisi yok (provisioner'ı zaten yasak).
	case tur == "terraform_remote_state":
		d.ekle(dosya, satirOf(b.TypeRange), KuralKaynak, "terraform_remote_state yasak (başka bir state'i okur)")
	default:
		onek, _, _ := strings.Cut(tur, "_")
		if !izinliTur(onek) {
			d.ekle(dosya, satirOf(b.TypeRange), KuralKaynak, "izinsiz kaynak türü: "+tur+" (external, http, local, null gibi sağlayıcılar yasak)")
			return
		}
		if !turIzinli(k, tur, veri) {
			d.ekle(dosya, satirOf(b.TypeRange), KuralKaynak, b.Type+" "+tur+": kökün izinli türler listesinde değil (ajanın sabitleri)")
			return
		}
		if k != nil {
			k.kaynakTurleri = append(k.kaynakTurleri, turKullanimi{dosya: dosya, satir: satirOf(b.TypeRange), tur: onek, veri: veri})
		}
	}
	// Sağlayıcı ad, veritabanı adı, ortam ya da sunucu değişince kaynağı silip yeniden kurmayı planlayabilir;
	// prevent_destroy böyle bir planı OpenTofu'ya reddettirir.
	if !veri && slices.Contains(sabitler.VeriTasiyanTurler, tur) && !silinmez(b.Body) {
		d.ekle(dosya, satirOf(b.TypeRange), KuralVeri, tur+": lifecycle { prevent_destroy = true } zorunlu (silinirse verisi de gider)")
	}
	if !veri && tur == "dokploy_application" && !imajYayinin(b.Body) {
		d.ekle(dosya, satirOf(b.TypeRange), KuralImaj, tur+": docker_image ve lifecycle { ignore_changes = [docker_image] } zorunlu (imajı yayın değiştirir); Docker uygulaması değilse source_type sabit yazılır")
	}
	if strings.HasPrefix(tur, "dokploy_") {
		d.kimlikAlanlari(dosya, tur, b.Body, k)
	}
	if a, ok := b.Body.Attributes["provider"]; ok {
		if t, diags := hcl.AbsTraversalForExpr(a.Expr); diags.HasErrors() || !izinliTur(t.RootName()) {
			d.ekle(dosya, satirOf(a.SrcRange), KuralSaglayici, "provider meta değişkeni izinli bir sağlayıcıyı göstermeli")
		}
	}
}

// Dokploy'un iç kimlikleri (uygulama, ortam, kayıt …) herkese açık depoya yazılmaz. Değer kökte var.<ad> ya da
// nonsensitive(var.<ad>) olur, başka bir kaynağın kimliği (dokploy_….id) de olabilir; kökteki değişken gizlidir ve
// varsayılanı yoktur. Aynı kural modül çağrılarında ve "_ids" listelerinin öğelerinde de geçerlidir.

const kimlikIletisi = ": kimlik depoya yazılmaz; var.<ad> olur, değeri sunucudaki yerel değişken dosyasındadır"

func kimlikAdi(ad string) bool { return strings.HasSuffix(ad, "_id") || strings.HasSuffix(ad, "_ids") }

// kimlikAlanlari gövdenin (iç bloklar dahil) "_id" ve "_ids" alanlarını denetler.
func (d *denetci) kimlikAlanlari(dosya, blok string, g *hclsyntax.Body, k *kokDurumu) {
	for ad, a := range g.Attributes {
		if kimlikAdi(ad) {
			d.icKimlik(dosya, blok+" "+ad, a.Expr, k)
		}
	}
	for _, b := range g.Blocks {
		d.kimlikAlanlari(dosya, blok, b.Body, k)
	}
}

func (d *denetci) icKimlik(dosya, yer string, e hclsyntax.Expression, k *kokDurumu) {
	if l, ok := e.(*hclsyntax.TupleConsExpr); ok {
		for _, x := range l.Exprs {
			d.icKimlik(dosya, yer, x, k)
		}
		return
	}
	ifade := e
	if c, ok := ifade.(*hclsyntax.FunctionCallExpr); ok && c.Name == "nonsensitive" && len(c.Args) == 1 {
		ifade = c.Args[0]
	}
	t, diags := hcl.AbsTraversalForExpr(ifade)
	if diags.HasErrors() || len(t) < 2 || t.RootName() != "var" && !strings.HasPrefix(t.RootName(), "dokploy_") {
		// Başka bir kayda bağlanmayan alan null yazılabilir.
		if !bosSabit(e) {
			d.ekle(dosya, satirOf(e.Range()), KuralIcKimlik, yer+kimlikIletisi)
		}
		return
	}
	v, ok := t[1].(hcl.TraverseAttr)
	if !ok || t.RootName() != "var" {
		return
	}
	if k != nil {
		k.kimlikDegiskenleri = append(k.kimlikDegiskenleri, v.Name)
	} else {
		d.modul(path.Dir(dosya)).kimlik[v.Name] = true
	}
}

// bosSabit ifadenin null ya da boş metin olduğunu söyler.
func bosSabit(e hclsyntax.Expression) bool {
	s, sabit := sabitMetin(e)
	return sabit && s == ""
}

// modulKimlikleri modül çağrılarına aynı kuralı uygular: adı "_id" ya da "_ids" ile biten ya da modülün içinde kimlik
// olarak kullandığı her değişken çağrıda da var.<ad> olur. Modül başka bir modülü çağırabildiği için yeni kimlik
// değişkeni çıkmayana dek döner.
func (d *denetci) modulKimlikleri() {
	bakilan := map[*hclsyntax.Attribute]bool{}
	for yeni := true; yeni; {
		yeni = false
		for _, c := range d.cagrilar {
			for ad, a := range c.govde.Attributes {
				if !bakilan[a] && ad != "source" && (kimlikAdi(ad) || d.modul(c.hedef).kimlik[ad]) {
					bakilan[a], yeni = true, true
					d.icKimlik(c.dosya, "modül çağrısı "+ad, a.Expr, c.kok)
				}
			}
		}
	}
	for _, m := range d.moduller {
		for ad, satir := range m.varsayilan {
			if m.kimlik[ad] {
				d.ekle(m.dosyalar[ad], satir, KuralIcKimlik, "kimlik taşıyan var."+ad+" modülde varsayılan taşıyamaz")
			}
		}
	}
}

// istemciAdi, OAuth istemcisinin herkese açık adının biçimidir (forms, skymail-frontend): küçük harfli birkaç sözcük, rakam
// yok. Rastgele üretilmiş bir kimlik (UUID, onaltılık, Dokploy kimliği) buna uymaz; art arda beş ünsüz de sözcük sayılmaz.
var (
	istemciAdi  = regexp.MustCompile(`^[a-z]{2,16}(-[a-z]{2,16}){0,3}$`)
	unsuzYigini = regexp.MustCompile(`[bcdfghjklmnpqrstvwxz]{5}`)
)

// istemciAdiMi "client_id" alanındaki sabitin depoya yazılabilen bir istemci adı olduğunu söyler. Dokploy kaynaklarında ve
// modül çağrılarında geçerli değildir: onlara kimlikAlanlari ve modulKimlikleri bakar.
func istemciAdiMi(alan string, e hclsyntax.Expression) bool {
	s, sabit := sabitMetin(e)
	return alan == "client_id" && sabit && istemciAdi.MatchString(s) && !unsuzYigini.MatchString(s)
}

// duzKimlikler, hangi blokta olursa olsun (terraform_data, locals …) adı "_id" ya da "_ids" ile biten bir alana ya da
// nesne anahtarına yazılmış sabit metni yasaklar. Tek istisna istemciAdiMi.
func (d *denetci) duzKimlikler(dosya string, g *hclsyntax.Body) {
	var duz func(e hclsyntax.Expression) bool
	duz = func(e hclsyntax.Expression) bool {
		if l, ok := e.(*hclsyntax.TupleConsExpr); ok {
			return slices.ContainsFunc(l.Exprs, duz)
		}
		s, sabit := sabitMetin(e)
		return sabit && s != ""
	}
	bak := func(ad string, e hclsyntax.Expression) {
		if kimlikAdi(ad) && duz(e) && !istemciAdiMi(ad, e) {
			d.ekle(dosya, satirOf(e.Range()), KuralIcKimlik, ad+kimlikIletisi)
		}
	}
	_ = hclsyntax.VisitAll(g, func(n hclsyntax.Node) hcl.Diagnostics {
		switch x := n.(type) {
		case *hclsyntax.Attribute:
			bak(x.Name, x.Expr)
		case *hclsyntax.ObjectConsExpr:
			for _, o := range x.Items {
				if ad, sabit := sabitMetin(o.KeyExpr); sabit {
					bak(ad, o.ValueExpr)
				}
			}
		}
		return nil
	})
}

// reKimlikGibi Dokploy'un ürettiği kimliğin biçimidir: 21 karakter, harf, rakam, "-" ve "_".
var reKimlikGibi = regexp.MustCompile(`[A-Za-z0-9_-]+`)

// kimlikGibi belgede, yorumda ya da kodda Dokploy kimliği biçiminde (büyük harf, küçük harf ve rakam karışık, tam 21
// karakter) bir parça arar. Bulguya parçanın kendisi yazılmaz.
func (d *denetci) kimlikGibi(dosya string, icerik []byte) {
	for i, satir := range strings.Split(string(icerik), "\n") {
		for _, p := range reKimlikGibi.FindAllString(satir, -1) {
			if len(p) == 21 && strings.ContainsAny(p, "0123456789") && strings.ToLower(p) != p && strings.ToUpper(p) != p {
				d.ekle(dosya, i+1, KuralIcKimlik, "Dokploy kimliği biçiminde metin: kimlik depoya yazılmaz")
			}
		}
	}
}

// yasamDongusu kaynağın tek lifecycle bloğundaki özniteliktir; blok yoksa ya da birden çoksa nil döner.
func yasamDongusu(g *hclsyntax.Body, ad string) *hclsyntax.Attribute {
	var l []*hclsyntax.Block
	for _, b := range g.Blocks {
		if b.Type == "lifecycle" {
			l = append(l, b)
		}
	}
	if len(l) != 1 {
		return nil
	}
	return l[0].Body.Attributes[ad]
}

// silinmez kaynağın tek lifecycle bloğunda sabit prevent_destroy = true olup olmadığını söyler.
func silinmez(g *hclsyntax.Body) bool {
	a := yasamDongusu(g, "prevent_destroy")
	if a == nil {
		return false
	}
	v, diags := a.Expr.Value(nil)
	return !diags.HasErrors() && v.Type() == cty.Bool && v.IsKnown() && !v.IsNull() && v.True()
}

// imajYayinin uygulamanın imajının yayına bırakıldığını söyler: docker_image yazılı ve ignore_changes'te. Yazılmazsa
// plan imajı boşaltır, ignore_changes'te değilse yayının koyduğu imajı geri alır. source_type sabit olarak başka bir
// kaynaksa (ör. "github") kural uygulanmaz; yazılmamışsa ya da ifadeyse Docker sayılır.
func imajYayinin(g *hclsyntax.Body) bool {
	if a, ok := g.Attributes["source_type"]; ok {
		if s, sabit := sabitMetin(a.Expr); sabit && s != "" && s != "docker" {
			return true
		}
	}
	imaj, ok := g.Attributes["docker_image"]
	if !ok {
		return false
	}
	if s, sabit := sabitMetin(imaj.Expr); sabit && s == "" {
		return false
	}
	a := yasamDongusu(g, "ignore_changes")
	if a == nil {
		return false
	}
	l, diags := hcl.ExprList(a.Expr)
	if diags.HasErrors() {
		return false
	}
	return slices.ContainsFunc(l, func(e hcl.Expression) bool {
		t, diags := hcl.AbsTraversalForExpr(e)
		return !diags.HasErrors() && len(t) == 1 && t.RootName() == "docker_image"
	})
}

// sabitMetin değişken ve işlev içermeyen bir ifadenin metnidir; null boş metin sayılır.
func sabitMetin(e hclsyntax.Expression) (string, bool) {
	v, diags := e.Value(nil)
	if diags.HasErrors() || !v.IsKnown() {
		return "", false
	}
	if v.IsNull() {
		return "", true
	}
	if v.Type() != cty.String {
		return "", false
	}
	return v.AsString(), true
}

// importTuru bir import hedefinin kaynak türüdür (module.<ad>.<tür>.<ad> biçiminde modül önekleri atlanır).
func importTuru(t hcl.Traversal) string {
	var parcalar []string
	for i, p := range t {
		switch x := p.(type) {
		case hcl.TraverseRoot:
			if i == 0 {
				parcalar = append(parcalar, x.Name)
			}
		case hcl.TraverseAttr:
			parcalar = append(parcalar, x.Name)
		}
	}
	for len(parcalar) >= 2 && parcalar[0] == "module" {
		parcalar = parcalar[2:]
	}
	if len(parcalar) == 0 {
		return ""
	}
	return parcalar[0]
}

// turIzinli türün kökün (modülde bütün köklerin birleşiminin) izinli listesinde olup olmadığını söyler.
func turIzinli(k *kokDurumu, tur string, veri bool) bool {
	liste := func(x sabitler.Kok) []string {
		if veri {
			return x.VeriTurleri
		}
		return x.KaynakTurleri
	}
	if k != nil {
		return slices.Contains(liste(k.kok), tur)
	}
	for _, x := range sabitler.Kokler {
		if slices.Contains(liste(x), tur) {
			return true
		}
	}
	return false
}

func (d *denetci) modulBlogu(dosya string, b *hclsyntax.Block, k *kokDurumu) {
	a, ok := b.Body.Attributes["source"]
	if !ok {
		d.ekle(dosya, satirOf(b.TypeRange), KuralModul, "modül kaynağı yok")
		return
	}
	if _, ok := b.Body.Attributes["version"]; ok {
		d.ekle(dosya, satirOf(a.SrcRange), KuralModul, "modülde version olamaz (yalnız yerel modüller)")
	}
	v, diags := a.Expr.Value(nil)
	if diags.HasErrors() || v.Type() != cty.String || v.IsNull() {
		d.ekle(dosya, satirOf(a.SrcRange), KuralModul, "modül kaynağı sabit bir dize olmalı")
		return
	}
	kaynak := v.AsString()
	if !strings.HasPrefix(kaynak, "./") && !strings.HasPrefix(kaynak, "../") {
		d.ekle(dosya, satirOf(a.SrcRange), KuralModul, "modül kaynağı yalnız depodaki yerel bir dizin olur (./ ya da ../)")
		return
	}
	hedef := path.Clean(path.Join(path.Dir(dosya), kaynak))
	if !strings.HasPrefix(hedef+"/", sabitler.ModulDizini+"/") || hedef == sabitler.ModulDizini {
		d.ekle(dosya, satirOf(a.SrcRange), KuralModul, "modül kaynağı "+sabitler.ModulDizini+"/<ad> altında olmalı")
		return
	}
	d.cagrilar = append(d.cagrilar, modulCagrisi{dosya: dosya, hedef: hedef, kok: k, govde: b.Body})
}

func (d *denetci) degiskenBlogu(dosya string, b *hclsyntax.Block, k *kokDurumu) {
	if len(b.Labels) != 1 {
		return
	}
	if k == nil {
		m, ad := d.modul(path.Dir(dosya)), b.Labels[0]
		if kimlikAdi(ad) {
			m.kimlik[ad] = true
		}
		if a, ok := b.Body.Attributes["default"]; ok && !bosSabit(a.Expr) {
			m.varsayilan[ad], m.dosyalar[ad] = satirOf(a.SrcRange), dosya
		}
		return
	}
	dogru := func(ad string) bool {
		a, ok := b.Body.Attributes[ad]
		if !ok {
			return false
		}
		v, diags := a.Expr.Value(nil)
		return !diags.HasErrors() && v.Type() == cty.Bool && v.IsKnown() && !v.IsNull() && v.True()
	}
	if k.degiskenler == nil {
		k.degiskenler = map[string]bool{}
		k.degiskenSayisi = map[string]int{}
		k.hassas = map[string]bool{}
	}
	k.degiskenSayisi[b.Labels[0]]++
	_, varsayilan := b.Body.Attributes["default"]
	k.hassas[b.Labels[0]] = dogru("sensitive") && !varsayilan
	k.degiskenler[b.Labels[0]] = k.hassas[b.Labels[0]] && dogru("ephemeral")
}

// ifadeler gövdedeki her ifadede işlev çağrılarını denetler (iç bloklar dahil).
func (d *denetci) ifadeler(dosya string, g *hclsyntax.Body) {
	_ = hclsyntax.VisitAll(g, func(n hclsyntax.Node) hcl.Diagnostics {
		cagri, ok := n.(*hclsyntax.FunctionCallExpr)
		if !ok {
			return nil
		}
		ad := strings.TrimPrefix(cagri.Name, "core::")
		switch {
		case strings.Contains(ad, "::"):
			d.ekle(dosya, satirOf(cagri.NameRange), KuralIslev, "sağlayıcı tanımlı işlev yasak: "+cagri.Name)
		case slices.Contains(yasakIslevler, ad):
			d.ekle(dosya, satirOf(cagri.NameRange), KuralIslev, "yasak işlev: "+ad)
		case slices.Contains(dosyaIslevleri, ad):
			if len(cagri.Args) == 0 || !guvenliYol(cagri.Args[0]) {
				d.ekle(dosya, satirOf(cagri.NameRange), KuralIslev,
					ad+`: yol yalnız "${path.module}/<göreli yol>" ya da sabit göreli yol olur (mutlak yol, .. ve değişken yasak)`)
			}
		}
		return nil
	})
}

// guvenliYol bir dosya yolu ifadesinin yapılandırmanın içinde kaldığını denetler: ya sabit göreli bir dize (OpenTofu
// bunu çalışma dizinine, yani kök modüle göre çözer; mutlak değil, ~ ile başlamaz, .. taşımaz) ya da
// "${path.module}/<sabit göreli yol>" (modülün kendi dizini).
func guvenliYol(e hclsyntax.Expression) bool {
	sabit := func(s string) bool {
		return s != "" && !strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "~") && !strings.Contains(s, "\\") &&
			!slices.Contains(strings.Split(s, "/"), "..")
	}
	switch x := e.(type) {
	case *hclsyntax.TemplateExpr:
		if x.IsStringLiteral() {
			v, diags := x.Value(nil)
			return !diags.HasErrors() && sabit(v.AsString())
		}
		if len(x.Parts) != 2 {
			return false
		}
		t, ok := x.Parts[0].(*hclsyntax.ScopeTraversalExpr)
		if !ok || len(t.Traversal) != 2 || t.Traversal.RootName() != "path" {
			return false
		}
		if a, ok := t.Traversal[1].(hcl.TraverseAttr); !ok || a.Name != "module" {
			return false
		}
		l, ok := x.Parts[1].(*hclsyntax.LiteralValueExpr)
		if !ok || l.Val.Type() != cty.String {
			return false
		}
		s := l.Val.AsString()
		return strings.HasPrefix(s, "/") && sabit(strings.TrimPrefix(s, "/"))
	case *hclsyntax.LiteralValueExpr:
		return x.Val.Type() == cty.String && sabit(x.Val.AsString())
	}
	return false
}

func (d *denetci) kilitDosyasi(goreli, tam string) error {
	b, err := os.ReadFile(tam)
	if err != nil {
		return err
	}
	f, diags := hclsyntax.ParseConfig(b, goreli, hcl.InitialPos)
	if diags.HasErrors() {
		d.ekle(goreli, 0, KuralKilit, "kilit dosyası ayrıştırılamadı")
		return nil
	}
	g := f.Body.(*hclsyntax.Body)
	for _, a := range g.Attributes {
		d.ekle(goreli, satirOf(a.SrcRange), KuralKilit, "kilit dosyasında üst düzey öznitelik olamaz")
	}
	for _, blk := range g.Blocks {
		if blk.Type != "provider" || len(blk.Labels) != 1 {
			d.ekle(goreli, satirOf(blk.TypeRange), KuralKilit, "kilit dosyasında yalnız provider blokları olur")
			continue
		}
		s, ok := sabitler.SaglayiciBul(blk.Labels[0])
		if !ok || blk.Labels[0] != s.TamAdres {
			d.ekle(goreli, satirOf(blk.TypeRange), KuralKilit, "kilit dosyasında izinsiz sağlayıcı: "+blk.Labels[0])
			continue
		}
		if a, ok := blk.Body.Attributes["version"]; ok {
			v, diags := a.Expr.Value(nil)
			if diags.HasErrors() || v.Type() != cty.String || v.AsString() != s.Surum {
				d.ekle(goreli, satirOf(a.SrcRange), KuralKilit, "kilit dosyasındaki sürüm ajanın sabit sürümü değil")
			}
		} else {
			d.ekle(goreli, satirOf(blk.TypeRange), KuralKilit, "kilit dosyasında sürüm yok")
		}
	}
	return nil
}

func (d *denetci) kokleriBitir() {
	d.modulKimlikleri()
	for dz, k := range d.kokler {
		if !k.tfVar {
			d.ekle(dz, 0, KuralKok, "gömülü kök dizini yok ya da .tf dosyası taşımıyor")
			continue
		}
		if k.terraform != 1 {
			d.ekle(dz, 0, KuralTekrar, "kökte yalnız bir terraform bloğu olmalı")
		}
		for ad, n := range k.degiskenSayisi {
			if n > 1 {
				d.ekle(dz, 0, KuralTekrar, "değişken iki kez bildirilmiş: "+ad)
			}
		}
		if !k.backend {
			d.ekle(dz, 0, KuralTerraform, `kökte boş backend "local" {} olmalı`)
		}
		if !k.encryption {
			d.ekle(dz, 0, KuralTerraform, "kökte encryption { state { enforced = true } plan { enforced = true } } olmalı")
		}
		if !k.surum {
			d.ekle(dz, 0, KuralTerraform, "kökte required_version olmalı")
		}
		if len(k.gerekli) > 0 && !k.kilit {
			d.ekle(dz, 0, KuralKilit, "kökte .terraform.lock.hcl olmalı")
		}
		adlar := make([]string, 0, len(k.saglayiciDegiskenleri))
		for ad := range k.saglayiciDegiskenleri {
			adlar = append(adlar, ad)
		}
		slices.Sort(adlar)
		for _, ad := range adlar {
			if !k.degiskenler[ad] {
				d.ekle(dz, 0, KuralKimlik, "sağlayıcı ayarındaki var."+ad+" sensitive = true ve ephemeral = true olmalı, varsayılanı olmamalı")
			}
		}
		slices.Sort(k.kimlikDegiskenleri)
		for _, ad := range slices.Compact(k.kimlikDegiskenleri) {
			if !k.hassas[ad] {
				d.ekle(dz, 0, KuralIcKimlik, "kimlik taşıyan var."+ad+" sensitive = true olmalı, varsayılanı olmamalı")
			}
		}
		for _, t := range k.kaynakTurleri {
			if _, ok := k.gerekli[t.tur]; !ok {
				d.ekle(t.dosya, t.satir, KuralSaglayici, t.tur+" sağlayıcısı kökün required_providers listesinde yok")
			}
		}
	}
}
