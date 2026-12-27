// Package akis, toplu yayının onaydan önce hazırladığı planı ve onaydan
// sonra aynı kaynaklardan topladığı kanıtları birbirine bağlar.
package akis

import (
	"context"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/toplu/hazirlik"
)

// AjanSurumu planı okuyacak ajanın sürümüdür. Sunucuda kurulu sürümle aynı olmalı, ajan başka sürümün planını reddeder.
const AjanSurumu = "v0.6.0"

type Istek struct {
	Ad        string
	KaynakSHA string // Boşsa son uygun main commit'i seçilir. Geri alırken zorunludur.
	Duzeltme  bool   // Site şu an sağlıksız ve yayın onu düzeltiyor. Plana ve onay metnine yazılır.
}

type Girdi struct {
	Kosu         int64
	Deneme       int
	KaynakCommit string // İş akışını çalıştıran platform deposu commit'i.
	AjanSurumu   string
	Urunler      []Istek
	YasakGoc     []string
	Ekip         []string
	GeriAl       bool
	Gercek       bool // Onaydan sonra gerçekten yayımlanır. Kapalıysa koşu yalnız doğrular.
	Simdi        time.Time
}

// Okuyucu bütün kapıları denetler. Eksik veya doğrulanamayan bir kapı hata döndürür.
// Onaydan sonraki okumada tüm kaynaklar ilk plandaki commit'lere sabitlenir.
type Okuyucu interface {
	Oku(context.Context, Girdi) ([]Kanit, error)
}

type Kanit struct {
	Urun        plan.Urun
	Kapsam      []PR
	Girmeyen    []int
	Gocler      []Goc
	UyariSayisi int
	Surum       string // Geri almada boş.
	SurumNotu   string // Release'in tam notu. Kaynağın sürümü zaten açıksa boş.
	// SandboxSorunu geri almada onaylayana gösterilir. Yayını durdurmaz, onayın özetine girmez.
	SandboxSorunu string
}

type PR = hazirlik.PR

// Goc plandaki göçün, onaylayana gösterilen bilgileriyle halidir.
type Goc struct {
	plan.Goc
	Dosya      string
	LintDisi   bool     // Göç denetiminden önce birleşmiş, kilit kurallarından geçmemiş.
	Istisnalar []string // Kilit kurallarından gerekçeli muafiyetler, "kural: gerekçe".
}

// Cikti.Plan, zip içindeki tek plan.json dosyasının baytlarıdır. Ozet bu
// baytların, KanitOzeti ise kapsam ve denetim girdilerinin sha256 özetidir.
type Cikti struct {
	Plan       []byte
	Ozet       string
	KanitOzeti string
	OnayMetni  string
	Ortam      string
	Kanitlar   []Kanit
}
