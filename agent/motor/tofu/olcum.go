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
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/skylab-kulubu/skylab-infra/agent/kilit"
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
	// Haric, katalogdaki yönetilmeyen uygulamalara ek olarak atlanacak ad parçalarıdır.
	Haric  []string
	Cikti  io.Writer
	Gunluk func(format string, a ...any)
	// Rapor JSON raporunun yazılacağı dosya (0600; boşsa yazılmaz).
	Rapor string
}

// olcumOkumaUclari sağlayıcının okuma yollarının kullandığı Dokploy uçlarıdır (sabitlerdeki sürüm); ölçümde vekil yalnız
// bunlara GET geçirir.
var olcumOkumaUclari = []string{"application.one", "application.readTraefikConfig", "mounts.one", "postgres.one", "redis.one"}

var reKimlik = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// OlcumRaporu ölçümün sonucudur (değer yok).
type OlcumRaporu struct {
	Tamamlandi          bool           `json:"tamamlandi"`
	Planlanan           int            `json:"planlanan"`
	OrtakOlculemedi     map[string]int `json:"ortak_olculemedi"`
	DogrulanamayanSwarm map[string]int `json:"dogrulanamayan_swarm"`
	Zaman               string         `json:"zaman"`
	Uygulama            int            `json:"uygulama"`
	Haric               []string       `json:"haric"`
	Kaynaklar           map[string]int `json:"kaynaklar"`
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
	Okunamayan        []string `json:"okunamayan"`
	EksikYapilandirma []string `json:"eksik_yapilandirma"`
	Hatalar           []string `json:"hatalar"`
	// KarsiliksizAlan: Dokploy'da dolu olup sağlayıcının o kaynak türünde özniteliği olmayan alanlar (tür → alan → sayı).
	// Yapılandırma olmayan kimlik, tarih ve atama alanları (olcumYokSayilan) sayılmaz.
	KarsiliksizAlan map[string]map[string]int `json:"saglayicida_karsiligi_olmayan_alanlar"`
	DuzSir          map[string]int            `json:"duz_sir_satirlari"`
	// SirAdlari: OpenBao referansı olmayan, adı ya da biçimi sır gibi görünen satırların yeri ve değişken adı (değer yok).
	SirAdlari        []SirAdi          `json:"sir_adlari"`
	ReddedilenIstek  int64             `json:"reddedilen_istek"`
	KaynakUygulamasi map[string]string `json:"kaynak_uygulama"`
}

// SirAdi sır gibi görünen bir ortam satırıdır. Durum "ayar" ise değer bilinen bir ayar biçimindedir (yanlış alarm,
// DuzSir'de sayılmaz); "bak" ise düz sır olabilir. Değer rapora girmez.
type SirAdi struct {
	Yer   string `json:"yer"`
	Alan  string `json:"alan"`
	Ad    string `json:"ad"`
	Durum string `json:"durum"`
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

var kapsamDisiServisler = []string{"compose", "mariadb", "mongo", "mysql", "libsql"}

// Her iki projenin ortamı da "production" adını taşıyabilir. Önce projeyi, sonra varsayılan
// ortamının kimliğini seç. Servis adı ancak aynı proje ve ortam için doğrulandıktan sonra kullanılır.
var olcumProjeleri = map[string]string{"SKY LAB Production": "production", "SKY LAB Sandbox": "sandbox"}
var reUygulama = regexp.MustCompile(`^sky-lab-(production|sandbox)-([a-z0-9]+(?:-[a-z0-9]+)*)-[a-z0-9]{6}$`)

func haricMi(appName string, haric []string) bool {
	if m := reUygulama.FindStringSubmatch(appName); m != nil {
		switch m[2] {
		case "forms", "formsfrontend", "forms-backend", "forms-frontend", "inscribed", "arge", "skylab-site":
			return true
		}
		if (m[1] == "production" && m[2] == "main-frontend") || (m[1] == "sandbox" && m[2] == "skylabsite") {
			return true
		}
	}
	for _, h := range haric {
		if regexp.MustCompile(`(^|[-_.])` + regexp.QuoteMeta(h) + `([-_.]|$)`).MatchString(appName) {
			return true
		}
	}
	return false
}

// Kos ölçümü yapar. Eşzamanlı bir deneme, önceki işin dizinine ve raporuna dokunamaz.
func (o *Olcum) Kos(ctx context.Context) (OlcumRaporu, error) {
	var r OlcumRaporu
	if o.Calisma == "" {
		return r, errors.New("ölçüm dizini gerekli")
	}
	if err := os.MkdirAll(o.Calisma, 0o700); err != nil {
		return r, err
	}
	k, err := kilit.Dene(filepath.Clean(o.Calisma) + ".lock")
	if err != nil {
		return r, fmt.Errorf("ölçüm kilidi: %w", err)
	}
	defer k.Birak()
	r = yeniOlcumRaporu()
	err = o.olc(ctx, &r)
	return o.sonuclandir(ctx, r, err)
}

func (o *Olcum) sonuclandir(ctx context.Context, r OlcumRaporu, err error) (OlcumRaporu, error) {
	if err == nil {
		err = ctx.Err()
	}
	r.Tamamlandi = err == nil
	if yazim := o.yaz(r); yazim != nil {
		r.Tamamlandi = false
		return r, errors.Join(err, yazim)
	}
	return r, err
}

func yeniOlcumRaporu() OlcumRaporu {
	return OlcumRaporu{Zaman: time.Now().UTC().Format(time.RFC3339), Kaynaklar: map[string]int{}, KapsamDisi: map[string]int{},
		Farkli: map[string]map[string]int{}, Okunmayan: map[string]map[string]int{}, Eylemler: map[string]int{},
		OrtakOlculemedi: map[string]int{}, DogrulanamayanSwarm: map[string]int{},
		KarsiliksizAlan: map[string]map[string]int{}, DuzSir: map[string]int{}, KaynakUygulamasi: map[string]string{}}
}

func (o *Olcum) olc(ctx context.Context, r *OlcumRaporu) error {
	// Yarım kalmış işin ürettiği yapılandırma canlı değerler içerebilir.
	es, err := os.ReadDir(o.Calisma)
	if err != nil {
		return err
	}
	for _, e := range es {
		if e.IsDir() && strings.HasPrefix(e.Name(), "is-") {
			if err := os.RemoveAll(filepath.Join(o.Calisma, e.Name())); err != nil {
				return err
			}
		}
	}
	hedefler, err := o.hedefleriBul(ctx, r)
	if err != nil {
		return err
	}
	if len(hedefler) == 0 {
		return errors.New("içe aktarılacak kaynak bulunamadı")
	}
	return o.planla(ctx, r, hedefler)
}

type olcumServisi struct{ anahtar, id, proje, ortamID string }

func (o *Olcum) servisleriBul(ctx context.Context, projeler any, r *OlcumRaporu) ([]olcumServisi, error) {
	var servisler []olcumServisi
	projeAdlari, projeIDleri, ortamIDleri := map[string]bool{}, map[string]bool{}, map[string]bool{}
	gorulen := map[string]bool{}
	for _, p := range dizi(projeler) {
		ad, _ := p["name"].(string)
		proje, ok := olcumProjeleri[ad]
		if !ok {
			continue
		}
		pid, _ := p["projectId"].(string)
		if !reKimlik.MatchString(pid) || projeAdlari[ad] || projeIDleri[pid] {
			return nil, errors.New("ölçüm projesi tekil bir kimlikle eşleşmedi")
		}
		projeAdlari[ad], projeIDleri[pid] = true, true
		var ortam map[string]any
		for _, e := range dizi(p["environments"]) {
			if e["isDefault"] == true {
				if ortam != nil {
					return nil, errors.New("ölçüm projesinde birden çok varsayılan ortam var")
				}
				ortam = e
			}
		}
		eid, _ := ortam["environmentId"].(string)
		if !reKimlik.MatchString(eid) || ortamIDleri[eid] || (ortam["projectId"] != nil && ortam["projectId"] != pid) {
			return nil, errors.New("projenin varsayılan ortamı doğrulanamadı")
		}
		ortamIDleri[eid] = true
		for _, x := range []struct {
			duzey string
			kayit map[string]any
		}{{"proje", p}, {"ortam", o.ortamKaydi(ctx, ortam, eid, pid)}} {
			if _, ok := x.kayit["env"].(string); !ok {
				r.OrtakOlculemedi[x.duzey]++
				continue
			}
			o.duzSirSay(x.duzey+" "+proje, x.kayit, r)
		}
		for _, tur := range kapsamDisiServisler {
			if n := len(dizi(ortam[tur])); n > 0 {
				r.KapsamDisi[tur] += n
			}
		}
		for _, anahtar := range []string{"applications", "postgres", "redis"} {
			sv := olcumServisleri[anahtar]
			kayitlar, liste := ortam[anahtar].([]any)
			if !liste && ortam[anahtar] != nil {
				return nil, errors.New("ölçüm servis listesi beklenen biçimde değil")
			}
			for _, kayit := range kayitlar {
				m, _ := kayit.(map[string]any)
				id, _ := m[sv.kimlik].(string)
				if !reKimlik.MatchString(id) {
					r.Atlanan++
					continue
				}
				if gorulen[anahtar+":"+id] {
					return nil, errors.New("aynı servis kimliği listede birden çok kez var")
				}
				gorulen[anahtar+":"+id] = true
				servisler = append(servisler, olcumServisi{anahtar, id, proje, eid})
			}
		}
	}
	if len(projeAdlari) != len(olcumProjeleri) {
		return nil, errors.New("production ve sandbox projeleri birlikte bulunamadı")
	}
	return servisler, nil
}

// ortamKaydi ortamın ortak ortam metnini taşıyan kaydıdır. project.all ortamın yalnız adını ve kimliğini döndürür;
// metin environment.one'dadır. Okunamazsa ya da başka bir ortam dönerse eldeki kayıt kalır ("ölçülemedi" sayılır).
func (o *Olcum) ortamKaydi(ctx context.Context, ortam map[string]any, eid, pid string) map[string]any {
	if _, ok := ortam["env"].(string); ok {
		return ortam
	}
	var tam map[string]any
	if o.Okuyucu.Oku(ctx, "environment.one", url.Values{"environmentId": {eid}}, &tam) != nil ||
		tam["environmentId"] != eid || tam["projectId"] != pid {
		return ortam
	}
	return tam
}

func (o *Olcum) hedefleriBul(ctx context.Context, r *OlcumRaporu) ([]hedef, error) {
	var projeler any
	if err := o.Okuyucu.Oku(ctx, "project.all", nil, &projeler); err != nil {
		return nil, errors.New("Dokploy proje listesi okunamadı")
	}
	servisler, err := o.servisleriBul(ctx, projeler, r)
	if err != nil {
		return nil, err
	}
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
		var tam map[string]any
		if err := o.Okuyucu.Oku(ctx, tanim.uc, url.Values{tanim.kimlik: {sv.id}}, &tam); err != nil {
			r.Hatalar = append(r.Hatalar, tanim.uc+" okunamadı")
			r.Okunamayan = append(r.Okunamayan, tanim.tur+" (ayrıntı okunamadı)")
			continue
		}
		appName, _ := tam["appName"].(string)
		m := reUygulama.FindStringSubmatch(appName)
		if tam[tanim.kimlik] != sv.id || tam["environmentId"] != sv.ortamID || m == nil || m[1] != sv.proje {
			r.Atlanan++
			continue
		}
		if haricMi(appName, o.Haric) {
			if !slices.Contains(r.Haric, appName) {
				r.Haric = append(r.Haric, appName)
			}
			continue
		}
		o.duzSirSay(appName, tam, r)
		ekle(tanim.tur, sv.id, appName, tam)
		if sv.anahtar != "applications" {
			continue
		}
		r.Uygulama++
		for _, d := range dizi(tam["domains"]) {
			did, _ := d["domainId"].(string)
			if !reKimlik.MatchString(did) || (d["applicationId"] != nil && d["applicationId"] != sv.id) {
				r.Atlanan++
				continue
			}
			ekle("dokploy_domain", "application:"+sv.id+":"+did, appName, d)
		}
		for _, mt := range dizi(tam["mounts"]) {
			mid, _ := mt["mountId"].(string)
			if !reKimlik.MatchString(mid) || (mt["applicationId"] != nil && mt["applicationId"] != sv.id) {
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
	return hedefler, nil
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
// beş tur çalışır. Yalnız doğrulanmış içe aktarma planlarını sayar.
func (o *Olcum) planla(ctx context.Context, r *OlcumRaporu, hedefler []hedef) error {
	a, err := o.Kurucu.Kur(ctx)
	if err != nil {
		return fmt.Errorf("OpenTofu kurulamadı: %w", err)
	}
	calisma, err := calismaDizini(o.Calisma)
	if err != nil {
		return err
	}
	defer os.RemoveAll(calisma)
	kok := filepath.Join(calisma, "kok")
	state := filepath.Join(calisma, "state")
	for _, d := range []string{kok, state} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return err
		}
	}
	kilit, err := kilitDosyasi(a.Ayna)
	if err != nil {
		return err
	}
	if err := yazAtomik(filepath.Join(kok, ".terraform.lock.hcl"), []byte(kilit)); err != nil {
		return err
	}
	dv, err := dokployVekili(o.DokployAdresi, o.Dokploy, olcumOkumaUclari, nil, true, func(string, ...any) { o.gunluk("Dokploy ölçüm vekili isteği tamamlayamadı") })
	if err != nil {
		return err
	}
	defer func() { r.ReddedilenIstek = dv.Reddedilen(); dv.Kapat() }()
	parola, err := kosuAnahtari()
	if err != nil {
		return err
	}
	cli := filepath.Join(calisma, "tofu.tfrc")
	if err := yazAtomik(cli, []byte(arac.CLIAyari(a.Ayna, tamAdresler()))); err != nil {
		return err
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
			return err
		}
		if tur == 0 {
			s, err := kos("init", "-input=false", "-no-color", "-lockfile=readonly")
			if err != nil {
				return err
			}
			if s.Kod != 0 {
				o.gunluk("init çıkışı %d", s.Kod)
				return errors.New("tofu init düştü")
			}
		}
		s, err := kos("plan", "-input=false", "-no-color", "-generate-config-out="+uretilen, "-out="+plan)
		if err != nil {
			return err
		}
		if s.Kod == 0 {
			break
		}
		o.gunluk("ölçüm planı (tur %d) çıkış %d", tur, s.Kod)
		bloklar := hataBloklari(string(s.Hata))
		dusen := map[string]bool{}
		adressiz := false
		for _, b := range bloklar {
			if !slices.Contains(r.Hatalar, b.baslik) {
				r.Hatalar = append(r.Hatalar, b.baslik)
				o.gunluk("hata sınıfı: %s", b.baslik)
			}
			if b.adres == "" {
				adressiz = true
				continue
			}
			dusen[b.adres] = true
			// Okuma başarılı, ama OpenTofu'nun okunandan ürettiği yapılandırma sağlayıcının kurallarına uymuyor
			// (zorunlu gizli alan boş, izinli değer listesi dışında bir değer …): sağlayıcı kendi okuduğunu geri
			// yazamıyor demektir.
			if b.baslik == "Missing Configuration for Required Attribute" || b.baslik == "Invalid Attribute" || b.baslik == "Invalid Configuration" {
				dusen[b.adres+"#eksik"] = true
			}
		}
		if len(dusen) == 0 || tur == 4 {
			return errors.New("ölçüm planı alınamadı (hata sınıfları raporda)")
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
			return errors.New("ölçüm planı adres taşımayan bir hatayla düştü (hata sınıfları raporda)")
		}
		if len(yeni) == 0 {
			return errors.New("hiçbir kaynak planlanamadı")
		}
		kalan = yeni
	}
	g, err := kos("show", "-json", "-no-color", plan)
	if err != nil || g.Kod != 0 {
		return errors.New("tofu show düştü")
	}
	defer clear(g.Cikti)
	sm, err := kos("providers", "schema", "-json")
	if err != nil || sm.Kod != 0 {
		return errors.New("tofu providers schema düştü")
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
		return errors.New("sağlayıcı şeması okunamadı")
	}
	alanlar := map[string]map[string]any{}
	for _, s := range sema.Saglayicilar {
		for tur, k := range s.Kaynaklar {
			if len(k.Blok.Oznitelikler) > 0 {
				alanlar[tur] = k.Blok.Oznitelikler
			}
		}
	}
	// Her ölçülen türün şeması gerekir: eksik şema, karşılıksız alanları görünmez yapardı.
	for tur := range r.Kaynaklar {
		if len(alanlar[tur]) == 0 {
			return fmt.Errorf("%s şeması bulunamadı", tur)
		}
	}
	return olcumPlani(r, g.Cikti, hedefler, kalan, alanlar)
}

// Bütün beklenen adresleri doğrulamadan rapora bir tek başarılı plan bile ekleme.
func olcumPlani(r *OlcumRaporu, gosterim []byte, hedefler, kalan []hedef, alanlar map[string]map[string]any) error {
	var p struct {
		ResourceChanges []map[string]any `json:"resource_changes"`
		Errored         bool             `json:"errored"`
	}
	if err := sayiliCoz(gosterim, &p); err != nil || p.Errored || len(p.ResourceChanges) != len(kalan) {
		return errors.New("plan eksik ya da geçersiz")
	}
	beklenen := map[string]string{}
	for _, h := range kalan {
		beklenen[h.tur+"."+h.ad] = h.id
	}
	degisimler := map[string]map[string]any{}
	for _, rc := range p.ResourceChanges {
		adres, _ := rc["address"].(string)
		tur, _ := rc["type"].(string)
		ad, _ := rc["name"].(string)
		ch, _ := rc["change"].(map[string]any)
		aktarim, _ := ch["importing"].(map[string]any)
		id, _ := aktarim["id"].(string)
		if adres != tur+"."+ad || id == "" || id != beklenen[adres] || degisimler[adres] != nil {
			return errors.New("içe aktarma planı beklenen kaynakla eşleşmedi")
		}
		ham, _ := ch["actions"].([]any)
		eylemler := eylemListesi(ham)
		if len(ham) != len(eylemler) || !(len(eylemler) == 1 && slices.Contains([]string{"no-op", "update", "create", "delete"}, eylemler[0]) ||
			slices.Equal(eylemler, []string{"delete", "create"}) || slices.Equal(eylemler, []string{"create", "delete"})) {
			return errors.New("plan eylemi tanınmadı")
		}
		degisimler[adres] = ch
	}
	for _, h := range hedefler {
		ch := degisimler[h.tur+"."+h.ad]
		once, _ := ch["before"].(map[string]any)
		for k, v := range h.tam {
			swarm := strings.HasSuffix(k, "Swarm")
			if bosDeger(v) || (!swarm && iliski(v)) || slices.Contains(olcumYokSayilan[h.tur], k) {
				continue
			}
			sa := alanOzniteligi(k)
			x, varMi := once[sa]
			if _, var_ := alanlar[h.tur][sa]; !var_ {
				if r.KarsiliksizAlan[h.tur] == nil {
					r.KarsiliksizAlan[h.tur] = map[string]int{}
				}
				r.KarsiliksizAlan[h.tur][k]++
				continue
			}
			if swarm && !varMi {
				r.DogrulanamayanSwarm[k]++
				continue
			}
			if swarm && iliski(v) && !bosDeger(x) {
				// Sağlayıcı iç içe Swarm ayarını JSON metni olarak tutar: metin Dokploy'daki değerle anlamca aynıysa
				// doğrulanmıştır, değilse (ya da metin değilse) doğrulanamadı sayılır.
				if !ayniJSON(x, v) {
					r.DogrulanamayanSwarm[k]++
				}
				continue
			}
			if ch != nil && bosDeger(x) {
				if r.Okunmayan[h.tur] == nil {
					r.Okunmayan[h.tur] = map[string]int{}
				}
				r.Okunmayan[h.tur][sa]++
			}
		}
		if ch == nil {
			continue
		}
		r.Planlanan++
		e := strings.Join(eylemListesi(ch["actions"]), "+")
		r.Eylemler[h.tur+" "+e]++
		if e == "no-op" {
			r.SifirFark++
			continue
		}
		for _, alan := range degisenAlanlar(ch) {
			if r.Farkli[h.tur] == nil {
				r.Farkli[h.tur] = map[string]int{}
			}
			r.Farkli[h.tur][alan]++
		}
	}
	return nil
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
	reHataBaslangici = regexp.MustCompile(`(?m)^[│╷╵ ]*Error: (.*)$`)
	reWith           = regexp.MustCompile(`with (dokploy_[a-z_]+\.k[0-9]+)`)
)

// Hata başlığı ve ayrıntısı canlı değer taşıyabilir. Yalnız sabit sınıfı ve geçici kaynak adresini kullan.
func hataBloklari(hata string) []hataBlogu {
	konumlar := reHataBaslangici.FindAllStringSubmatchIndex(hata, -1)
	var l []hataBlogu
	for i, k := range konumlar {
		son := len(hata)
		if i+1 < len(konumlar) {
			son = konumlar[i+1][0]
		}
		b := hataBlogu{baslik: "Diğer plan hatası"}
		for _, sinif := range []string{"Missing Configuration for Required Attribute", "Invalid Attribute", "Invalid Configuration", "Cannot import non-existent remote object"} {
			if strings.HasPrefix(hata[k[2]:k[3]], sinif) {
				b.baslik = sinif
				break
			}
		}
		if m := reWith.FindStringSubmatch(hata[k[0]:son]); m != nil {
			b.adres = m[1]
		}
		l = append(l, b)
	}
	return l
}

var (
	reSirAdi = regexp.MustCompile(`(?i)(PASSWORD|PASSWD|PASS$|_PASS_|SECRET|TOKEN|API_?KEY|PRIVATE_?KEY|CREDENTIAL)`)
	// Kullanıcı adı boş olabilir (redis://:parola@…), parolada "/" bulunabilir.
	reKimlikliURL = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^/\s:@]*:[^\s@]+@`)
	// reDegiskenAdi: çok satırlı bir değerin "=" içeren parçası ad sanılıp basılmasın.
	reDegiskenAdi = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	reKipAdi      = regexp.MustCompile(`_(MODE|ENABLED|DISABLED|REQUIRED)$`)
	reKipDegeri   = regexp.MustCompile(`(?i)^(true|false|on|off|yes|no|0|1|log|enforce)$`)
	reDosyaAdi    = regexp.MustCompile(`_FILE$`)
	// Yalnız bilinen kökler: base64 bir değer de "/" ile başlayabilir.
	reDosyaYolu = regexp.MustCompile(`^/(run|etc)/[A-Za-z0-9._/-]+$`)
	// Yalnız token ucu, yolu da "/token" ile biter: başka adreslerin yolu sır taşıyabilir (ör. web kancası).
	reAdresAdi = regexp.MustCompile(`(^|_)TOKEN_(URL|URI|ENDPOINT)$`)
	reDuzAdres = regexp.MustCompile(`^https?://[^\s@?#]+/token$`)
)

// sirDegil, adı sır gibi görünen bir satırın bilinen bir ayar olup olmadığını söyler. İkisi birden aranır: adın eki ve
// değerin o eke uyan biçimi. Yalnız ada ya da yalnız değere bakmak gerçek bir sırrı gözden kaçırabilirdi.
func sirDegil(ad, deger string) bool {
	return reKipAdi.MatchString(ad) && reKipDegeri.MatchString(deger) ||
		reDosyaAdi.MatchString(ad) && reDosyaYolu.MatchString(deger) ||
		reAdresAdi.MatchString(ad) && reDuzAdres.MatchString(deger)
}

// duzSirSay ortam metinlerindeki düz sırları sayar (değer basılmaz): adı PASSWORD/SECRET/TOKEN/API_KEY gibi olup
// değeri OpenBao referansı (${{vault.…}}) olmayan satırlar ve kullanıcı adı/parola taşıyan adresler.
// Bilinen ayarlar (sirDegil) sayılmaz. Hepsinin yalnız adı SirAdlari'na girer.
func (o *Olcum) duzSirSay(uygulama string, tam map[string]any, r *OlcumRaporu) {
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
			ad = strings.TrimSpace(ad)
			kimlikli := reKimlikliURL.MatchString(deger)
			if !kimlikli && !reSirAdi.MatchString(ad) {
				continue
			}
			durum := "bak"
			if !kimlikli && sirDegil(ad, deger) {
				durum = "ayar"
			} else {
				r.DuzSir[uygulama+" "+alan]++
			}
			if !reDegiskenAdi.MatchString(ad) {
				ad = "(ad basılmadı)"
			}
			r.SirAdlari = append(r.SirAdlari, SirAdi{Yer: uygulama, Alan: alan, Ad: ad, Durum: durum})
		}
	}
}

func (o *Olcum) yaz(r OlcumRaporu) error {
	var b strings.Builder
	w := &b
	toplam := 0
	for _, n := range r.Kaynaklar {
		toplam += n
	}
	if !r.Tamamlandi {
		fmt.Fprintln(w, "ÖLÇÜM TAMAMLANAMADI")
	}
	fmt.Fprintf(w, "ÖLÇÜM (salt okur): %d uygulama, %d kaynak bulundu, %d kaynak için içe aktarma planlandı, %d servis dışarıda bırakıldı\n", r.Uygulama, toplam, r.Planlanan, len(r.Haric))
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
		fmt.Fprintf(w, "HATA %s\n", x)
	}
	for _, t := range siraliHarita(r.KarsiliksizAlan) {
		for _, a := range sirali(r.KarsiliksizAlan[t]) {
			fmt.Fprintf(w, "SAĞLAYICIDA YOK %s.%s: %d kaynakta dolu\n", t, a, r.KarsiliksizAlan[t][a])
		}
	}
	for _, a := range sirali(r.DogrulanamayanSwarm) {
		fmt.Fprintf(w, "DOĞRULANAMADI %s: %d kaynak\n", a, r.DogrulanamayanSwarm[a])
	}
	for _, a := range sirali(r.OrtakOlculemedi) {
		fmt.Fprintf(w, "ÖLÇÜLEMEDİ: %d %s kaydında ortak ortam metni yok\n", r.OrtakOlculemedi[a], a)
	}
	duz := 0
	for _, a := range sirali(r.DuzSir) {
		duz += r.DuzSir[a]
		fmt.Fprintf(w, "DÜZ SIR %s: %d satır\n", a, r.DuzSir[a])
	}
	for _, x := range r.SirAdlari {
		fmt.Fprintf(w, "SIR GİBİ AD %s %s: %s (%s)\n", x.Yer, x.Alan, x.Ad, x.Durum)
	}
	fmt.Fprintf(w, "DÜZ SIR TOPLAM: %d satır (değer basılmadı)\n", duz)
	fmt.Fprintf(w, "VEKİL REDDETTİ: %d istek (planda yazma ya da izinsiz okuma)\n", r.ReddedilenIstek)
	for _, h := range r.Haric {
		fmt.Fprintf(w, "DIŞARIDA %s\n", h)
	}
	if o.Rapor != "" {
		veri, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return errors.New("ölçüm raporu oluşturulamadı")
		}
		if err := os.MkdirAll(filepath.Dir(o.Rapor), 0o700); err != nil {
			return fmt.Errorf("ölçüm raporu dizini oluşturulamadı: %w", err)
		}
		if err := yazAtomik(o.Rapor, veri); err != nil {
			return fmt.Errorf("ölçüm raporu yazılamadı, önceki raporu kullanmayın: %w", err)
		}
	}
	if o.Cikti != nil {
		_, err := io.WriteString(o.Cikti, b.String())
		return err
	}
	return nil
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

// olcumAlanKarsiliklari, sağlayıcı özniteliğinin adı Dokploy alanının snake_case biçimi olmayan alanlardır. Dokploy'un
// "dockerfile" alanı Dockerfile'ın yoludur; sağlayıcı onu dockerfile_path'e okur ("dockerfile" özniteliği Dokploy'da
// karşılığı olmayan, kullanılmayan bir alandır).
var olcumAlanKarsiliklari = map[string]string{
	"dockerfile":                 "dockerfile_path",
	"isPreviewDeploymentsActive": "preview_deployments_enabled",
	"customGitSSHKeyId":          "custom_git_ssh_key_id",
}

// olcumYokSayilan, sağlayıcıda karşılığı aranmayan Dokploy alanlarıdır: yalnız yapılandırma olmayan kimlikler,
// tarihler ve panel içi atama. Bir ayar buraya eklenmez; sağlayıcıda yoksa "karşılıksız" sayılmalı ki ölçüm eksik bir sağlayıcıyı yeterli
// göstermesin. Uygulamanın createdAt alanı listede yok: sağlayıcının çatalında özniteliği var.
// assignedTo kaydın panelde hangi üyeye atandığıdır (Dokploy 0.31.12): güncelleme uçları kabul etmez, yalnız kayıt
// oluşturulurken ve "Users" ekranından (project.reassign) yazılır; dağıtım ve yetki denetimi okumaz.
var olcumYokSayilan = map[string][]string{
	"dokploy_application": {"applicationId", "assignedTo"},
	// uniqueConfigKey Traefik yapılandırmasındaki sıra numarasıdır, Dokploy üretir.
	"dokploy_domain": {"domainId", "createdAt", "uniqueConfigKey"},
	// applicationId service_id'ye okunur (ölçülen bağlamaların hepsi uygulamalarındır).
	"dokploy_mount":    {"mountId", "applicationId"},
	"dokploy_postgres": {"postgresId", "createdAt", "assignedTo"},
	"dokploy_redis":    {"redisId", "createdAt", "assignedTo"},
}

// alanOzniteligi bir Dokploy alanının sağlayıcıdaki özniteliğinin adıdır.
func alanOzniteligi(alan string) string {
	if a, ok := olcumAlanKarsiliklari[alan]; ok {
		return a
	}
	return yilanAdi(alan)
}

// ayniJSON, state'teki JSON metninin (sağlayıcının Swarm ayarı) Dokploy'daki iç içe değerle anlamca aynı olup
// olmadığını söyler: ikisi de JSON'a çevrilip yeniden çözülür (sayılar aynı türe iner), sonra karşılaştırılır.
func ayniJSON(metin, deger any) bool {
	s, ok := metin.(string)
	if !ok {
		return false
	}
	var a, b any
	if json.Unmarshal([]byte(s), &a) != nil {
		return false
	}
	ham, err := json.Marshal(deger)
	if err != nil || json.Unmarshal(ham, &b) != nil {
		return false
	}
	return reflect.DeepEqual(a, b)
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
