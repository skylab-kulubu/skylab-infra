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
	// Haric appName'inde bu parçalardan biri geçen uygulamalar yönetilmez (yalnız sayılır).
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
	Zaman            string                    `json:"zaman"`
	Uygulama         int                       `json:"uygulama"`
	Haric            []string                  `json:"haric_uygulamalar"`
	Kaynaklar        map[string]int            `json:"kaynaklar"`
	SifirFark        int                       `json:"sifir_fark"`
	Farkli           map[string]map[string]int `json:"farkli_oznitelikler"`
	Eylemler         map[string]int            `json:"eylemler"`
	Okunamayan       []string                  `json:"okunamayan"`
	Hatalar          []string                  `json:"hatalar"`
	KarsiliksizAlan  map[string]int            `json:"saglayicida_karsiligi_olmayan_alanlar"`
	DuzSir           map[string]int            `json:"duz_sir_satirlari"`
	ReddedilenIstek  int64                     `json:"reddedilen_istek"`
	KaynakUygulamasi map[string]string         `json:"kaynak_uygulama"`
}

type hedef struct {
	tur, ad, id, uygulama string
}

// Kos ölçümü yapar ve raporu basar.
func (o *Olcum) Kos(ctx context.Context) (OlcumRaporu, error) {
	r := OlcumRaporu{Zaman: time.Now().UTC().Format(time.RFC3339), Kaynaklar: map[string]int{}, Farkli: map[string]map[string]int{},
		Eylemler: map[string]int{}, KarsiliksizAlan: map[string]int{}, DuzSir: map[string]int{}, KaynakUygulamasi: map[string]string{}}
	var projeler any
	if err := o.Okuyucu.Oku(ctx, "project.all", nil, &projeler); err != nil {
		return r, fmt.Errorf("Dokploy proje listesi: %w", err)
	}
	var hedefler []hedef
	uygulamaJSON := map[string]map[string]any{}
	sayac := map[string]int{}
	ekle := func(tur, id, uygulama string) {
		if !reKimlik.MatchString(id) {
			return
		}
		sayac[tur]++
		h := hedef{tur: tur, ad: fmt.Sprintf("k%d", sayac[tur]), id: id, uygulama: uygulama}
		hedefler = append(hedefler, h)
		r.KaynakUygulamasi[tur+"."+h.ad] = uygulama
	}
	yuru(projeler, func(anahtar string, m map[string]any) {
		appName, _ := m["appName"].(string)
		if appName == "" {
			return
		}
		for _, h := range o.Haric {
			if strings.Contains(appName, h) {
				if !slices.Contains(r.Haric, appName) {
					r.Haric = append(r.Haric, appName)
				}
				return
			}
		}
		switch {
		case anahtar == "applications" && m["applicationId"] != nil:
			id, _ := m["applicationId"].(string)
			if _, var_ := uygulamaJSON[id]; var_ || !reKimlik.MatchString(id) {
				return
			}
			var tam map[string]any
			if err := o.Okuyucu.Oku(ctx, "application.one", url.Values{"applicationId": {id}}, &tam); err != nil {
				r.Hatalar = append(r.Hatalar, appName+": application.one okunamadı")
				return
			}
			uygulamaJSON[id] = tam
			r.Uygulama++
			ekle("dokploy_application", id, appName)
			for _, d := range dizi(tam["domains"]) {
				if did, _ := d["domainId"].(string); reKimlik.MatchString(did) {
					ekle("dokploy_domain", "application:"+id+":"+did, appName)
				}
			}
			for _, mt := range dizi(tam["mounts"]) {
				if mid, _ := mt["mountId"].(string); mid != "" {
					ekle("dokploy_mount", mid, appName)
				}
			}
			o.duzSirSay(appName, tam, r.DuzSir)
		case anahtar == "postgres" && m["postgresId"] != nil:
			id, _ := m["postgresId"].(string)
			ekle("dokploy_postgres", id, appName)
		case anahtar == "redis" && m["redisId"] != nil:
			id, _ := m["redisId"].(string)
			ekle("dokploy_redis", id, appName)
		}
	})
	slices.Sort(r.Haric)
	for _, h := range hedefler {
		r.Kaynaklar[h.tur]++
	}
	if len(hedefler) == 0 {
		return r, errors.New("içe aktarılacak kaynak bulunamadı")
	}
	sema, err := o.planla(ctx, &r, hedefler)
	if err != nil {
		return r, err
	}
	// Dokploy alanlarından sağlayıcıda karşılığı olmayanlar (değeri dolu olanlar).
	for _, tam := range uygulamaJSON {
		for k, v := range tam {
			// Yalnız düz alanlar: iç nesne ve nesne dizileri ilişkilerdir (alan adları, bağlar, proje), ayrı kaynaklar.
			if bosDeger(v) || slices.Contains(sema, yilanAdi(k)) || iliski(v) {
				continue
			}
			r.KarsiliksizAlan[k]++
		}
	}
	o.yaz(r)
	return r, nil
}

// planla geçici kökte içe aktarmayı planlar; okunamayan kaynakları çıkarıp en çok beş kez yeniden dener. Sağlayıcının
// dokploy_application şemasındaki öznitelik adlarını döner.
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
	var gosterim []byte
	for tur := 0; ; tur++ {
		_ = os.Remove(uretilen)
		if err := yazAtomik(filepath.Join(kok, "ana.tf"), []byte(olcumYapilandirmasi(kalan))); err != nil {
			return nil, err
		}
		if tur == 0 {
			s, err := kos("init", "-input=false", "-no-color", "-lockfile=readonly")
			if err != nil || s.Kod != 0 {
				o.gunluk("init: %s", kisalt(s.Hata))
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
		dusen := dusenKaynaklar(string(s.Hata))
		o.gunluk("ölçüm planı (tur %d) çıkış %d: %s", tur, s.Kod, kisalt(s.Hata))
		r.Hatalar = append(r.Hatalar, hataOzetleri(string(s.Hata))...)
		if len(dusen) == 0 || tur == 4 {
			return nil, errors.New("ölçüm planı düştü (ayrıntı tam günlükte)")
		}
		var yeni []hedef
		for _, h := range kalan {
			if slices.Contains(dusen, h.tur+"."+h.ad) {
				r.Okunamayan = append(r.Okunamayan, h.tur+" "+h.uygulama)
				continue
			}
			yeni = append(yeni, h)
		}
		if len(yeni) == len(kalan) || len(yeni) == 0 {
			return nil, errors.New("ölçüm planı düştü (ayrıntı tam günlükte)")
		}
		kalan = yeni
	}
	g, err := kos("show", "-json", "-no-color", plan)
	if err != nil || g.Kod != 0 {
		return nil, errors.New("tofu show düştü")
	}
	gosterim = g.Cikti
	var p struct {
		ResourceChanges []map[string]any `json:"resource_changes"`
	}
	if err := sayiliCoz(gosterim, &p); err != nil {
		return nil, err
	}
	clear(gosterim)
	for _, rc := range p.ResourceChanges {
		tur, _ := rc["type"].(string)
		ad, _ := rc["name"].(string)
		ch, _ := rc["change"].(map[string]any)
		e := strings.Join(eylemListesi(ch["actions"]), "+")
		r.Eylemler[tur+" "+e]++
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
		_ = ad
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

var reDusen = regexp.MustCompile(`with (dokploy_[a-z_]+\.k[0-9]+)`)

// dusenKaynaklar OpenTofu'nun hata çıktısındaki "with <adres>" satırlarından düşen kaynakları bulur.
func dusenKaynaklar(hata string) []string {
	var l []string
	for _, m := range reDusen.FindAllStringSubmatch(hata, -1) {
		if !slices.Contains(l, m[1]) {
			l = append(l, m[1])
		}
	}
	return l
}

var reHataBasligi = regexp.MustCompile(`(?m)^Error: (.{1,160})$`)

// hataOzetleri hata başlıklarıdır (değer taşımayan kısa özetler; sınırlı).
func hataOzetleri(hata string) []string {
	var l []string
	for _, m := range reHataBasligi.FindAllStringSubmatch(hata, 20) {
		if !slices.Contains(l, m[1]) {
			l = append(l, m[1])
		}
	}
	return l
}

var reSirAdi = regexp.MustCompile(`(?i)(PASSWORD|SECRET|TOKEN)`)

// duzSirSay ortam metnindeki, değeri OpenBao referansı (${{…}}) olmayan PASSWORD/SECRET/TOKEN satırlarını sayar.
func (o *Olcum) duzSirSay(uygulama string, tam map[string]any, sayim map[string]int) {
	for _, alan := range []string{"env", "buildArgs", "buildSecrets"} {
		metin, _ := tam[alan].(string)
		for _, satir := range strings.Split(metin, "\n") {
			satir = strings.TrimSpace(satir)
			if satir == "" || strings.HasPrefix(satir, "#") {
				continue
			}
			ad, deger, ok := strings.Cut(satir, "=")
			deger = strings.Trim(strings.TrimSpace(deger), `"'`)
			if !ok || !reSirAdi.MatchString(ad) || deger == "" || strings.Contains(deger, "${{") {
				continue
			}
			sayim[uygulama+" "+alan]++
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
	fmt.Fprintf(w, "SIFIR FARK: %d kaynak\n", r.SifirFark)
	for _, e := range sirali(r.Eylemler) {
		fmt.Fprintf(w, "  eylem %s: %d\n", e, r.Eylemler[e])
	}
	for _, t := range siraliHarita(r.Farkli) {
		for _, a := range sirali(r.Farkli[t]) {
			fmt.Fprintf(w, "FARK %s.%s: %d kaynakta\n", t, a, r.Farkli[t][a])
		}
	}
	for _, x := range r.Okunamayan {
		fmt.Fprintf(w, "OKUNAMADI %s\n", x)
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
