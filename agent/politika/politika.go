// Package politika yayın ajanının sürümüne gömülü kurallarıdır (ADR 0105 karar 2 ve 4, spec §5.1): onaylayıcılar,
// güvenilir plan yazarları, kayıt türleri (her birinin ortamı, görevi, iş akışı, olayı, oluşturanı, onayı) ve hatta
// giren ürünlerin kataloğu. Depodaki bir dosyayı (ör. ekip.liste) değiştirmek bunları değiştirmez: değişiklik yeni bir
// ajan sürümü ister (PR, inceleme, kanıtlı derleme, kurulum).
package politika

import (
	"slices"
	"time"
)

// Platform deposu: kayıtların, koşuların ve yapıtların tek kaynağı.
const (
	Sahip   = "skylab-kulubu"
	Depo    = "skylab-infra"
	TamDepo = Sahip + "/" + Depo
	AnaDal  = "main"
)

// onaylayicilar ortam onayını verebilecek GitHub adlarıdır (bugün yalnız Yusuf; ADR 0105 sapma 7).
var onaylayicilar = []string{"yustyy"}

// guvenilirPlanYazarlari: PR planı (AJ-7, spec §7.1 madde 2) yalnız bu adların aynı depodaki dallarından hesaplanır.
// Depodaki ekip.liste yalnız trenin kapsam denetimi içindir.
var guvenilirPlanYazarlari = []string{"yustyy"}

// OnaylayiciMi login'in gömülü onaylayıcı listesinde olup olmadığını söyler.
func OnaylayiciMi(login string) bool { return slices.Contains(onaylayicilar, login) }

// GuvenilirPlanYazariMi login'in gömülü güvenilir plan yazarları listesinde olup olmadığını söyler.
func GuvenilirPlanYazariMi(login string) bool { return slices.Contains(guvenilirPlanYazarlari, login) }

// Tur bir Deployment kaydının türüdür.
type Tur string

const (
	// Toplu ürün yayını (toplu yayın): bir ya da birkaç ürün, tek onay.
	Toplu Tur = "toplu"
	// Plan platform ayarlarının asıl planı: main push'unda, onaysız; ajan planı hesaplar (spec §7.1 madde 3).
	Plan Tur = "plan"
	// Ayar production-config onayından sonra planın uygulanması.
	Ayar Tur = "ayar"
	// Gorev onaylı tek seferlik görev (bilet 25).
	Gorev Tur = "gorev"
)

// Kural bir kayıt türünün beklenen kaynağıdır. AJ-1 her alanı kaydın kendisinden ve koşusundan doğrular.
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
	// Onay: koşu ortam onayından geçmiş olmalı (onay geçmişinde ortam, approved, onaylayan listede).
	Onay bool
	// Is: koşuda kaydı açan işin adı. Onaylı türlerde ortam kapısında bekleyen iştir; kayıt bu iş koşarken açılmış
	// olmalı, plan yapıtı bu iş beklemeye başlamadan önce yüklenmiş olmalı.
	Is string
	// Yapit: kaydın planı koşunun "plan-<deneme>" yapıtındaki plan.json'dur (yoksa plan ajanın kendi günlüğündedir).
	Yapit bool
}

const (
	olusturanTren    = "skylab-release[bot]"
	olusturanActions = "github-actions[bot]"
)

// Ortamlar (GitHub environments). Plan kaydı onaysızdır; ayrı ortam adı production-config'in geçmişini karıştırmaz.
const (
	OrtamProduction         = "production"
	OrtamProductionKeycloak = "production-keycloak"
	OrtamProductionConfig   = "production-config"
	OrtamPlan               = "plan"
)

var kurallar = []Kural{
	{
		Tur: Toplu, Ortamlar: []string{OrtamProduction, OrtamProductionKeycloak}, Gorev: "deploy:toplu",
		IsAkisi: ".github/workflows/toplu-yayin.yml", Olay: "workflow_dispatch", Olusturan: olusturanTren,
		Onay: true, Is: "yayin", Yapit: true,
	},
	{
		Tur: Plan, Ortamlar: []string{OrtamPlan}, Gorev: "plan",
		IsAkisi: ".github/workflows/ayar-uygula.yml", Olay: "push", Olusturan: olusturanActions,
		Onay: false, Is: "plan", Yapit: false,
	},
	{
		Tur: Ayar, Ortamlar: []string{OrtamProductionConfig}, Gorev: "deploy:ayar",
		IsAkisi: ".github/workflows/ayar-uygula.yml", Olay: "push", Olusturan: olusturanActions,
		Onay: true, Is: "uygula", Yapit: false,
	},
	{
		Tur: Gorev, Ortamlar: []string{OrtamProductionConfig}, Gorev: "deploy:gorev",
		IsAkisi: ".github/workflows/gorev.yml", Olay: "workflow_dispatch", Olusturan: olusturanActions,
		Onay: true, Is: "gorev", Yapit: true,
	},
}

// KuralBul ortam ve görev adından kaydın kuralını bulur. Bulunamazsa kayıt ajanın değildir (ör. GitHub'ın ortam işi
// için kendiliğinden açtığı task "deploy" kaydı) ve yok sayılır.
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
	// EnUzunPlanOmru: plan.json'un son geçerliliği oluşturulmasından en çok bu kadar sonra olabilir; ajanın kendi
	// hesapladığı ayar planı da bu kadar eskiyse onaylı sayılmaz.
	EnUzunPlanOmru = 24 * time.Hour
	// IlkEbeveynSiniri: kaydın commit'i main'in ilk ebeveyn zincirinde en çok bu kadar geride aranır.
	IlkEbeveynSiniri = 1000
	// EnBuyukPlan: plan.json'un ve yapıt arşivinin üst sınırı (bayt).
	EnBuyukPlan = 1 << 20
	// KayitPenceresi: bundan eski Deployment kayıtları yoklanmaz.
	KayitPenceresi = 7 * 24 * time.Hour
)

// Urun hatta giren bir ürünün gömülü kimliğidir. Plan yalnız ürün adını ve özetleri taşır; uygulamayı, imajı ve sağlık
// ucunu ajan buradan alır (bir plan katalog dışındaki bir uygulamaya ya da imaja dokunamaz).
type Urun struct {
	Ad string
	// Ortam: ürünün yayınlandığı GitHub ortamı.
	Ortam string
	// Imaj: GHCR imajı (etiketsiz).
	Imaj string
	// Uygulama: Dokploy appName (Swarm servis adı aynı).
	Uygulama string
	// Goc: ürünün veritabanı göçü var mı (göçlü ürün Faz 2b'de girer; AJ-5 kuralı buna bakar).
	Goc bool
	// Saglik: dış sağlık ucu (P8: üç ardışık beklenen kod).
	Saglik    string
	SaglikKod int
}

// katalog: Faz 1 (pilot) yalnız skymail-frontend. Öbür ürünler hatta girerken (bilet 14, 15, 23) eklenir.
var katalog = []Urun{
	{
		Ad: "skymail-frontend", Ortam: OrtamProduction, Imaj: "ghcr.io/skylab-kulubu/skymail-frontend",
		Uygulama: "sky-lab-production-skymail-frontend-iarzm2", Goc: false,
		Saglik: "https://mail.yildizskylab.com/api/health", SaglikKod: 200,
	},
}

// UrunBul katalogdan ürünü bulur.
func UrunBul(ad string) (Urun, bool) {
	for _, u := range katalog {
		if u.Ad == ad {
			return u, true
		}
	}
	return Urun{}, false
}

// SonraDenetimleri AJ-11'de planın isteyebileceği salt okur denetimlerdir.
var sonraDenetimleri = []string{"dis-saglik", "kosan-ozet"}

// SonraDenetimiMi ad'ın bilinen bir sonra denetimi olup olmadığını söyler.
func SonraDenetimiMi(ad string) bool { return slices.Contains(sonraDenetimleri, ad) }
