package tofu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/arac"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/sabitler"
)

// Olcum, Dokploy topluluk sağlayıcısının bizim kurulumumuzu karşılayıp karşılamadığını canlıda, SALT OKUR ölçer
// (skylab-deployer dokploy-olc). Hiçbir şey yazmaz ve hiçbir state saklamaz:
//   - Dokploy'dan uygulama, Postgres ve Redis listesi okunur; yönetilmeyen uygulamalar (Haric) içe aktarılmaz.
//   - Geçici bir kök modülde her biri için içe aktarma (import) bloğu kurulur; OpenTofu yapılandırmayı canlıdan
//     kendisi üretir (-generate-config-out) ve aynı koşuda planlar. Sağlayıcı okuduğunu doğru geri yazabiliyorsa her
//     kaynağın planı "yalnız içe aktar" olmalı (sıfır fark). Fark veren her öznitelik sayılır.
//   - Dokploy'daki alanlardan sağlayıcının şemasında karşılığı olmayanlar sayılır (değer basılmadan).
//   - Ortam metinlerinde OpenBao referansı olmayan PASSWORD/SECRET/TOKEN satırları sayılır (değer basılmadan).
//
// Sağlayıcı yalnız ajanın vekilinden geçer ve vekil yalnız okuma uçlarına GET'i geçirir: plan sırasında Dokploy'a
// yazma isteği teknik olarak gidemez; reddedilen istek sayısı raporda. Plan dosyası koşuya özgü rastgele bir
// parolayla şifrelenir ve koşu bitince çalışma dizini silinir.
type Olcum struct {
	Kurucu        *arac.Kurucu
	Calisma       string
	Calistirici   Calistirici
	DokployAdresi string
	Dokploy       DokployAnahtari
	// Okuyucu ajanın Dokploy istemcisi (GET).
	Okuyucu interface {
		Oku(ctx context.Context, uc string, sorgu url.Values, v any) error
	}
	// Haric appName'inde bu parçalardan biri (ad sınırında) geçen servisler yönetilmez (yalnız adları sayılır).
	Haric  []string
	Cikti  io.Writer
	Gunluk func(format string, a ...any)
	// Rapor JSON raporunun yazılacağı dosya (0600; boşsa yazılmaz).
	Rapor string
}

// olcumOkumaUclari sağlayıcının okuma yollarının kullandığı Dokploy uçlarıdır (sürüm 0.8.0); ölçümde vekil yalnız
// bunlara GET geçirir.
var olcumOkumaUclari = []string{"application.one", "application.readTraefikConfig", "mounts.one", "postgres.one", "redis.one"}

var reKimlik = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// OlcumRaporu ölçümün sonucudur (değer yok).
type OlcumRaporu struct {
	Zaman     string         `json:"zaman"`
	Uygulama  int            `json:"uygulama"`
	Haric     []string       `json:"haric"`
	Kaynaklar map[string]int `json:"kaynaklar"`
	// KapsamDisi ölçülmeyen Dokploy servis türleri ve sayıları (compose, mariadb …).
	KapsamDisi map[string]int            `json:"kapsam_disi"`
	Atlanan    int                       `json:"atlanan_gecersiz_kimlik"`
	SifirFark  int                       `json:"sifir_fark"`
	Farkli     map[string]map[string]int `json:"farkli_oznitelikler"`
	// Okunmayan: Dokploy'da dolu olup sağlayıcının içe aktardığı state'te boş kalan öznitelikler.
	Okunmayan map[string]map[string]int `json:"dokployda_dolu_statete_bos"`
	Eylemler  map[string]int            `json:"eylemler"`
	// Okunamayan sağlayıcının okuyamadığı kaynaklar; EksikYapilandirma okunan ama okunandan üretilen yapılandırması
	// sağlayıcının kurallarına uymadığı için planlanamayan kaynaklar.
	Okunamayan        []string          `json:"okunamayan"`
	EksikYapilandirma []string          `json:"eksik_yapilandirma"`
	Hatalar           []string          `json:"hatalar"`
	KarsiliksizAlan   map[string]int    `json:"saglayicida_karsiligi_olmayan_alanlar"`
	DuzSir            map[string]int    `json:"duz_sir_satirlari"`
	ReddedilenIstek   int64             `json:"reddedilen_istek"`
	KaynakUygulamasi  map[string]string `json:"kaynak_uygulama"`
}

type hedef struct {
	tur, ad, id, uygulama string
	// tam: Dokploy'un .one yanıtı (yalnız bellekte; alan karşılaştırması için).
	tam map[string]any
}

// olcumServisleri project.all'daki servis listeleri: anahtar → (kimlik alanı, okuma ucu, kaynak türü). Listede olmayan
// servisler (compose, mariadb, mongo, mysql, libsql) ölçülmez, yalnız sayılır.
var olcumServisleri = map[string]struct{ kimlik, uc, tur string }{
	"applications": {"applicationId", "application.one", "dokploy_application"},
	"postgres":     {"postgresId", "postgres.one", "dokploy_postgres"},
	"redis":        {"redisId", "redis.one", "dokploy_redis"},
}

var kapsamDisiServisler = map[string]string{"compose": "composeId", "mariadb": "mariadbId", "mongo": "mongoId",
	"mysql": "mysqlId", "libsql": "libsqlId"}

// haricMi appName'in yönetilmeyenlerden olup olmadığını söyler: parça ad sınırında (-, _, . ya da baş/son) eşleşmeli.
func haricMi(appName string, haric []string) bool {
	for _, h := range haric {
		if regexp.MustCompile(`(^|[-_.])` + regexp.QuoteMeta(h) + `([-_.]|$)`).MatchString(appName) {
			return true
		}
	}
	return false
}

// Kos ölçümü yapar ve raporu basar.
func (o *Olcum) Kos(ctx context.Context) (OlcumRaporu, error) {
	r := OlcumRaporu{Zaman: time.Now().UTC().Format(time.RFC3339), Kaynaklar: map[string]int{}, KapsamDisi: map[string]int{},
		Farkli: map[string]map[string]int{}, Okunmayan: map[string]map[string]int{}, Eylemler: map[string]int{},
		KarsiliksizAlan: map[string]int{}, DuzSir: map[string]int{}, KaynakUygulamasi: map[string]string{}}
	// Önceki bir koşu öldüyse kalan çalışma dizinleri (üretilen yapılandırma açık metin taşır) silinir.
	if es, err := os.ReadDir(o.Calisma); err == nil {
		for _, e := range es {
			if strings.HasPrefix(e.Name(), "is-") {
				_ = os.RemoveAll(filepath.Join(o.Calisma, e.Name()))
			}
		}
	}
	var projeler any
	if err := o.Okuyucu.Oku(ctx, "project.all", nil, &projeler); err != nil {
		return r, fmt.Errorf("Dokploy proje listesi: %w", err)
	}
	// project.all yalnız kimlikleri verir; adlar ve ayrıntı her servisin kendi okuma ucundan gelir.
	type servis struct{ anahtar, id string }
	var servisler []servis
	gorulen := map[string]bool{}
	yuru(projeler, func(anahtar string, m map[string]any) {
		if sv, ok := olcumServisleri[anahtar]; ok {
			if id, _ := m[sv.kimlik].(string); id != "" && !gorulen[anahtar+id] {
				gorulen[anahtar+id] = true
				servisler = append(servisler, servis{anahtar, id})
			}
		}
		if alan, ok := kapsamDisiServisler[anahtar]; ok && m[alan] != nil {
			r.KapsamDisi[anahtar]++
		}
		// Proje ve ortam düzeyindeki ortak değişkenler de taranır.
		if m["applicationId"] == nil && m["postgresId"] == nil && m["redisId"] == nil {
			if _, var_ := m["env"].(string); var_ && (m["projectId"] != nil || m["environmentId"] != nil) {
				ad, _ := m["name"].(string)
				o.duzSirSay("ortak "+ad, m, r.DuzSir)
			}
		}
	})
	var hedefler []hedef
	sayac := map[string]int{}
	ekle := func(tur, id, uygulama string, tam map[string]any) {
		sayac[tur]++
		h := hedef{tur: tur, ad: fmt.Sprintf("k%d", sayac[tur]), id: id, uygulama: uygulama, tam: tam}
		hedefler = append(hedefler, h)
		r.KaynakUygulamasi[tur+"."+h.ad] = uygulama
	}
	for _, sv := range servisler {
		tanim := olcumServisleri[sv.anahtar]
		if !reKimlik.MatchString(sv.id) {
			r.Atlanan++
			continue
		}
		var tam map[string]any
		if err := o.Okuyucu.Oku(ctx, tanim.uc, url.Values{tanim.kimlik: {sv.id}}, &tam); err != nil {
			r.Hatalar = append(r.Hatalar, tanim.uc+" okunamadı")
			continue
		}
		appName, _ := tam["appName"].(string)
		if appName == "" {
			r.Atlanan++
			continue
		}
		if haricMi(appName, o.Haric) {
			if !slices.Contains(r.Haric, appName) {
				r.Haric = append(r.Haric, appName)
			}
			continue
		}
		o.duzSirSay(appName, tam, r.DuzSir)
		ekle(tanim.tur, sv.id, appName, tam)
		if sv.anahtar != "applications" {
			continue
		}
		r.Uygulama++
		for _, d := range dizi(tam["domains"]) {
			did, _ := d["domainId"].(string)
			if !reKimlik.MatchString(did) {
				r.Atlanan++
				continue
			}
			ekle("dokploy_domain", "application:"+sv.id+":"+did, appName, d)
		}
		for _, mt := range dizi(tam["mounts"]) {
			mid, _ := mt["mountId"].(string)
			if !reKimlik.MatchString(mid) {
				r.Atlanan++
				continue
			}
			ekle("dokploy_mount", mid, appName, mt)
		}
	}
	slices.Sort(r.Haric)
	for _, h := range hedefler {
		r.Kaynaklar[h.tur]++
	}
	if len(hedefler) == 0 {
		o.yaz(r)
		return r, errors.New("içe aktarılacak kaynak bulunamadı")
	}
	sema, err := o.planla(ctx, &r, hedefler)
	if err != nil {
		o.yaz(r)
		return r, err
	}
	// Dokploy alanlarından sağlayıcının şemasında karşılığı olmayanlar (değeri dolu, düz alanlar).
	for _, h := range hedefler {
		if h.tur != "dokploy_application" {
			continue
		}
		for k, v := range h.tam {
			// İç nesne ve nesne dizileri ilişkilerdir (alan adları, bağlar, proje), ayrı kaynaklar.
			if bosDeger(v) || slices.Contains(sema, yilanAdi(k)) || iliski(v) || k == "applicationId" {
				continue
			}
			r.KarsiliksizAlan[k]++
		}
	}
	o.yaz(r)
	return r, nil
}

// kilitDosyasi geçici kökün kilit dosyasıdır: sabit sürüm, sabit zip özetleri (zh:) ve aynadaki (sabit özetle
// doğrulanmış) zip'in içerik özeti (h1:). OpenTofu kurulu paketi h1 ile, aynadaki arşivi zh ile doğrular.
func kilitDosyasi(ayna string) (string, error) {
	s := sabitler.Dokploy
	zipYolu := filepath.Join(ayna, filepath.FromSlash(s.TamAdres), s.ZipAdi(arac.Platform()))
	b, err := os.ReadFile(zipYolu)
	if err != nil {
		return "", fmt.Errorf("aynadaki sağlayıcı okunamadı: %w", err)
	}
	h1, err := arac.H1(b)
	if err != nil {
		return "", err
	}
	ozetler := []string{h1}
	for _, oz := range s.Ozetler {
		ozetler = append(ozetler, "zh:"+oz)
	}
	slices.Sort(ozetler)
	var k strings.Builder
	fmt.Fprintf(&k, "provider %q {\n  version     = %q\n  constraints = %q\n  hashes = [\n", s.TamAdres, s.Surum, s.Surum)
	for _, o := range ozetler {
		fmt.Fprintf(&k, "    %q,\n", o)
	}
	k.WriteString("  ]\n}\n")
	return k.String(), nil
}

// planla geçici kökte içe aktarmayı planlar; düşen kaynakları (okunamayan ya da yapılandırması eksik) çıkarıp en çok
// beş kez yeniden dener. Sağlayıcının dokploy_application şemasındaki öznitelik adlarını döner.
func (o *Olcum) planla(ctx context.Context, r *OlcumRaporu, hedefler []hedef) ([]string, error) {
	a, err := o.Kurucu.Kur(ctx)
	if err != nil {
		return nil, fmt.Errorf("OpenTofu kurulamadı: %w", err)
	}
	calisma, err := calismaDizini(o.Calisma)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(calisma)
	kok := filepath.Join(calisma, "kok")
	state := filepath.Join(calisma, "state")
	for _, d := range []string{kok, state} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return nil, err
		}
	}
	kilit, err := kilitDosyasi(a.Ayna)
	if err != nil {
		return nil, err
	}
	if err := yazAtomik(filepath.Join(kok, ".terraform.lock.hcl"), []byte(kilit)); err != nil {
		return nil, err
	}
	dv, err := dokployVekili(o.DokployAdresi, o.Dokploy, olcumOkumaUclari, nil, true, o.gunluk)
	if err != nil {
		return nil, err
	}
	defer func() { r.ReddedilenIstek = dv.Reddedilen(); dv.Kapat() }()
	parola, err := kosuAnahtari()
	if err != nil {
		return nil, err
	}
	cli := filepath.Join(calisma, "tofu.tfrc")
	if err := yazAtomik(cli, []byte(arac.CLIAyari(a.Ayna, tamAdresler()))); err != nil {
		return nil, err
	}
	ortam := append(temelOrtam(calisma),
		"TF_CLI_CONFIG_FILE="+cli,
		"TF_ENCRYPTION="+olcumSifrelemesi(parola),
		ortamSatiri("TF_VAR_dokploy_adresi", dv.Adres+"/api"),
		ortamSatiri("TF_VAR_dokploy_anahtari", dv.Anahtar),
	)
	kos := func(arglar ...string) (Sonuc, error) {
		return o.calistirici().Calistir(ctx, a.Tofu, Is{Kok: kok, Calisma: calisma, State: state, Arglar: arglar, Ortam: ortam})
	}
	uretilen := filepath.Join(kok, "uretilen.tf")
	plan := filepath.Join(calisma, "olcum.tfplan")
	kalan := hedefler
	for tur := 0; ; tur++ {
		_ = os.Remove(uretilen)
		if err := yazAtomik(filepath.Join(kok, "ana.tf"), []byte(olcumYapilandirmasi(kalan))); err != nil {
			return nil, err
		}
		if tur == 0 {
			s, err := kos("init", "-input=false", "-no-color", "-lockfile=readonly")
			if err != nil {
				return nil, err
			}
			if s.Kod != 0 {
				o.gunluk("init: %s", kaynakSatirlariniAt(s.Hata))
				return nil, errors.New("tofu init düştü")
			}
		}
		s, err := kos("plan", "-input=false", "-no-color", "-generate-config-out="+uretilen, "-out="+plan)
		if err != nil {
			return nil, err
		}
		if s.Kod == 0 {
			break
		}
		o.gunluk("ölçüm planı (tur %d) çıkış %d: %s", tur, s.Kod, kaynakSatirlariniAt(s.Hata))
		bloklar := hataBloklari(string(s.Hata))
		dusen := map[string]bool{}
		adressiz := false
		for _, b := range bloklar {
			if !slices.Contains(r.Hatalar, b.baslik) {
				r.Hatalar = append(r.Hatalar, b.baslik)
			}
			if b.adres == "" {
				adressiz = true
				continue
			}
			dusen[b.adres] = true
			// Okuma başarılı, ama OpenTofu'nun okunandan ürettiği yapılandırma sağlayıcının kurallarına uymuyor
			// (zorunlu gizli alan boş, izinli değer listesi dışında bir değer …): sağlayıcı kendi okuduğunu geri
			// yazamıyor demektir.
			if strings.Contains(b.baslik, "Missing Configuration") || strings.Contains(b.baslik, "Invalid Attribute") ||
				strings.Contains(b.baslik, "Invalid Configuration") {
				dusen[b.adres+"#eksik"] = true
			}
		}
		if len(dusen) == 0 || tur == 4 {
			return nil, errors.New("ölçüm planı düştü (hata başlıkları raporda, ayrıntı tam günlükte)")
		}
		var yeni []hedef
		for _, h := range kalan {
			adr := h.tur + "." + h.ad
			if !dusen[adr] {
				yeni = append(yeni, h)
				continue
			}
			if dusen[adr+"#eksik"] {
				r.EksikYapilandirma = append(r.EksikYapilandirma, h.tur+" "+h.uygulama)
			} else {
				r.Okunamayan = append(r.Okunamayan, h.tur+" "+h.uygulama)
			}
		}
		if len(yeni) == len(kalan) && adressiz {
			return nil, errors.New("ölçüm planı adres taşımayan bir hatayla düştü (hata başlıkları raporda)")
		}
		if len(yeni) == 0 {
			return nil, errors.New("hiçbir kaynak planlanamadı")
		}
		kalan = yeni
	}
	g, err := kos("show", "-json", "-no-color", plan)
	if err != nil || g.Kod != 0 {
		return nil, errors.New("tofu show düştü")
	}
	var p struct {
		ResourceChanges []map[string]any `json:"resource_changes"`
	}
	if err := sayiliCoz(g.Cikti, &p); err != nil {
		return nil, err
	}
	clear(g.Cikti)
	tamlar := map[string]map[string]any{}
	for _, h := range kalan {
		tamlar[h.tur+"."+h.ad] = h.tam
	}
	for _, rc := range p.ResourceChanges {
		tur, _ := rc["type"].(string)
		ad, _ := rc["name"].(string)
		ch, _ := rc["change"].(map[string]any)
		e := strings.Join(eylemListesi(ch["actions"]), "+")
		r.Eylemler[tur+" "+e]++
		// Sadakat: Dokploy'da dolu olan her düz alan, sağlayıcının içe aktardığı state'te de dolu olmalı.
		once, _ := ch["before"].(map[string]any)
		for k, v := range tamlar[tur+"."+ad] {
			if bosDeger(v) || iliski(v) {
				continue
			}
			sa := yilanAdi(k)
			if x, var_ := once[sa]; var_ && bosDeger(x) {
				if r.Okunmayan[tur] == nil {
					r.Okunmayan[tur] = map[string]int{}
				}
				r.Okunmayan[tur][sa]++
			}
		}
		if e == "no-op" {
			r.SifirFark++
			continue
		}
		for _, alan := range degisenAlanlar(ch) {
			if r.Farkli[tur] == nil {
				r.Farkli[tur] = map[string]int{}
			}
			r.Farkli[tur][alan]++
		}
	}
	sm, err := kos("providers", "schema", "-json")
	if err != nil || sm.Kod != 0 {
		return nil, errors.New("tofu providers schema düştü")
	}
	var sema struct {
		Saglayicilar map[string]struct {
			Kaynaklar map[string]struct {
				Blok struct {
					Oznitelikler map[string]any `json:"attributes"`
				} `json:"block"`
			} `json:"resource_schemas"`
		} `json:"provider_schemas"`
	}
	if err := json.Unmarshal(sm.Cikti, &sema); err != nil {
		return nil, err
	}
	var adlar []string
	for _, s := range sema.Saglayicilar {
		for ad := range s.Kaynaklar["dokploy_application"].Blok.Oznitelikler {
			adlar = append(adlar, ad)
		}
	}
	return adlar, nil
}

func (o *Olcum) calistirici() Calistirici {
	if o.Calistirici != nil {
		return o.Calistirici
	}
	return Dogrudan{}
}

func (o *Olcum) gunluk(format string, a ...any) {
	if o.Gunluk != nil {
		o.Gunluk("[dokploy-olc] "+format, a...)
	}
}

// olcumSifrelemesi ölçümün plan şifrelemesidir: koşuya özgü rastgele parola (bellekte; koşu bitince yok olur).
func olcumSifrelemesi(parola string) string {
	return fmt.Sprintf(`key_provider "pbkdf2" "olcum" {
  passphrase = %q
}
method "aes_gcm" "olcum" {
  keys = key_provider.pbkdf2.olcum
}
state {
  method   = method.aes_gcm.olcum
  enforced = true
}
plan {
  method   = method.aes_gcm.olcum
  enforced = true
}
`, parola)
}

// olcumYapilandirmasi geçici kökün yapılandırmasıdır: sağlayıcı ve içe aktarma blokları (kaynak blokları OpenTofu'nun
// ürettiği dosyadadır).
func olcumYapilandirmasi(h []hedef) string {
	var b strings.Builder
	fmt.Fprintf(&b, `terraform {
  required_providers {
    dokploy = {
      source  = %q
      version = "= %s"
    }
  }
  encryption {
    state {
      enforced = true
    }
    plan {
      enforced = true
    }
  }
}

variable "dokploy_adresi" {
  type      = string
  sensitive = true
  ephemeral = true
}

variable "dokploy_anahtari" {
  type      = string
  sensitive = true
  ephemeral = true
}

provider "dokploy" {
  host    = var.dokploy_adresi
  api_key = var.dokploy_anahtari
}
`, sabitler.Dokploy.Kaynak, sabitler.Dokploy.Surum)
	for _, x := range h {
		fmt.Fprintf(&b, "\nimport {\n  to = %s.%s\n  id = %q\n}\n", x.tur, x.ad, x.id)
	}
	return b.String()
}

type hataBlogu struct{ baslik, adres string }

var (
	reHataBaslangici = regexp.MustCompile(`(?m)^[│╷╵ ]*Error: (.{1,160})$`)
	reWith           = regexp.MustCompile(`with (dokploy_[a-z_]+\.k[0-9]+)`)
	reKaynakSatiri   = regexp.MustCompile(`(?m)^[│ ]*[0-9]+: .*$`)
)

// hataBloklari OpenTofu'nun hata çıktısını "Error:" başlıklarına böler; her bloğun başlığını ve (varsa) ilgili
// kaynağın adresini döner. Başlıklar değer taşımaz; kaynak satırları alınmaz.
func hataBloklari(hata string) []hataBlogu {
	konumlar := reHataBaslangici.FindAllStringSubmatchIndex(hata, -1)
	var l []hataBlogu
	for i, k := range konumlar {
		son := len(hata)
		if i+1 < len(konumlar) {
			son = konumlar[i+1][0]
		}
		b := hataBlogu{baslik: hata[k[2]:k[3]]}
		if m := reWith.FindStringSubmatch(hata[k[0]:son]); m != nil {
			b.adres = m[1]
		}
		l = append(l, b)
	}
	return l
}

// kaynakSatirlariniAt hata çıktısından yapılandırma kaynak satırlarını (üretilen yapılandırma canlı değer taşır) atar.
func kaynakSatirlariniAt(b []byte) string {
	return kisalt([]byte(reKaynakSatiri.ReplaceAllString(string(b), "    [kaynak satırı atıldı]")))
}

var (
	reSirAdi      = regexp.MustCompile(`(?i)(PASSWORD|PASSWD|PASS$|_PASS_|SECRET|TOKEN|API_?KEY|PRIVATE_?KEY|CREDENTIAL)`)
	reKimlikliURL = regexp.MustCompile(`[a-z][a-z0-9+.-]*://[^/\s:@]+:[^/\s@]+@`)
)

// duzSirSay ortam metinlerindeki düz sırları sayar (değer basılmaz): adı PASSWORD/SECRET/TOKEN/API_KEY gibi olup
// değeri OpenBao referansı (${{vault.…}}) olmayan satırlar ve kullanıcı adı/parola taşıyan adresler.
func (o *Olcum) duzSirSay(uygulama string, tam map[string]any, sayim map[string]int) {
	for _, alan := range []string{"env", "buildArgs", "buildSecrets", "previewEnv", "previewBuildArgs", "previewBuildSecrets"} {
		metin, _ := tam[alan].(string)
		for _, satir := range strings.Split(metin, "\n") {
			satir = strings.TrimSpace(satir)
			if satir == "" || strings.HasPrefix(satir, "#") {
				continue
			}
			ad, deger, ok := strings.Cut(satir, "=")
			deger = strings.Trim(strings.TrimSpace(deger), `"'`)
			if !ok || deger == "" || strings.Contains(deger, "${{vault.") {
				continue
			}
			if reSirAdi.MatchString(strings.TrimSpace(ad)) || reKimlikliURL.MatchString(deger) {
				sayim[uygulama+" "+alan]++
			}
		}
	}
}

func (o *Olcum) yaz(r OlcumRaporu) {
	w := o.Cikti
	if w == nil {
		w = io.Discard
	}
	toplam := 0
	for _, n := range r.Kaynaklar {
		toplam += n
	}
	fmt.Fprintf(w, "ÖLÇÜM (salt okur): %d uygulama, %d kaynak içe aktarıldı; %d dışarıda bırakıldı (yönetilmeyen)\n", r.Uygulama, toplam, len(r.Haric))
	for _, t := range sirali(r.Kaynaklar) {
		fmt.Fprintf(w, "  kaynak %s: %d\n", t, r.Kaynaklar[t])
	}
	for _, t := range sirali(r.KapsamDisi) {
		fmt.Fprintf(w, "  kapsam dışı servis %s: %d (ölçülmedi)\n", t, r.KapsamDisi[t])
	}
	if r.Atlanan > 0 {
		fmt.Fprintf(w, "  atlanan (geçersiz kimlik ya da ad): %d\n", r.Atlanan)
	}
	fmt.Fprintf(w, "SIFIR FARK: %d kaynak\n", r.SifirFark)
	for _, e := range sirali(r.Eylemler) {
		fmt.Fprintf(w, "  eylem %s: %d\n", e, r.Eylemler[e])
	}
	for _, t := range siraliHarita(r.Farkli) {
		for _, a := range sirali(r.Farkli[t]) {
			fmt.Fprintf(w, "FARK %s.%s: %d kaynakta\n", t, a, r.Farkli[t][a])
		}
	}
	for _, t := range siraliHarita(r.Okunmayan) {
		for _, a := range sirali(r.Okunmayan[t]) {
			fmt.Fprintf(w, "OKUNMUYOR %s.%s: Dokploy'da dolu, içe aktarılan state'te boş (%d kaynak)\n", t, a, r.Okunmayan[t][a])
		}
	}
	for _, x := range r.Okunamayan {
		fmt.Fprintf(w, "OKUNAMADI %s\n", x)
	}
	for _, x := range r.EksikYapilandirma {
		fmt.Fprintf(w, "YAPILANDIRMA GEÇERSİZ %s (okundu; okunandan üretilen yapılandırma sağlayıcının kurallarına uymuyor)\n", x)
	}
	for _, x := range r.Hatalar {
		fmt.Fprintf(w, "HATA %s\n", temizSatir(x))
	}
	for _, a := range sirali(r.KarsiliksizAlan) {
		fmt.Fprintf(w, "SAĞLAYICIDA YOK %s: %d uygulamada dolu\n", a, r.KarsiliksizAlan[a])
	}
	duz := 0
	for _, a := range sirali(r.DuzSir) {
		duz += r.DuzSir[a]
		fmt.Fprintf(w, "DÜZ SIR %s: %d satır\n", a, r.DuzSir[a])
	}
	fmt.Fprintf(w, "DÜZ SIR TOPLAM: %d satır (değer basılmadı)\n", duz)
	fmt.Fprintf(w, "VEKİL REDDETTİ: %d istek (planda yazma ya da izinsiz okuma)\n", r.ReddedilenIstek)
	for _, h := range r.Haric {
		fmt.Fprintf(w, "DIŞARIDA %s\n", h)
	}
	if o.Rapor != "" {
		if b, err := json.MarshalIndent(r, "", "  "); err == nil {
			_ = os.MkdirAll(filepath.Dir(o.Rapor), 0o700)
			_ = yazAtomik(o.Rapor, b)
		}
	}
}

// temizSatir ekrana basılan hata satırından adres ve uzun parçaları atar.
func temizSatir(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsPrint(r) {
			b.WriteRune(r)
		}
	}
	return regexp.MustCompile(`[a-z]+://[^ ]+`).ReplaceAllString(b.String(), "[adres]")
}

// yuru JSON ağacını gezer; her nesneyi, içinde bulunduğu dizinin anahtarıyla (ör. "applications") verir.
func yuru(v any, f func(anahtar string, m map[string]any)) {
	var gez func(anahtar string, v any)
	gez = func(anahtar string, v any) {
		switch x := v.(type) {
		case map[string]any:
			f(anahtar, x)
			for k, c := range x {
				gez(k, c)
			}
		case []any:
			for _, c := range x {
				gez(anahtar, c)
			}
		}
	}
	gez("", v)
}

func dizi(v any) []map[string]any {
	var l []map[string]any
	if a, ok := v.([]any); ok {
		for _, x := range a {
			if m, ok := x.(map[string]any); ok {
				l = append(l, m)
			}
		}
	}
	return l
}

func iliski(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		return true
	case []any:
		return len(x) > 0 && len(dizi(x)) == len(x)
	}
	return false
}

func bosDeger(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case bool:
		return !x
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}

// yilanAdi camelCase'i snake_case'e çevirir (Dokploy alanı → sağlayıcı özniteliği).
func yilanAdi(s string) string {
	var b strings.Builder
	for i, r := range s {
		if unicode.IsUpper(r) {
			if i > 0 {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func sirali(m map[string]int) []string {
	l := make([]string, 0, len(m))
	for k := range m {
		l = append(l, k)
	}
	slices.Sort(l)
	return l
}

func siraliHarita(m map[string]map[string]int) []string {
	l := make([]string, 0, len(m))
	for k := range m {
		l = append(l, k)
	}
	slices.Sort(l)
	return l
}
