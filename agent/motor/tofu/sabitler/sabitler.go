// Package sabitler, OpenTofu motorunun ajan sürümüne gömülü kurallarıdır: hangi OpenTofu sürümü ve hangi sağlayıcılar
// (sürüm ve dosya özetiyle), depoda hangi kök modüller var, her kökün state'i hangi OpenBao transit anahtarıyla
// şifrelenir ve ajan o köke hangi kimlikleri verir. Bunlar depodaki bir dosyadan okunmaz: depoda bir dosyayı değiştiren
// biri yeni bir sağlayıcı, yeni bir anahtar ya da başka bir state yolu getiremez; değişiklik incelenmiş yeni bir ajan
// sürümüyle gelir. Aynı değerler CI'da da kullanılır (agent/cmd/tofu-arac), böylece CI ile sunucu aynı ikilileri koşar.
package sabitler

import "fmt"

// Platform bir işletim sistemi ve işlemci çiftidir (ör. linux_amd64).
type Platform string

// Desteklenen platformlar: sunucu linux_amd64; linux_arm64 ve darwin_arm64 yalnız geliştirme ve CI içindir.
const (
	LinuxAMD64  Platform = "linux_amd64"
	LinuxARM64  Platform = "linux_arm64"
	DarwinARM64 Platform = "darwin_arm64"
)

// OpenTofu sürümü ve resmî sürüm dosyalarının (zip) sha256 özetleri. Özetler sürümün imzalı SHA256SUMS dosyasından
// alınmıştır (https://github.com/opentofu/opentofu/releases); CI her koşuda imzayı ve özetleri yeniden doğrular.
const TofuSurumu = "1.13.11"

// TofuImzasi OpenTofu sürüm dosyalarını imzalayan anahtarın parmak izidir; anahtar ve imzalı liste CI'da her koşuda
// resmî adreslerden alınıp doğrulanır.
const (
	TofuImzaParmakIzi = "E3E6E43D84CB852EADB0051D0C0AF313E5FD9F80"
	TofuAnahtarAdresi = "https://get.opentofu.org/opentofu.asc"
)

// TofuOzetListesi OpenTofu'nun imzalı SHA256SUMS dosyası ve imzası.
func TofuOzetListesi() (liste, imza string) {
	b := fmt.Sprintf("https://github.com/opentofu/opentofu/releases/download/v%s/tofu_%s_SHA256SUMS", TofuSurumu, TofuSurumu)
	return b, b + ".gpgsig"
}

// TofuOzetleri platform → zip dosyasının sha256'sı.
var TofuOzetleri = map[Platform]string{
	LinuxAMD64:  "3bbd03884e96daa05e11c94ae3d785ba4506d945993c636868eb9b847e3298ba",
	LinuxARM64:  "9ac9aba534832edfa9d667a818841374ec04c3355dd22d746fc3ca66a50f4c6a",
	DarwinARM64: "4566b9368d342ea4761705f2b617a05af78fac37970aa9e7b572bd5027c50449",
}

// TofuAdresi OpenTofu zip dosyasının indirme adresidir.
func TofuAdresi(p Platform) string {
	return fmt.Sprintf("https://github.com/opentofu/opentofu/releases/download/v%s/tofu_%s_%s.zip", TofuSurumu, TofuSurumu, p)
}

// Saglayici depodaki yapılandırmanın kullanabileceği bir OpenTofu sağlayıcısıdır. Sağlayıcı ağdan değil, ajanın
// yerel aynasından kurulur; ayna yalnız buradaki özetleri tutan dosyalardan kurulur.
type Saglayici struct {
	// Kaynak yapılandırmadaki kaynak adresidir (required_providers source), ör. "skylab-kulubu/dokploy".
	Kaynak string
	// TamAdres OpenTofu'nun kilit dosyasında ve aynada kullandığı tam adrestir.
	TamAdres string
	// Tur sağlayıcının türüdür (kaynak türlerinin öneki: "dokploy_application" → "dokploy").
	Tur   string
	Surum string
	// Ozetler platform → sürüm zip dosyasının sha256'sı (sağlayıcının imzalı SHA256SUMS dosyasından).
	Ozetler map[Platform]string
	// AdresBicimi zip dosyasının indirme adresidir; %[1]s sürüm, %[2]s platform.
	AdresBicimi string
	// Ayarlar provider bloğunda yazılabilecek öznitelikler ve her birinin tam olarak gösterebileceği değişken
	// (var.<ad>): değeri ajan verir, değişken gizli ve geçicidir. Başka öznitelik, iç blok ya da ifade yok.
	Ayarlar map[string]string
	// OzetListesiBicimi imzalı SHA256SUMS dosyasının adresidir (%[1]s sürüm); imzası aynı ad + ".sig".
	OzetListesiBicimi string
	// ImzaParmakIzi sürüm dosyalarını imzalayan anahtarın parmak izi; AnahtarAdresi anahtarın yayımlandığı yer
	// (CI alır, parmak izini denetler). Kaynak kanıtıyla (Kanit) doğrulanan sağlayıcıda ikisi de boştur.
	ImzaParmakIzi string
	AnahtarAdresi string
	// Kanit doluysa SHA256SUMS listesi GPG imzasıyla değil, GitHub artifact attestation (Sigstore, anahtarsız) ile
	// doğrulanır: liste Kanit.Depo'da, Kanit.IsAkisi iş akışının Kanit.Ref dalında, Kanit.Commit'ten koşan işinde
	// üretilmiş olmalı.
	Kanit *Kanit
}

// Kanit bir sürüm dosyasının GitHub artifact attestation ile doğrulanacağı kaynaktır (gh attestation verify --repo,
// --signer-workflow, --source-ref, --source-digest).
type Kanit struct {
	// Depo sürümü yayımlayan depo (sahip/ad).
	Depo string
	// IsAkisi kanıtı imzalayan iş akışı (sahip/ad/.github/workflows/dosya.yml).
	IsAkisi string
	// Ref iş akışının koştuğu dal (refs/heads/…).
	Ref string
	// Commit sürümün derlendiği, incelenmiş commit (40 haneli SHA): dal ilerlese de kanıt bu kaynağa bağlı kalır.
	Commit string
}

// OzetListesi sağlayıcının imzalı SHA256SUMS dosyası ve imzası.
func (s Saglayici) OzetListesi() (liste, imza string) {
	l := fmt.Sprintf(s.OzetListesiBicimi, s.Surum)
	return l, l + ".sig"
}

// ZipAdi sağlayıcının platform için sürüm dosyasının adıdır (aynadaki ad da budur).
func (s Saglayici) ZipAdi(p Platform) string {
	return fmt.Sprintf("terraform-provider-%s_%s_%s.zip", s.Tur, s.Surum, p)
}

// Adres sağlayıcının platform için indirme adresidir.
func (s Saglayici) Adres(p Platform) string { return fmt.Sprintf(s.AdresBicimi, s.Surum, p) }

// Dokploy sağlayıcısı: topluluk sağlayıcısının (ahmedali6/terraform-provider-dokploy) kulübün çatalındaki sürümü.
// Asıl projenin 0.8.0 sürümü var olan uygulamaları sıfır farkla içe aktaramıyor; çatalın skylab dalı hem bunun hem
// yazma yolunun düzeltmelerini taşır. Yazma yolu yalnız sahte bir Dokploy'a karşı sınandı: ilk gerçek yazma sandbox'ta
// yapılır, o zamana dek Kokler'de yazma uçları kapalıdır.
//
// OpenTofu kayıt defterinde yok: sürüm dosyaları çatalın GitHub sürümlerinden alınır ve özet listesi GitHub artifact
// attestation ile (çatalın sürüm iş akışı, skylab dalı, aşağıdaki commit) doğrulanır; özetler burada ve CI'da sabittir.
// Düzeltmeler asıl projeye girince bu sabit asıl projenin sürümüne döner.
var Dokploy = Saglayici{
	Kaynak:   "skylab-kulubu/dokploy",
	TamAdres: "registry.opentofu.org/skylab-kulubu/dokploy",
	Tur:      "dokploy",
	Surum:    "0.8.1-skylab.2",
	Ozetler: map[Platform]string{
		LinuxAMD64:  "82af00b602864d0fdb941a40fdf8c35201994752c7ed88d95edd1fc20a230357",
		LinuxARM64:  "712fa59d650caba1a5e974c8e7677f6dc1ceb1f095f62e2713959ea5f19a1b2d",
		DarwinARM64: "7af974b2af1a31ccbe826ba98048ad53feeff42989d265a82ac1cb445a8ec5c5",
	},
	AdresBicimi:       "https://github.com/skylab-kulubu/terraform-provider-dokploy/releases/download/v%[1]s/terraform-provider-dokploy_%[1]s_%[2]s.zip",
	Ayarlar:           map[string]string{"host": "dokploy_adresi", "api_key": "dokploy_anahtari"},
	OzetListesiBicimi: "https://github.com/skylab-kulubu/terraform-provider-dokploy/releases/download/v%[1]s/terraform-provider-dokploy_%[1]s_SHA256SUMS",
	Kanit: &Kanit{
		Depo:    "skylab-kulubu/terraform-provider-dokploy",
		IsAkisi: "skylab-kulubu/terraform-provider-dokploy/.github/workflows/skylab-surum.yml",
		Ref:     "refs/heads/skylab",
		Commit:  "8a3776aa361b28f30eae4fd58539276aca2038a9",
	},
}

// Saglayicilar izinli bütün sağlayıcılardır.
var Saglayicilar = []Saglayici{Dokploy}

// SaglayiciBul kaynak adresinden (kısa ya da tam) sağlayıcıyı bulur.
func SaglayiciBul(kaynak string) (Saglayici, bool) {
	for _, s := range Saglayicilar {
		if kaynak == s.Kaynak || kaynak == s.TamAdres {
			return s, true
		}
	}
	return Saglayici{}, false
}

// Kimlik ajanın bir köke verdiği kimlik türüdür. Değer ajanın belleğinden gelir; depoya yazılmaz.
type Kimlik string

// Kimlikler.
const (
	// KimlikDokploy: Dokploy API'sinin adresi ve anahtarı. Ajan bunları köke doğrudan vermez: OpenTofu'ya yalnız
	// ajanın yerel vekilinin adresini ve o koşuya özgü bir anahtarı verir; gerçek anahtarı vekil ekler.
	KimlikDokploy Kimlik = "dokploy"
)

// Kok bir OpenTofu kök modülüdür: kendi state'i, kendi şifreleme anahtarı.
type Kok struct {
	// Ad küçük harfli kısa addır; motorun adı "tofu-<ad>" olur.
	Ad string
	// Dizin deponun köküne göre yoldur.
	Dizin string
	// Saglayicilar kökün kullanabileceği sağlayıcıların kaynak adresleridir (izinli listenin alt kümesi).
	Saglayicilar []string
	// KaynakTurleri ve VeriTurleri kökte (ve çağırdığı modüllerde) kullanılabilecek kaynak ve veri kaynağı türleridir.
	// Listede olmayan tür reddedilir: sağlayıcının her türü güvenli değildir (ör. sunucuda konteyner açan ya da gizli
	// alan okuyan türler). Yerleşik terraform_data her zaman izinlidir.
	KaynakTurleri []string
	VeriTurleri   []string
	// DokployOkuma ve DokployYazma OpenTofu'nun bu kökte çağırabileceği Dokploy API uçlarıdır (ör. "application.one").
	// Planda yalnız okuma uçları (GET), uygulamada ek olarak yazma uçları geçer; listede olmayan istek ajanın yerel
	// vekilinde reddedilir. Yönetilen türlerle birlikte genişler.
	DokployOkuma []string
	DokployYazma []string
	// TransitAnahtari state ve plan şifrelemesinin OpenBao transit anahtarıdır. Her state'in kendi anahtarı vardır:
	// bir anahtarın ya da kimliğin açığa çıkması öbür state'leri açmaz (OpenTofu rehberinin önerisi).
	TransitAnahtari string
	// Kimlikler ajanın bu köke verdiği kimliklerdir.
	Kimlikler []Kimlik
	// PRPlani: aynı depodaki ekip PR'larının planı sunucuda hesaplanabilir mi. Ancak salt okur bir kimlik varsa
	// açılır. Dokploy'un ücretsiz sürümünde bir API anahtarı salt okur yapılamıyor, bu yüzden Dokploy için kapalı.
	PRPlani bool
}

// VeriTasiyanTurler silinince verisi de giden kaynak türleridir. Proje ya da kuruluş silinince Dokploy içindeki
// veritabanlarını da siler (ortamı ise içinde servis varken silmez). Yapılandırma denetimi bunlarda prevent_destroy ister, ajan da bunları
// silen planı reddeder. Listede olmayan iki tür de veri taşıyabilir ama değişmeleri olağan olduğu için burada yoktur:
// dokploy_compose (kendi birimleri) ve dokploy_mount (dosya içeriği); silinmeleri plan onayında ayrıca okunur.
var VeriTasiyanTurler = []string{"dokploy_postgres", "dokploy_redis", "dokploy_mysql", "dokploy_mariadb", "dokploy_mongo",
	"dokploy_project", "dokploy_organization"}

// Motor kökün motor adıdır.
func (k Kok) Motor() string { return "tofu-" + k.Ad }

// TransitYolu OpenBao'da OpenTofu state anahtarlarının bulunduğu transit motorunun yoludur. Production'ın transit
// motoru; anahtarlar "tofu-" önekli.
const TransitYolu = "transit/prod"

// Kokler depodaki kök modüllerdir.
var Kokler = []Kok{
	// Dokploy kökünde bugün yalnız uygulama türü ve onun okuma uçları açık. Yazma uçları bilerek kapalı: ajan içe
	// aktarmadan başka bir şey içeren planı uygulamaz, vekil de yazma isteğini geçirmez.
	{Ad: "dokploy", Dizin: "tofu/dokploy", Saglayicilar: []string{"skylab-kulubu/dokploy"}, TransitAnahtari: "tofu-dokploy",
		Kimlikler:     []Kimlik{KimlikDokploy},
		KaynakTurleri: []string{"dokploy_application"},
		DokployOkuma:  []string{"application.one", "application.readTraefikConfig"}},
}

// ModulDizini köklerin kullanabileceği paylaşılan modüllerin dizinidir. tofu/ altında kök ve modül dizini dışında
// .tf dosyası olamaz.
const ModulDizini = "tofu/moduller"

// AyarDizini OpenTofu yapılandırmasının depodaki dizinidir.
const AyarDizini = "tofu"
