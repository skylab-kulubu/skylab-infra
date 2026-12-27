package kaynak

import (
	"cmp"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/kayit"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
	"github.com/skylab-kulubu/skylab-infra/toplu/hazirlik"
	"github.com/skylab-kulubu/skylab-infra/toplu/imaj"
	"github.com/skylab-kulubu/skylab-infra/toplu/kapi"
)

const (
	gocRaporuAdi = "goc-denetimi"
	enCokRapor   = 1 << 20
	// enCokYayin: veritabanının yerini bulmak için production dalında geriye bakılan en çok yayın.
	enCokYayin = 20
	// enCokKayitSayfasi: bir yayının dağıtım kaydını ararken okunan en çok sayfa (sayfada 100 kayıt).
	enCokKayitSayfasi = 10

	denetimYenile = "Kaynağın Migrations koşusu yeniden çalıştırılır (GitHub buna ilk koşudan sonra 30 gün izin verir) ya da main'in daha yeni bir commit'i seçilir."
)

var (
	reIleri     = regexp.MustCompile(`^([0-9]{14})_[a-z0-9_]+\.up\.sql$`)
	reGeri      = regexp.MustCompile(`^[0-9]{14}_[a-z0-9_]+\.down\.sql$`)
	reDogrulama = regexp.MustCompile(`^([0-9]{14})\.verify\.sql$`)
	// Bu hattın production commit'lerinin izi. Hattın dışında yapılan yayınlarda koşu numarası yoktur.
	reTopluIzi = regexp.MustCompile(`\(toplu ([1-9][0-9]{0,18})\) \(#[0-9]+\)$`)
	reKaynak   = regexp.MustCompile(`(?m)^Kaynak ([0-9a-f]{40})\b`)
)

// gocAgaci bir ağacın göç dosyalarıdır. Anahtar göçün sürümüdür.
type gocAgaci struct {
	ileri, dogrulama map[string]agacKaydi
	belge            string // Yeni şemayla açılmayı anlatan dosyanın git nesnesi, yoksa boş.
}

func (o *okuma) gocAgaci(ctx context.Context, sha string) (gocAgaci, error) {
	a := gocAgaci{ileri: map[string]agacKaydi{}, dogrulama: map[string]agacKaydi{}}
	l, err := o.agac(ctx, sha)
	if err != nil {
		return a, err
	}
	for _, x := range l {
		if x.Tur != "blob" {
			continue
		}
		if x.Yol == o.urun.Goc.Belge {
			a.belge = x.SHA
		}
		ad, icinde := strings.CutPrefix(x.Yol, o.urun.Goc.Dizin)
		if !icinde || !strings.HasSuffix(ad, ".sql") || reGeri.MatchString(ad) {
			continue
		}
		hedef, m := a.ileri, reIleri.FindStringSubmatch(ad)
		if m == nil {
			hedef, m = a.dogrulama, reDogrulama.FindStringSubmatch(ad)
		}
		if m == nil {
			return a, kapi.Acik("Göç dizininde adı kurala uymayan bir .sql dosyası var. Adı düzeltilir ya da dosya dizinden çıkarılır.", nil)
		}
		if _, var_ := hedef[m[1]]; var_ {
			return a, kapi.Acik("Göç "+m[1]+" iki dosyada. Birine yeni bir sürüm numarası verilir.", nil)
		}
		hedef[m[1]] = x
	}
	if len(a.ileri) == 0 {
		return a, errors.New("göçlü ürünün ağacında göç yok")
	}
	return a, nil
}

func (a gocAgaci) surumler() []string { return slices.Sorted(maps.Keys(a.ileri)) }

func (a gocAgaci) son() string { return slices.Max(a.surumler()) }

// disinda b'de olup a'da olmayan göçlerdir, sürüm sırasıyla.
func (a gocAgaci) disinda(b gocAgaci) []string {
	return slices.DeleteFunc(b.surumler(), func(s string) bool { _, var_ := a.ileri[s]; return var_ })
}

// ayni iki ağaçta da olan göç dosyalarının değişmediğini denetler.
func (a gocAgaci) ayni(b gocAgaci) error {
	for s, x := range b.ileri {
		if y, var_ := a.ileri[s]; var_ && x != y {
			return kapi.Acik("Göç "+s+" production'a çıktıktan sonra değişmiş. Dosya eski haline getirilir, değişiklik yeni bir göçle yapılır.", nil)
		}
	}
	return nil
}

// gocler yayının göçlerini iki ağacın farkından çıkarır, PR listesinden değil. Göçün denetimini ve doğrulama sorgusunu
// ortak göç denetiminin raporu taşır: burada okunan dosyalar rapordakilerle aynı özette olmalı.
func (o *okuma) gocler(ctx context.Context, g akis.Girdi, main, prod, kaynak hazirlik.Commit, kosu int64) (*plan.Gocler, []akis.Goc, error) {
	yayinda, err := o.gocAgaci(ctx, prod.Agac)
	if err != nil {
		return nil, nil, err
	}
	aday, err := o.gocAgaci(ctx, kaynak.Agac)
	if err != nil {
		return nil, nil, err
	}
	if err := aday.ayni(yayinda); err != nil {
		return nil, nil, err
	}
	yeni, eksik := yayinda.disinda(aday), aday.disinda(yayinda)
	switch {
	case g.GeriAl && len(yeni) > 0:
		return nil, nil, kapi.Acik("Seçilen kaynakta production'da olmayan göç var, geri alma yeni göç uygulamaz. Daha eski bir kaynak seçilir.", nil)
	case !g.GeriAl && len(eksik) > 0:
		return nil, nil, kapi.Acik("Production'daki göç "+eksik[0]+" kaynakta yok. Dosya silindiyse main'e geri konur. Eski bir kaynağa dönülecekse geri_al işaretlenir.", nil)
	case len(yeni) > 0 && yeni[0] < yayinda.son():
		return nil, nil, kapi.Acik("Göç "+yeni[0]+" production'daki son göçten eski numaralı, göç aracı onu atlar. Dosyaya yeni bir sürüm numarası verilir.", nil)
	}

	var raporlar []raporKaynagi
	if !g.GeriAl {
		r, err := o.gocRaporu(ctx, kaynak.SHA, kosu)
		if err != nil {
			return nil, nil, err
		}
		raporlar = append(raporlar, raporKaynagi{rapor: r})
	}
	yayinlar, dogrulanan, err := o.sonYayinlar(ctx, prod, yayinda)
	if err != nil {
		return nil, nil, err
	}
	for _, y := range yayinlar {
		if err := yayinda.ayni(y.agac); err != nil {
			return nil, nil, err
		}
		raporlar = append(raporlar, raporKaynagi{sha: y.kaynak})
	}

	p := &plan.Gocler{ProductionSon: yayinda.son()}
	var liste []akis.Goc
	ekle := func(s string, a gocAgaci) (akis.Goc, error) {
		x, err := o.goc(ctx, s, a, raporlar)
		if err != nil {
			return x, gocte("Göç "+s, err)
		}
		_, kaynakta := aday.ileri[s]
		x.KaynaktaYok = !kaynakta
		liste = append(liste, x)
		return x, nil
	}
	for _, s := range yeni {
		x, err := ekle(s, aday)
		if err != nil {
			return nil, nil, err
		}
		p.Yeni = append(p.Yeni, x.Goc)
	}
	// Son doğrulanmış yayından beri dala giren göçleri veritabanı almış da almamış da olabilir. Taban dalın son göçünü
	// aşamaz: dal geri alınmışsa veritabanı daha yenidir ama kaynak kaldığı yeri dalın göçlerinde arar.
	taban := min(yayinlar[dogrulanan].agac.son(), p.ProductionSon)
	arada := map[string]gocAgaci{}
	for _, y := range yayinlar {
		for _, s := range y.agac.surumler() {
			if s > taban && !slices.Contains(yeni, s) {
				arada[s] = y.agac
			}
		}
	}
	for _, s := range slices.Sorted(maps.Keys(arada)) {
		x, err := ekle(s, arada[s])
		if err != nil {
			return nil, nil, err
		}
		if p.Arada, p.Taban = append(p.Arada, x.Goc), taban; x.KaynaktaYok {
			eksik = append(eksik, s)
		}
	}
	slices.SortFunc(liste, func(a, b akis.Goc) int { return cmp.Compare(a.Surum, b.Surum) })

	// Yarım kalmış yayın varsa sunucuda dalın ucu değil, ondan önceki yayınlardan biri çalışıyor olabilir.
	p.OncekiAcilir = true
	for _, belge := range slices.Compact(belgeler(yayinlar[:dogrulanan+1])) {
		acilir, err := o.yeniSemaylaAcilir(ctx, belge)
		if err != nil {
			return nil, nil, err
		}
		p.OncekiAcilir = p.OncekiAcilir && acilir
	}
	if p.Var() && !p.OncekiAcilir {
		return nil, nil, kapi.Acik("Production'daki imajın kendisinden yeni şemayla açıldığı doğrulanamadı: ürünün göç belgesi bunu söylemiyor. "+
			"Belge bu göçü taşımayan bir yayınla production'a çıkarılır ya da ürün tablosundaki cümle belgeye uydurulur.", nil)
	}
	if len(eksik) > 0 { // Veritabanında kaynağın tanımadığı göçler var ya da olabilir.
		if acilir, err := o.yeniSemaylaAcilir(ctx, aday.belge); err != nil || !acilir {
			return nil, nil, kapi.Acik("Veritabanında kaynağın tanımadığı göçler olabilir ve kaynağın kendisinden yeni şemayla açıldığı doğrulanamadı. Daha yeni bir kaynak seçilir.", err)
		}
	}
	if p.Yasak, err = o.yasakGocler(ctx, g.YasakGoc, main, slices.Concat(aday.surumler(), yayinda.surumler(), slices.Collect(maps.Keys(arada)))); err != nil {
		return nil, nil, err
	}
	return p, liste, nil
}

// goc tek bir göçün iki dosyasını okur ve raporla karşılaştırır.
func (o *okuma) goc(ctx context.Context, s string, a gocAgaci, raporlar []raporKaynagi) (akis.Goc, error) {
	r, err := o.raporda(ctx, s, raporlar)
	if err != nil {
		return akis.Goc{}, err
	}
	x := akis.Goc{Dosya: strings.TrimPrefix(a.ileri[s].Yol, o.urun.Goc.Dizin), LintDisi: r.Lint.Sonuc == "oncesi"}
	b, err := o.dosya(ctx, a.ileri[s].SHA)
	if err != nil {
		return x, err
	}
	x.Goc = plan.Goc{Surum: s, SHA256: fmt.Sprintf("%x", sha256.Sum256(b)), Kilit: r.Kilit, Agir: x.LintDisi || len(r.Lint.Istisnalar) > 0}
	switch {
	case r.Dosya != a.ileri[s].Yol || r.SHA256 != x.SHA256:
		return x, kapi.Acik("dosya göç denetiminin gördüğü dosya değil. "+denetimYenile, nil)
	case r.KilitHatasi != nil || r.Lint.Sonuc != "gecti" && !x.LintDisi:
		return x, kapi.Acik("göç denetiminden geçmemiş. Migrations koşusunun özetindeki hata düzeltilir.", nil)
	}
	for _, i := range r.Lint.Istisnalar {
		x.Istisnalar = append(x.Istisnalar, fmt.Sprintf("%s: %s", strings.Join(i.Kurallar, ", "), i.Gerekce))
	}
	x.Dogrulama, err = o.dogrulama(ctx, a.dogrulama[s], r)
	return x, err
}

// dogrulama doğrulama sorgusunun metnidir. Sorgu production'ın veritabanında koşar: ortak göç denetimi onu salt okur
// bulmuş olmalı ve okunan metin denetlenen metin olmalı.
func (o *okuma) dogrulama(ctx context.Context, x agacKaydi, r raporGocu) (string, error) {
	if x.SHA == "" || r.Dogrulama == nil {
		return "", kapi.Acik("doğrulama dosyası (<sürüm>.verify.sql) yok. Dosya bir PR ile eklenir, sonra yeni kaynak seçilir.", nil)
	}
	b, err := o.dosya(ctx, x.SHA)
	if err != nil {
		return "", err
	}
	if r.Dogrulama.Sonuc != "gecti" || r.Dogrulama.Dosya != x.Yol || r.Dogrulama.SHA256 != fmt.Sprintf("%x", sha256.Sum256(b)) {
		return "", kapi.Acik("doğrulama dosyası göç denetiminden geçen dosya değil. Migrations koşusunun özetindeki hata düzeltilir.", nil)
	}
	if err := plan.DogrulamaDenetle(string(b)); err != nil {
		return "", kapi.Acik("doğrulama dosyası ajanın kabul ettiği biçimde değil. Kuralları agent/README.md anlatır.", err)
	}
	return string(b), nil
}

func (o *okuma) yasakGocler(ctx context.Context, yasak []string, main hazirlik.Commit, yayinin []string) ([]plan.YasakGoc, error) {
	if len(yasak) == 0 {
		return nil, nil
	}
	a, err := o.gocAgaci(ctx, main.Agac)
	if err != nil {
		return nil, err
	}
	raporlar := []raporKaynagi{{sha: main.SHA}}
	var l []plan.YasakGoc
	for _, s := range yasak {
		if slices.Contains(yayinin, s) {
			return nil, kapi.Acik("Yasak göç "+s+" seçilen kaynakta ya da production'da. Onu taşımayan daha eski bir kaynak seçilir.", nil)
		}
		r, err := o.raporda(ctx, s, raporlar)
		if err != nil {
			return nil, gocte("Yasak göç "+s, err)
		}
		m, err := o.dogrulama(ctx, a.dogrulama[s], r)
		if err != nil {
			return nil, gocte("Yasak göç "+s, err)
		}
		l = append(l, plan.YasakGoc{Surum: s, Dogrulama: m})
	}
	return l, nil
}

func belgeler(l []yayin) []string {
	var b []string
	for _, y := range l {
		b = append(b, y.agac.belge)
	}
	return b
}

func (o *okuma) yeniSemaylaAcilir(ctx context.Context, belge string) (bool, error) {
	if belge == "" {
		return false, nil
	}
	b, err := o.dosya(ctx, belge)
	return strings.Contains(tekBosluk(string(b)), tekBosluk(o.urun.Goc.Cumle)), err
}

// tekBosluk satır kırılmasını ve girintiyi tek boşluğa indirir. Belge yeniden sarılınca cümle aynı kalır.
func tekBosluk(s string) string { return strings.Join(strings.Fields(s), " ") }

// gocte açık nedenin başına göçü yazar.
func gocte(goc string, err error) error {
	if neden := kapi.AcikNeden(err); neden != "" {
		return kapi.Acik(goc+": "+neden, err)
	}
	return err
}

// dosya bir git nesnesinin baytlarını okur ve adının içeriğe ait olduğunu denetler.
func (o *okuma) dosya(ctx context.Context, sha string) ([]byte, error) {
	var b struct {
		SHA     string `json:"sha"`
		Kodlama string `json:"encoding"`
		Icerik  string `json:"content"`
	}
	if err := o.al(ctx, "/git/blobs/"+sha, &b); err != nil {
		return nil, fmt.Errorf("dosya okunamadı: %w", err)
	}
	ham, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(b.Icerik, "\n", ""))
	ozet := sha1.New() // Git'in nesne adı.
	fmt.Fprintf(ozet, "blob %d\x00", len(ham))
	ozet.Write(ham)
	if err != nil || b.SHA != sha || b.Kodlama != "base64" || fmt.Sprintf("%x", ozet.Sum(nil)) != sha {
		return nil, errors.New("dosyanın içeriği git nesnesiyle uyuşmuyor")
	}
	return ham, nil
}

// yayin production dalındaki bir commit'tir.
type yayin struct {
	agac   gocAgaci
	kaynak string // Yayınlanan main commit'i. Gövdesinde yazmıyorsa boş.
}

// sonYayinlar dalın ucundan geriye, veritabanının göçlerini almamış olabileceği yayınlardır. Sonuncusu göçleri sunucuda
// doğrulanmış olandır: ajan onu başarıyla kapatmıştır ya da hattın dışında yapılmıştır. Hattın dışındaki yarım bir yayını
// buradan görmek mümkün değildir, onu ajan yakalar: veritabanı planın beklediği sürümde değilse hazırlık durur.
//
// Göçler geri alınmadığından, dal geri alındıysa veritabanı önceki yayının göçlerini de taşır. Bu yüzden önceki yayının
// göçlerini taşımayan bir yayında durulmaz ve daha geride bir geri alma varsa ondan önceki yayına kadar inilir. dogrulanan
// durulan yayının sırasıdır.
func (o *okuma) sonYayinlar(ctx context.Context, prod hazirlik.Commit, uc gocAgaci) (sonuc []yayin, dogrulanan int, err error) {
	var l []gitCommit
	if err := o.al(ctx, fmt.Sprintf("/commits?sha=%s&per_page=%d", prod.SHA, sayfaBoyu), &l); err != nil {
		return nil, 0, fmt.Errorf("production geçmişi okunamadı: %w", err)
	}
	indeks := map[string]gitCommit{}
	for _, c := range l {
		indeks[c.SHA] = c
	}
	// geriAlmaVar sha'dan geriye, bakılacak yayınlar arasında bir geri alma olduğunu söyler.
	geriAlmaVar := func(sha string) bool {
		for range enCokYayin - len(sonuc) {
			c := indeks[sha]
			if strings.HasPrefix(c.Commit.Mesaj, "Geri alma: ") {
				return true
			}
			if len(c.Ebeveynler) == 0 {
				break
			}
			sha = c.Ebeveynler[0].SHA
		}
		return false
	}
	dogrulanan = -1
	agac, sha := uc, prod.SHA
	for len(sonuc) < enCokYayin {
		c := indeks[sha]
		if c.SHA == "" {
			return nil, 0, errors.New("production geçmişi eksik")
		}
		y := yayin{agac: agac}
		if m := reKaynak.FindStringSubmatch(c.Commit.Mesaj); m != nil {
			y.kaynak = m[1]
		}
		sonuc = append(sonuc, y)
		konu, _, _ := strings.Cut(c.Commit.Mesaj, "\n")
		tamam := dogrulanan >= 0
		if !tamam {
			if tamam, err = o.sunucudaDogrulandi(ctx, konu); err != nil {
				return nil, 0, err
			}
		}
		if len(c.Ebeveynler) == 0 {
			if dogrulanan < 0 {
				dogrulanan = len(sonuc) - 1
			}
			return sonuc, dogrulanan, nil
		}
		sha = c.Ebeveynler[0].SHA
		onceki := indeks[sha].Commit.Agac.SHA
		if !gecerliSHA(onceki) {
			return nil, 0, errors.New("production geçmişi eksik")
		}
		if agac, err = o.gocAgaci(ctx, onceki); err != nil {
			return nil, 0, err
		}
		if dogrulanan < 0 && tamam && len(y.agac.disinda(agac)) == 0 {
			dogrulanan = len(sonuc) - 1
		}
		if dogrulanan >= 0 && len(y.agac.disinda(agac)) == 0 && !geriAlmaVar(sha) {
			return sonuc, dogrulanan, nil
		}
	}
	if dogrulanan < 0 {
		return nil, 0, kapi.Acik(fmt.Sprintf("Production dalının son %d yayınının hiçbiri sunucuda doğrulanmış görünmüyor. "+
			"Dağıtım kayıtlarındaki son durumlara bakılır, yarım kalan yayın kurtarılır.", enCokYayin), nil)
	}
	return sonuc, dogrulanan, nil
}

// sunucudaDogrulandi bu hattın yayınını dağıtım kaydından okur. Kaydı bulunamayan yayın doğrulanmamış sayılır.
func (o *okuma) sunucudaDogrulandi(ctx context.Context, konu string) (bool, error) {
	m := reTopluIzi.FindStringSubmatch(konu)
	if m == nil {
		return true, nil
	}
	kosu, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return false, errors.New("yayının koşu numarası okunamadı")
	}
	i := o.istemci(politika.Depo)
	id, err := o.yayinKaydi(ctx, i, kosu)
	if err != nil || id == 0 {
		return false, err
	}
	durumlar, err := i.DagitimDurumlari(ctx, id)
	if err != nil {
		return false, errors.New("dağıtım durumları okunamadı")
	}
	return slices.ContainsFunc(durumlar, func(s github.DagitimDurumu) bool {
		return s.Olusturan.Login == politika.AjanBot && s.Olusturan.Tur == "Bot" && s.Durum == "success"
	}), nil
}

// yayinKaydi koşunun en yeni dağıtım kaydıdır, yoksa 0. Aynı koşunun yeniden denemesi ayrı bir kayıt açar ve önceki
// denemenin başarısı onu doğrulamaz. Kayıtlar en yeniden eskiye gelir.
func (o *okuma) yayinKaydi(ctx context.Context, i *github.Istemci, kosu int64) (int64, error) {
	for s := range enCokKayitSayfasi {
		if s == len(o.kayitlar) {
			sayfa, err := i.DagitimSayfasi(ctx, politika.OrtamProduction, s+1)
			if err != nil {
				return 0, errors.New("dağıtım kayıtları okunamadı")
			}
			o.kayitlar = append(o.kayitlar, sayfa)
		}
		var en int64
		for _, d := range o.kayitlar[s] {
			var y kayit.Yuk
			if d.Olusturan.Login == politika.YayinBot && d.Olusturan.Tur == "Bot" && json.Unmarshal(d.Yuk, &y) == nil && y.Kosu == kosu {
				en = max(en, d.ID)
			}
		}
		if en != 0 || len(o.kayitlar[s]) < sayfaBoyu {
			return en, nil
		}
	}
	return 0, nil
}

// gocRaporu ortak göç denetiminin raporudur (goc-denetimi.json).
type gocRaporu struct {
	Surum       int         `json:"surum"`
	Depo        string      `json:"depo"`
	Sonuc       string      `json:"sonuc"`
	Olay        string      `json:"olay"`
	Deneme      *string     `json:"deneme"`
	BasSHA      string      `json:"bas_sha"`
	Motor       string      `json:"motor"`
	Dizin       string      `json:"dizin"`
	Gocler      []raporGocu `json:"goc_listesi"`
	Degismezlik raporSonucu `json:"degismezlik"`
	Sira        raporSonucu `json:"sira"`
}

type raporSonucu struct {
	Sonuc string `json:"sonuc"`
}

type raporGocu struct {
	Surum  string `json:"surum"`
	Dosya  string `json:"dosya"`
	SHA256 string `json:"sha256"`
	Lint   struct {
		Sonuc      string `json:"sonuc"`
		Istisnalar []struct {
			Kurallar []string `json:"kurallar"`
			Gerekce  string   `json:"gerekce"`
		} `json:"istisnalar"`
	} `json:"lint"`
	Kilit       []string `json:"kilit"`
	KilitHatasi *string  `json:"kilit_hatasi"`
	Dogrulama   *struct {
		Dosya  string `json:"dosya"`
		SHA256 string `json:"sha256"`
		Sonuc  string `json:"sonuc"`
	} `json:"dogrulama"`
}

// raporKaynagi raporu henüz okunmamış olabilen bir main commit'idir.
type raporKaynagi struct {
	sha   string
	rapor *gocRaporu
	hata  error
}

// raporda göçün denetimini arar. Rapor yalnız o an production'da olmayan göçleri taşır: dalda olup sunucuda doğrulanmamış
// göç onu çıkaran yayının kaynağının raporundadır.
func (o *okuma) raporda(ctx context.Context, surum string, raporlar []raporKaynagi) (raporGocu, error) {
	var hata error
	for i := range raporlar {
		k := &raporlar[i]
		if k.rapor == nil && k.hata == nil {
			if k.rapor, k.hata = o.mainRaporu(ctx, k.sha); k.hata != nil {
				k.rapor = nil
			}
		}
		if k.hata != nil {
			hata = k.hata
			continue
		}
		for _, g := range k.rapor.Gocler {
			if g.Surum == surum {
				return g, nil
			}
		}
	}
	return raporGocu{}, kapi.Acik("göç denetiminin raporunda yok. "+denetimYenile, hata)
}

func (o *okuma) mainRaporu(ctx context.Context, sha string) (*gocRaporu, error) {
	if sha == "" {
		return nil, errors.New("yayının kaynağı production commit'inde yazmıyor")
	}
	kosular, err := o.Kosular(ctx, sha)
	if err != nil {
		return nil, err
	}
	kosu, err := imaj.GocKosusu(kosular, o.urun, sha)
	if err != nil {
		return nil, err
	}
	return o.gocRaporu(ctx, sha, kosu)
}

func (o *okuma) gocRaporu(ctx context.Context, sha string, kosu int64) (*gocRaporu, error) {
	i := o.istemci(o.urun.Ad)
	l, err := i.Yapitlar(ctx, kosu, gocRaporuAdi)
	if err != nil {
		return nil, errors.New("göç denetiminin raporu okunamadı")
	}
	var y github.Yapit // Koşu yeniden denendiyse son denemenin raporu.
	for _, x := range l {
		if x.Ad == gocRaporuAdi && !x.SuresiDoldu && x.Kosu.ID == kosu && x.Kosu.BasSHA == sha && x.ID > y.ID {
			y = x
		}
	}
	if y.ID == 0 {
		return nil, kapi.Acik("Kaynağın göç denetimi raporu yok ya da süresi dolmuş (90 gün). "+denetimYenile, nil)
	}
	b, err := i.YapitDosyasi(ctx, y.ID, gocRaporuAdi+".json", enCokRapor)
	if err != nil {
		return nil, kapi.Acik("Kaynağın göç denetimi raporu indirilemedi. İş akışı yeniden başlatılır.", err)
	}
	var r gocRaporu
	if json.Unmarshal(b, &r) != nil || r.Surum != 1 || r.Depo != o.urun.Depo() || r.Olay != "push" || r.Deneme != nil || r.BasSHA != sha ||
		r.Motor != "golang-migrate" || r.Dizin+"/" != o.urun.Goc.Dizin {
		return nil, kapi.Acik("Göç denetiminin raporu bu kaynağın değil ya da biçimi tanınmıyor. Ürünün Migrations iş akışındaki sürüm ile bu deponun beklediği karşılaştırılır.", nil)
	}
	if r.Sonuc != "gecti" || r.Degismezlik.Sonuc != "gecti" || r.Sira.Sonuc != "gecti" {
		return nil, kapi.Acik("Kaynağın göç denetimi geçmemiş. Migrations koşusunun özetindeki hata düzeltilir.", nil)
	}
	return &r, nil
}

// istemci ajanın GitHub okuyucusunu aynı istek sınırıyla kullanır.
func (o *okuma) istemci(depo string) *github.Istemci {
	return &github.Istemci{Sahip: politika.Sahip, Depo: depo, Jeton: github.SabitJeton(o.jeton),
		HTTP: &http.Client{Transport: sinirli{o}, Timeout: 30 * time.Second}}
}

type sinirli struct{ o *okuma }

func (s sinirli) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodGet || s.o.kalan <= 0 {
		return nil, errors.New("GitHub okuma sınırı aşıldı")
	}
	s.o.kalan--
	if s.o.http.Transport != nil {
		return s.o.http.Transport.RoundTrip(r)
	}
	return http.DefaultTransport.RoundTrip(r)
}
