// Package politika, yayın ajanının kendi koduna gömülü kurallarıdır: kimin onay verebileceği, hangi GitHub
// kayıtlarının ajanın işi sayılacağı (ortam, görev adı, iş akışı, tetikleyici, kaydı açan kimlik) ve hangi ürünlerin
// otomatik hatta olduğu. Bunlar depodaki bir dosyadan okunmaz: depoda bir dosyayı değiştiren biri onaylayıcıyı ya da
// iş akışını değiştiremez; değişiklik ancak incelenmiş, kanıtla derlenmiş yeni bir ajan sürümüyle gelir
// ([ADR 0105](https://github.com/skylab-kulubu/e-skylab/blob/main/docs/adr/0105-production-changes-go-through-an-approved-github-pipeline-and-a-pull-agent-applies-them-on-the-server.md)).
package politika

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// Platform deposu: kayıtların, koşuların ve yapıtların tek kaynağı.
const (
	Sahip   = "skylab-kulubu"
	Depo    = "skylab-infra"
	TamDepo = Sahip + "/" + Depo
	AnaDal  = "main"
)

// Kisi bir GitHub hesabıdır. Ad değiştirilebilir ve boşalan adı başkası alabilir; bu yüzden değişmeyen kimlik
// numarası da tutulur ve ikisi birlikte karşılaştırılır.
type Kisi struct {
	Login string
	ID    int64
}

// onaylayicilar production ortamlarının onayını verebilecek kişilerdir. Bugün tek kişi; tek onaylayıcı bilinçli
// bir sapmadır (ekipte ikinci bir platform sorumlusu yok).
var onaylayicilar = []Kisi{{Login: "yustyy", ID: 72147465}}

// guvenilirPlanYazarlari: ayar PR'larının planını sunucu yalnız bu kişilerin aynı depodaki dallarından hesaplar
// (ayar planı adımı, bilet 10). Depodaki ekip.liste yalnız toplu yayının kapsam denetimi içindir.
var guvenilirPlanYazarlari = []Kisi{{Login: "yustyy", ID: 72147465}}

// OnaylayiciMi kişinin (ad ve kimlik numarasıyla) onaylayıcı listesinde olup olmadığını söyler.
func OnaylayiciMi(login string, id int64) bool {
	return slices.Contains(onaylayicilar, Kisi{Login: login, ID: id})
}

// OnaylayiciAdi adın onaylayıcı listesinde geçip geçmediğini söyler. Yalnız onay metnini yazarken kullanılır, yetki
// vermez: yetki OnaylayiciMi ile, kimlik numarasıyla birlikte denetlenir.
func OnaylayiciAdi(login string) bool {
	return slices.ContainsFunc(onaylayicilar, func(k Kisi) bool { return strings.EqualFold(k.Login, login) })
}

// GuvenilirPlanYazariMi kişinin güvenilir plan yazarları listesinde olup olmadığını söyler.
func GuvenilirPlanYazariMi(login string, id int64) bool {
	return slices.Contains(guvenilirPlanYazarlari, Kisi{Login: login, ID: id})
}

// Tur bir Deployment kaydının türüdür.
type Tur string

const (
	// Toplu: ürün yayını; bir ya da birkaç ürün tek onayla production'a çıkar.
	Toplu Tur = "toplu"
	// Plan: platform ayarlarındaki bir değişiklik main'e girince ajanın planı (ne değişecek) hesaplaması; onay
	// gerekmez, çünkü hiçbir şey uygulanmaz. Onaylayıcı bu planı görerek onay verir.
	Plan Tur = "plan"
	// Ayar: onaylayıcı production-config onayını verdikten sonra o planın uygulanması.
	Ayar Tur = "ayar"
	// Gorev: onaylı tek seferlik görev (bilet 25).
	Gorev Tur = "gorev"
)

// Kural bir kayıt türünün nereden gelmesi gerektiğidir. Ajan bir kaydı işlemeden önce her alanı kaydın kendisinden ve
// onu açan GitHub Actions koşusundan doğrular (kayit paketi).
type Kural struct {
	Tur Tur
	// Ortamlar: kaydın GitHub ortamı (environment) bunlardan biri olmalı.
	Ortamlar []string
	// Gorev: Deployment'ın task alanı. GitHub'ın ortam işleri için kendiliğinden açtığı kayıtlar task "deploy" taşır;
	// bizim kayıtlarımız başka bir görev adıyla ayrılır, öbürleri yok sayılır.
	Gorev string
	// IsAkisi: kaydı açan koşunun iş akışı dosyası.
	IsAkisi string
	// Olay: koşunun tetikleyicisi.
	Olay string
	// Olusturan: Deployment'ı açan kimlik (Bot).
	Olusturan string
	// Onay: koşu GitHub ortamının onayından geçmiş olmalı (onay geçmişinde bu ortam, "approved", onaylayan listede).
	Onay bool
	// Is: koşuda kaydı açan işin adı. Onaylı türlerde bu iş ortamın onayını bekleyen iştir: kayıt bu iş koşarken
	// açılmış olmalı, plan dosyası da bu iş onay beklemeye başlamadan önce yüklenmiş olmalı (onaylayıcı onu görerek onaylar).
	Is string
	// Yapit: kaydın planı koşunun "plan-<deneme>" yapıtındaki plan.json'dur. Değilse planı ajan kendisi hesaplamıştır
	// ve kendi günlüğündedir.
	Yapit bool
	// EnSon: kayıt, iş akışının main'deki en yeni koşusundan ve o koşunun son denemesinden olmalı. Ayar koşularında
	// gerekir: eski bir ayar koşusu onaylanırsa ondan sonra main'e girmiş ayarların üstüne eski durumu yazardı
	// (eskimiş planı reddetmek; Atlantis ve Terraform Cloud aynısını yapar).
	EnSon bool
}

// İki GitHub App'in hesap adları. Dağıtım durumlarında kimin yazdığı bu adlarla ayrılır.
const (
	// YayinBot toplu yayının (skylab-release), AjanBot sunucudaki yayın ajanının (skylab-deployer) hesabıdır.
	YayinBot = "skylab-release[bot]"
	AjanBot  = "skylab-deployer[bot]"
)

const (
	olusturanToplu   = YayinBot
	olusturanActions = "github-actions[bot]"
)

// GitHub ortamları. Onaysız plan kaydı ayrı bir ortamdadır ("plan"); production-config'in dağıtım geçmişi yalnız
// uygulanan ayarları gösterir.
const (
	OrtamProduction         = "production"
	OrtamProductionKeycloak = "production-keycloak"
	OrtamProductionConfig   = "production-config"
	OrtamPlan               = "plan"
)

// OrtamSandbox deneme ürününün ortamıdır. Yayın kuralı yoktur: ajan bu ortamda bir yayın kaydını kabul etmez.
const OrtamSandbox = "sandbox"

var kurallar = []Kural{
	{
		Tur: Toplu, Ortamlar: []string{OrtamProduction, OrtamProductionKeycloak}, Gorev: "deploy:toplu",
		IsAkisi: ".github/workflows/toplu-yayin.yml", Olay: "workflow_dispatch", Olusturan: olusturanToplu,
		Onay: true, Is: "yayin", Yapit: true,
	},
	{
		Tur: Plan, Ortamlar: []string{OrtamPlan}, Gorev: "plan",
		IsAkisi: ".github/workflows/ayar-uygula.yml", Olay: "push", Olusturan: olusturanActions,
		Onay: false, Is: "plan", Yapit: false, EnSon: true,
	},
	{
		Tur: Ayar, Ortamlar: []string{OrtamProductionConfig}, Gorev: "deploy:ayar",
		IsAkisi: ".github/workflows/ayar-uygula.yml", Olay: "push", Olusturan: olusturanActions,
		Onay: true, Is: "uygula", Yapit: false, EnSon: true,
	},
	{
		Tur: Gorev, Ortamlar: []string{OrtamProductionConfig}, Gorev: "deploy:gorev",
		IsAkisi: ".github/workflows/gorev.yml", Olay: "workflow_dispatch", Olusturan: olusturanActions,
		Onay: true, Is: "gorev", Yapit: true,
	},
}

// KuralBul ortam ve görev adından kaydın kuralını bulur. Bulunamazsa kayıt ajanın değildir ve yok sayılır. Örnek:
// GitHub, ortam onayı bekleyen her iş için kendisi de bir kayıt açar (task "deploy"); ajan onlara dokunmaz.
func KuralBul(ortam, gorev string) (Kural, bool) {
	for _, k := range kurallar {
		if k.Gorev == gorev && slices.Contains(k.Ortamlar, ortam) {
			return k, true
		}
	}
	return Kural{}, false
}

// IzlenenOrtamlar ajanın yokladığı ortamlardır (sıralı, tekil).
func IzlenenOrtamlar() []string {
	var o []string
	for _, k := range kurallar {
		for _, e := range k.Ortamlar {
			if !slices.Contains(o, e) {
				o = append(o, e)
			}
		}
	}
	slices.Sort(o)
	return o
}

// Sınırlar.
const (
	// EnUzunPlanOmru: onaylanan bir plan en çok bu kadar süre geçerlidir. Daha eski bir onay, o arada değişmiş bir
	// dünyaya uygulanmasın diye kullanılmaz.
	EnUzunPlanOmru = 24 * time.Hour
	// HazirlikOmru: ajanın sunucudaki hazırlık denetimi bundan eskiyse üstüne yeni bir yazım başlamaz. Toplu yayın da
	// eskimiş bir hazırlığın üstüne terfi bildirmez.
	HazirlikOmru = 3 * time.Hour
	// IlkEbeveynSiniri: kaydın commit'i main'in doğrudan geçmişinde (her birleşmenin main tarafı) en çok bu kadar
	// geride aranır.
	IlkEbeveynSiniri = 1000
	// EnBuyukPlan: plan.json'un ve yapıt arşivinin üst sınırı (bayt).
	EnBuyukPlan = 1 << 20
	// KayitPenceresi: bundan eski Deployment kayıtları yoklanmaz.
	KayitPenceresi = 7 * 24 * time.Hour
)

// Urun otomatik hatta giren bir ürünün kimliğidir. Plan yalnız ürün adını ve imaj özetlerini taşır; Dokploy
// uygulamasını, imajı ve sağlık adresini ajan buradan alır. Böylece bir plan katalog dışındaki bir uygulamaya ya da
// imaja dokunamaz.
type Urun struct {
	Ad string
	// Ortam: ürünün yayınlandığı GitHub ortamı.
	Ortam string
	// Imaj: GHCR imajı (etiketsiz).
	Imaj string
	// Uygulama: Dokploy appName (Swarm servis adı aynı).
	Uygulama string
	// Goc: ürünün veritabanı ve göçleri var mı; varsa Veritabani doludur. Göç taşıyan bir yayında doğrulama düşerse ajan
	// kendisi önceki imaja dönmez, durur ve geri alma yolunu yazar.
	Goc        bool
	Veritabani Veritabani
	// Saglik: dışarıdan çağrılan sağlık adresi; yayından sonra üç kez art arda SaglikKod dönmeli. Dışarıya açık olmayan üründe
	// boştur: ajan yalnız kabın kendi sağlık denetimine bakabilir. Böyle bir ürün canlı kipe açılmaz.
	Saglik    string
	SaglikKod int
	// Isaretli: ön yüzün oturumsuz açılan bir sayfası. Next.js her dosya adresine derlemenin adını koyar (dpl=<commit>);
	// yayından sonra plandaki kaynak commit görünmeli. Boşsa bakılmaz.
	Isaretli string
	// CanliOlabilir: ajanın bu ürünü canlı kipte uygulamasına izin verilebilir. Tek başına açmaz; sunucudaki iki anahtar
	// (-kip canli ve -canli-urunler) da gerekir.
	CanliOlabilir bool
}

// PostgresKabi ortamın Postgres kabının adının başıdır (Swarm sonuna görev kimliğini ekler). Bir ortamdaki uygulamaların
// veritabanlarının hepsi tek bir Postgres'tedir. İki kap aynı sunucudadır: tanınmayan ortamda varsayılan bir ada düşülmez.
func PostgresKabi(ortam string) (string, error) {
	switch ortam {
	case OrtamProduction:
		return "sky-lab-production-postgres-", nil
	case OrtamSandbox:
		return "sky-lab-sandbox-postgres-", nil
	}
	return "", errors.New("ortamın Postgres kabı tanımlı değil")
}

// VeritabaniKabi katalogdaki veritabanının bulunduğu Postgres kabının adının başıdır; ortam ürünün satırından gelir. Ad
// katalogda yoksa ya da iki ayrı ortamda geçiyorsa hata verir.
func VeritabaniKabi(veritabani string) (string, error) {
	ortam, var_ := "", false
	for _, u := range katalog {
		if veritabani == "" || u.Veritabani.Ad != veritabani {
			continue
		}
		if var_ && u.Ortam != ortam {
			return "", errors.New("veritabanı katalogda iki ayrı ortamda")
		}
		ortam, var_ = u.Ortam, true
	}
	if !var_ {
		return "", errors.New("veritabanı katalogda yok")
	}
	return PostgresKabi(ortam)
}

// GocDuzeni bir ürünün göçlerini kimin, ne zaman uyguladığıdır.
type GocDuzeni string

const (
	// GocAcilista: yeni imaj bekleyen göçleri açılırken kendisi uygular (DATABASE_MIGRATIONS_MODE apply).
	GocAcilista GocDuzeni = "acilista"
	// GocAyriIs: ajan göçleri dağıtımdan önce, yeni imajın tek seferlik bir kabında, veritabanının sahibi rolüyle uygular
	// (gocisi paketi); uygulama yalnız okur ve yazar bir rolle, göç kipi kapalı açılır. Bu düzende yayından önce ve sonra
	// veritabanının rolleri denetlenir. Bugün bu düzende ürün yok; bir ürün rolleri ayrılırken yalnız kendi satırı değişerek
	// geçer.
	GocAyriIs GocDuzeni = "ayri-is"
)

// KayitBicimi göç aracının uyguladığı göçleri nasıl kaydettiğidir. Okunan sütunlar, sürümün hane sayısı ve kayıtta olmayan bir
// göçün anlamı bundan çıkar.
type KayitBicimi string

const (
	// KayitGolangMigrate: tek satır, son sürüm (14 hane) ve "dirty" işareti. Araç o sürümden eski numaralı göçe bakmaz.
	KayitGolangMigrate KayitBicimi = "golang-migrate"
	// KayitSurumSatiri: uygulanan her göç bir satır, version sütununda 14 haneli sürüm. KayitDosyaAdi: uygulanan her göç bir satır,
	// name sütununda dosya adı; sürüm adın ilk 4 hanesidir. İkisinde de araç kayıtta olmayan her göçü, numarası ne olursa olsun
	// uygular ve göçü ancak bitince yazar: düşen göçün kayıtta izi yoktur, araç onu bir sonraki koşusunda baştan dener.
	KayitSurumSatiri KayitBicimi = "surum-satiri"
	KayitDosyaAdi    KayitBicimi = "dosya-adi"
)

// SurumHanesi göç sürümünün hane sayısıdır, tanınmayan biçimde 0.
func (k KayitBicimi) SurumHanesi() int {
	switch k {
	case KayitGolangMigrate, KayitSurumSatiri:
		return 14
	case KayitDosyaAdi:
		return 4
	}
	return 0
}

// SatirBasina aracın her göçü ayrı bir satırda tuttuğunu söyler.
func (k KayitBicimi) SatirBasina() bool { return k == KayitSurumSatiri || k == KayitDosyaAdi }

// Veritabani bir ürünün veritabanıdır. Ajan onu okur ve yayından önce dökümünü alır. Yazdığı tek şey sahip rolünün girişidir:
// göç işinden önce açar, sonra kapatır (yalnız GocAyriIs). Göçü ürünün kendi imajı uygular.
type Veritabani struct {
	// Ad ürünün ortamındaki Postgres'te veritabanının adıdır.
	Ad    string
	Duzen GocDuzeni
	Kayit KayitBicimi
	// AracKilidi göç aracının koşarken tuttuğu danışma kilidinin adıdır; adını sayıya çevirmeyip sabit bir sayı kullanan araçta
	// AracKilidiSayisi yazılır (yalnız biri dolu). Kilit tutuluyorsa göç koşuyordur; kayıt "dirty" iken kilit boşsa göç yarıda
	// kalmıştır. Kilidi dosya dosya alan araçta (KayitDosyaAdi) boş kilit tek başına göçlerin bittiğini söylemez.
	AracKilidi       string
	AracKilidiSayisi int64
	// DokumTablolari: yayın öncesi dökümün içindekiler listesinde verisi bulunması gereken tablolar.
	DokumTablolari []string
	// UygulamaRolu, uygulamanın iki girişinin (<rol>_a, <rol>_b) üye olduğu grup rolüdür; yalnız okur ve yazar. SahipRolu
	// (<rol>_owner) veritabanının ve bütün nesnelerinin sahibidir, girişi kapalıdır. İkisi GocAyriIs düzeninde zorunludur
	// (RolHatasi), GocAcilista'da kullanılmaz: ürün o düzene yalnız Duzen değişerek geçsin diye önceden yazılabilir.
	UygulamaRolu, SahipRolu string
	// GocTablosu göç kayıt tablosudur.
	GocTablosu string
	// GocKomutu ürün imajının yalnız göçleri uygulayıp çıkan komutudur (GocAyriIs). İmajın çalışma dizininde, kabuksuz koşar.
	GocKomutu []string
	// KipYokken göç kipi ayarı (DATABASE_MIGRATIONS_MODE) yazılı olmadığında uygulamanın kullandığı değerdir. Boşsa ayar açıkça
	// yazılı olmalıdır.
	KipYokken string
	// KipAyariYok: uygulama açılışta hiç göç koşmaz, böyle bir ayarı da yoktur. Yalnız GocAyriIs düzeninde olabilir.
	KipAyariYok bool
}

const (
	sahipSoneki = "_owner"
	enUzunRol   = 40
)

// RolHatasi rol ayrımına giren adların kurala uyduğunu denetler. Veritabanına giden adlar yalnız buradan geçenlerdir:
// sahip rolü uygulama rolünün adından türer, uygulama rolünün kendisi ya da başka bir rol olamaz.
func (v Veritabani) RolHatasi() error {
	switch {
	case v.Duzen != GocAyriIs:
		return errors.New("ürünün göç düzeni ayrı iş değil")
	case v.Ad == "":
		return errors.New("ürünün veritabanı yok")
	case !rolAdi(v.UygulamaRolu):
		return errors.New("uygulama rolünün adı kurala uymuyor")
	case v.SahipRolu != v.UygulamaRolu+sahipSoneki:
		return errors.New("sahip rolü uygulama rolünün _owner adlısı değil")
	case len(v.GocKomutu) == 0 || slices.Contains(v.GocKomutu, ""):
		return errors.New("göç komutu yok")
	}
	return v.KayitHatasi()
}

// KayitHatasi göç kaydının ve araç kilidinin tarifini denetler. Tablo adı sorguya ve onarım komutlarına buradan geçerek girer.
func (v Veritabani) KayitHatasi() error {
	switch {
	case v.Kayit.SurumHanesi() == 0:
		return errors.New("göç kaydının biçimi tanınmıyor")
	case !rolAdi(v.GocTablosu):
		return errors.New("göç kayıt tablosunun adı kurala uymuyor")
	case (v.AracKilidi == "") == (v.AracKilidiSayisi == 0):
		return errors.New("göç aracının kilidi ya adıyla ya sayısıyla yazılır")
	}
	return nil
}

// DuzenHatasi ajanın bu düzendeki göçleri koşturup koşturamayacağıdır.
func (v Veritabani) DuzenHatasi() error {
	switch {
	case v.Duzen != GocAcilista:
		return v.RolHatasi()
	case v.KipAyariYok:
		return errors.New("uygulama açılışta göç koşmuyor")
	}
	return v.KayitHatasi()
}

// rolAdi rol/db-rol.sh'taki kuralın aynısıdır: küçük ASCII harf, rakam, alt çizgi; ayrımın kendi eklerinden biriyle bitmez.
func rolAdi(ad string) bool {
	if ad == "" || len(ad) > enUzunRol || ad[0] < 'a' || ad[0] > 'z' {
		return false
	}
	for _, ek := range []string{sahipSoneki, "_a", "_b"} {
		if strings.HasSuffix(ad, ek) {
			return false
		}
	}
	return strings.Trim(ad, "abcdefghijklmnopqrstuvwxyz0123456789_") == ""
}

var skynotify = Veritabani{
	Ad: "skynotify", Duzen: GocAcilista, Kayit: KayitGolangMigrate, AracKilidi: "skynotify-backend migrations",
	DokumTablolari: []string{"schema_migrations", "mail_queue", "mail_task_links"},
	UygulamaRolu:   "skynotify", SahipRolu: "skynotify_owner", GocTablosu: "schema_migrations",
	GocKomutu: []string{"./skynotify-backend", "migrate"},
}

var skymail = Veritabani{
	Ad: "skymail", Duzen: GocAcilista, Kayit: KayitGolangMigrate, AracKilidi: "skymail-backend migrations",
	DokumTablolari: []string{"schema_migrations", "addresses", "messages"},
	UygulamaRolu:   "skymail", SahipRolu: "skymail_owner", GocTablosu: "schema_migrations",
	GocKomutu: []string{"./skymail-backend", "migrate"},
}

var core = Veritabani{
	Ad: "core", Duzen: GocAcilista, Kayit: KayitSurumSatiri, AracKilidi: "core-backend migrations", KipYokken: "apply",
	DokumTablolari: []string{"schema_migrations", "users", "account_deletion_requests"},
	UygulamaRolu:   "core", SahipRolu: "core_owner", GocTablosu: "schema_migrations",
	GocKomutu: []string{"./core-backend", "migrate"},
}

var hesapMerkezi = Veritabani{
	Ad: "account_center", Duzen: GocAyriIs, Kayit: KayitDosyaAdi, AracKilidiSayisi: 781904214, KipAyariYok: true,
	DokumTablolari: []string{"account_center_schema_migrations", "account_sessions"},
	UygulamaRolu:   "account_center", SahipRolu: "account_center_owner", GocTablosu: "account_center_schema_migrations",
	GocKomutu: []string{"node", "scripts/migrate.mjs"},
}

// katalog: canlı kipte uygulanabilen tek ürün skymail-frontend. Göçlü ürünler kapalıdır; account-center ancak veritabanının
// rolleri ayrılınca yayınlanabilir, çünkü uygulaması açılışta göç koşmaz.
//
// Yayın kurtarma aracı bu tabloyu kaynaktan, satır satır okur: ürünlerin içine iç içe değişmez yazılmaz, araç yeni ürünü
// tanımadan ürün eklenmez.
var katalog = []Urun{
	{
		Ad: "skymail-frontend", Ortam: OrtamProduction, Imaj: "ghcr.io/skylab-kulubu/skymail-frontend",
		Uygulama: "sky-lab-production-skymail-frontend-iarzm2", Goc: false,
		Saglik: "https://mail.yildizskylab.com/api/health", SaglikKod: 200, Isaretli: "https://mail.yildizskylab.com/login",
		CanliOlabilir: true,
	},
	{
		Ad: "skynotify-backend", Ortam: OrtamProduction, Imaj: "ghcr.io/skylab-kulubu/skynotify-backend",
		Uygulama: "sky-lab-production-skynotify-backend-bxopw7", Goc: true, Veritabani: skynotify,
		Saglik: "https://api.yildizskylab.com/api/skynotify/ready", SaglikKod: 204,
	},
	{
		Ad: "core-backend", Ortam: OrtamProduction, Imaj: "ghcr.io/skylab-kulubu/core-backend",
		Uygulama: "sky-lab-production-core-8qn0in", Goc: true, Veritabani: core,
		Saglik: "https://api.yildizskylab.com/v1/ready", SaglikKod: 204,
	},
	{
		Ad: "account-center", Ortam: OrtamProduction, Imaj: "ghcr.io/skylab-kulubu/account-center",
		Uygulama: "sky-lab-production-accountcenter-kxerqj", Goc: true, Veritabani: hesapMerkezi,
		Saglik: "https://my.yildizskylab.com/api/health", SaglikKod: 200,
	},
	{
		Ad: "skynotify-frontend", Ortam: OrtamProduction, Imaj: "ghcr.io/skylab-kulubu/skynotify-frontend",
		Uygulama: "sky-lab-production-skynotify-frontend-z32ui5", Goc: false,
		Saglik: "https://notify.yildizskylab.com/api/health", SaglikKod: 200, Isaretli: "https://notify.yildizskylab.com/login",
	},
	{
		Ad: "skymail-backend", Ortam: OrtamProduction, Imaj: "ghcr.io/skylab-kulubu/skymail-backend",
		Uygulama: "sky-lab-production-skymail-backend-wnhuqq", Goc: true, Veritabani: skymail,
	},
}

// Urunler katalogdaki ürünlerin kopyasıdır, katalogdaki sırayla.
func Urunler() []Urun { return slices.Clone(katalog) }

// GocKabi ürünün göç işinin koştuğu tek seferlik kabın adıdır (GocAyriIs). Yaşayan bir göç kabı varken sahip girişi
// kapatılmaz.
func GocKabi(urun string) string { return "skylab-goc-" + urun }

// UrunBul katalogdan ürünü bulur.
func UrunBul(ad string) (Urun, bool) {
	for _, u := range katalog {
		if u.Ad == ad {
			return u, true
		}
	}
	return Urun{}, false
}

// sonraDenetimleri, planın "yayından N saat sonra yeniden bak" diye isteyebileceği salt okur denetimlerdir.
var sonraDenetimleri = []string{"dis-saglik", "kosan-ozet"}

// SonraDenetimiMi ad'ın bilinen bir sonra denetimi olup olmadığını söyler.
func SonraDenetimiMi(ad string) bool { return slices.Contains(sonraDenetimleri, ad) }
