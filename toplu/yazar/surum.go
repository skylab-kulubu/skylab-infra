package yazar

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
	"github.com/skylab-kulubu/skylab-infra/toplu/surum"
)

const (
	isAkislari = ".github/workflows"
	surumAkisi = isAkislari + "/surum.yml"
	// ortakAkis var olan imaja sürüm etiketini ekler, derleme yapmaz.
	ortakAkis    = "surum-etiketi.yml"
	surumAraligi = 10 * time.Second
	saatPayi     = time.Minute
	sayfaBoyu    = 100
	enCokSayfa   = 10
	enUzunNot    = 60000
)

var _ akis.Yazar = (*Yazar)(nil)

type surumKaydi struct {
	surum.Surum
	sha string // Etiketin gösterdiği commit.
}

// Surum yayınlanan main commit'ine sürüm etiketini ve Release'i açar. Release ürünün sürüm akışını başlatır, o da var
// olan imaja sürüm etiketlerini ekler. Akış bitince etiketlerin yayınlanan imajı gösterdiği denetlenir. Release
// açıldıktan sonraki hatada sürümün adı da döner.
func (y *Yazar) Surum(ctx context.Context, u plan.Urun, production string) (string, error) {
	kararli, adlar, err := y.surumler(ctx)
	if err != nil {
		return "", err
	}
	if len(kararli) == 0 {
		return "", errors.New("önceki sürüm yok, ilk sürüm elle açılır")
	}
	hepsi := []surum.Surum{}
	for _, k := range kararli {
		hepsi = append(hepsi, k.Surum)
	}
	// Geri alınmış bir yayın yeniden çıkıyorsa kaynağın sürümü zaten vardır.
	for _, k := range kararli {
		if k.sha == u.KaynakSHA {
			return k.String(), y.imajEtiketleri(ctx, k.Surum, hepsi, u.HedefOzet)
		}
	}
	onceki := kararli[0]
	aralik, err := y.aralik(ctx, u.KaynakSHA, onceki, kararli)
	if err != nil {
		return "", err
	}
	yeni := onceki.Sonraki(aralik)
	ad := yeni.String()
	if adlar[ad] {
		return "", fmt.Errorf("%s etiketi ya da Release'i zaten var", ad)
	}
	if err := y.akislar(ctx, u.KaynakSHA); err != nil {
		return "", err
	}
	const imaj = "ghcr.io/" + politika.Sahip + "/" + pilot
	if o, err := y.Ozet(ctx, imaj, politika.OrtamProduction); err != nil || o != u.HedefOzet {
		return "", errors.New("production etiketi yayınlanan imajı göstermiyor")
	}
	not := fmt.Sprintf("production %s (ağaç %s) = main %s\nproduction özeti: %s@%s\n\n%sÖnceki sürüm: %s · https://github.com/%s/compare/%s...%s\n",
		production, u.Agac, u.KaynakSHA, imaj, u.HedefOzet, surum.Notlar(aralik), onceki, y.urun.depo, onceki, ad)
	if len(not) > enUzunNot {
		return "", errors.New("sürüm notu çok uzun")
	}
	bas := y.Simdi().Add(-saatPayi)
	if err := y.surumAc(ctx, ad, u.KaynakSHA, not); err != nil {
		return "", err
	}
	if err := y.surumAkisiniBekle(ctx, ad, u.KaynakSHA, bas); err != nil {
		return ad, err
	}
	if sha, err := y.etiketCommiti(ctx, ad); err != nil || sha != u.KaynakSHA {
		return ad, errors.New("sürüm etiketi yayınlanan commit'i göstermiyor")
	}
	return ad, y.imajEtiketleri(ctx, yeni, hepsi, u.HedefOzet)
}

// surumler kararlı Release'leri en yeniden eskiye verir. adlar taslak, ön sürüm ve Release'siz etiketler dahil
// kullanılmış bütün adlardır.
func (y *Yazar) surumler(ctx context.Context) (kararli []surumKaydi, adlar map[string]bool, err error) {
	okunamadi := errors.New("önceki sürümler okunamadı")
	var refler []struct {
		Ref   string `json:"ref"`
		Nesne struct {
			Tur string `json:"type"`
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if y.urun.cagir(ctx, http.MethodGet, "/git/matching-refs/tags/v", nil, http.StatusOK, &refler) != nil {
		return nil, nil, okunamadi
	}
	adlar = map[string]bool{}
	commitler := map[string]string{}
	for _, r := range refler {
		ad := strings.TrimPrefix(r.Ref, "refs/tags/")
		adlar[ad] = true
		if r.Nesne.Tur == "commit" {
			commitler[ad] = r.Nesne.SHA
		}
	}
	for s := 1; ; s++ {
		var sayfa []struct {
			Ad      string `json:"tag_name"`
			Taslak  bool   `json:"draft"`
			OnSurum bool   `json:"prerelease"`
		}
		if s > enCokSayfa || y.urun.cagir(ctx, http.MethodGet, fmt.Sprintf("/releases?per_page=%d&page=%d", sayfaBoyu, s), nil, http.StatusOK, &sayfa) != nil {
			return nil, nil, okunamadi
		}
		for _, r := range sayfa {
			adlar[r.Ad] = true
			v, ok := surum.Coz(r.Ad)
			if !ok || r.Taslak || r.OnSurum {
				continue
			}
			k := surumKaydi{v, commitler[r.Ad]}
			if k.sha == "" { // Açıklamalı etiket commit'i dolaylı gösterir.
				if k.sha, err = y.etiketCommiti(ctx, r.Ad); err != nil {
					return nil, nil, okunamadi
				}
			}
			kararli = append(kararli, k)
		}
		if len(sayfa) < sayfaBoyu {
			break
		}
	}
	slices.SortFunc(kararli, func(a, b surumKaydi) int { return b.Karsilastir(a.Surum) })
	return kararli, adlar, nil
}

func (y *Yazar) etiketCommiti(ctx context.Context, ad string) (string, error) {
	var c struct {
		SHA string `json:"sha"`
	}
	err := y.urun.cagir(ctx, http.MethodGet, "/commits/"+ad, nil, http.StatusOK, &c)
	return c.SHA, err
}

// aralik kaynaktan geriye, ilk karşılaşılan sürüme kadar olan commit'lerdir (eskiden yeniye). O sürüm en yenisi
// değilse, en yenisi ancak main'e girmemiş bir acil düzeltme olabilir. Yoksa kaynak daha yeni bir sürümün gerisindedir.
func (y *Yazar) aralik(ctx context.Context, kaynak string, onceki surumKaydi, kararli []surumKaydi) ([]surum.Commit, error) {
	surumlu := map[string]bool{}
	for _, k := range kararli {
		surumlu[k.sha] = true
	}
	type commit struct {
		SHA    string `json:"sha"`
		Commit struct {
			Mesaj string `json:"message"`
		} `json:"commit"`
		Ebeveynler []struct {
			SHA string `json:"sha"`
		} `json:"parents"`
	}
	okunan := map[string]commit{}
	var zincir []surum.Commit
	siradaki := kaynak
	for s := 1; s <= enCokSayfa; s++ {
		var sayfa []commit
		yol := fmt.Sprintf("/commits?sha=%s&per_page=%d&page=%d", kaynak, sayfaBoyu, s)
		if err := y.urun.cagir(ctx, http.MethodGet, yol, nil, http.StatusOK, &sayfa); err != nil {
			return nil, fmt.Errorf("main geçmişi okunamadı: %w", err)
		}
		for _, c := range sayfa {
			okunan[c.SHA] = c
		}
		for {
			if surumlu[siradaki] {
				slices.Reverse(zincir)
				if siradaki == onceki.sha {
					return zincir, nil
				}
				return zincir, y.mainDisinda(ctx, onceki)
			}
			c, ok := okunan[siradaki]
			if !ok {
				break
			}
			if len(c.Ebeveynler) != 1 {
				return nil, fmt.Errorf("aralıkta tek ebeveynli olmayan commit var (%.7s), sürüm elle açılır", c.SHA)
			}
			zincir = append(zincir, surum.Commit{SHA: c.SHA, Mesaj: c.Commit.Mesaj})
			siradaki = c.Ebeveynler[0].SHA
		}
		if len(sayfa) < sayfaBoyu {
			break
		}
	}
	return nil, errors.New("önceki sürüm kaynağın geçmişinde bulunamadı")
}

func (y *Yazar) mainDisinda(ctx context.Context, k surumKaydi) error {
	var c struct {
		Durum string `json:"status"`
	}
	if err := y.urun.cagir(ctx, http.MethodGet, "/compare/"+politika.AnaDal+"..."+k.sha+"?per_page=1", nil, http.StatusOK, &c); err != nil {
		return fmt.Errorf("önceki sürümün yeri okunamadı: %w", err)
	}
	if c.Durum != "ahead" && c.Durum != "diverged" {
		return fmt.Errorf("%s kaynaktan daha yeni, sürüm elle açılır", k)
	}
	return nil
}

var (
	yorum = regexp.MustCompile(`#.*`)
	// tetikler bir iş akışının on: bölümüdür: anahtarın satırı ve ardından gelen girintili ya da boş satırlar.
	tetikler     = regexp.MustCompile(`(?m)^["']?on["']?[ \t]*:.*(?:\n(?:[ \t].*)?)*`)
	etiketTetigi = regexp.MustCompile(`\b(release|create|tags|tags-ignore)\b`)
	pushTetigi   = regexp.MustCompile(`\bpush\b`)
	dalSuzgeci   = regexp.MustCompile(`\bbranches\b`)
)

// akislar kaynak commit'inde sürüm akışının bulunduğunu ve etiketle başlayan başka bir akış olmadığını denetler. Öyle
// bir akış imajı yeniden derleyip yayınlanan etiketin üstüne yazabilir.
func (y *Yazar) akislar(ctx context.Context, kaynak string) error {
	type dosya struct {
		Yol    string `json:"path"`
		Icerik []byte `json:"content"`
	}
	var liste []dosya
	if err := y.urun.cagir(ctx, http.MethodGet, "/contents/"+isAkislari+"?ref="+kaynak, nil, http.StatusOK, &liste); err != nil {
		return fmt.Errorf("iş akışları okunamadı: %w", err)
	}
	surumVar := false
	for _, d := range liste {
		if !strings.HasSuffix(d.Yol, ".yml") && !strings.HasSuffix(d.Yol, ".yaml") {
			continue
		}
		var f dosya
		if err := y.urun.cagir(ctx, http.MethodGet, "/contents/"+d.Yol+"?ref="+kaynak, nil, http.StatusOK, &f); err != nil || f.Yol != d.Yol || len(f.Icerik) == 0 {
			return errors.New("iş akışları okunamadı")
		}
		metin := yorum.ReplaceAllString(string(f.Icerik), "")
		if d.Yol == surumAkisi && strings.Contains(metin, ortakAkis) {
			surumVar = true
			continue
		}
		on := tetikler.FindString(metin)
		if on == "" || etiketTetigi.MatchString(on) || pushTetigi.MatchString(on) && !dalSuzgeci.MatchString(on) {
			return fmt.Errorf("%s etiketle de başlayabilir, sürüm elle açılır", d.Yol)
		}
	}
	if !surumVar {
		return errors.New("kaynakta sürüm akışı yok, sürüm elle açılır")
	}
	return nil
}

// surumAc Release'i bir kez açar. Yanıt kaybolduysa açılıp açılmadığını okur.
func (y *Yazar) surumAc(ctx context.Context, ad, kaynak, not string) error {
	err := y.urun.cagir(ctx, http.MethodPost, "/releases", map[string]any{"tag_name": ad, "target_commitish": kaynak,
		"name": ad, "body": not, "make_latest": "true", "draft": false, "prerelease": false}, http.StatusCreated, nil)
	var kod httpKodu
	if err == nil || errors.Is(err, errGonderilmedi) || errors.As(err, &kod) && kod >= 400 && kod < 500 {
		if err != nil {
			err = fmt.Errorf("Release açılamadı: %w", err)
		}
		return err
	}
	for range okumaSayisi {
		if y.Uyu(ctx, okumaAraligi) != nil {
			break
		}
		if sha, err := y.etiketCommiti(ctx, ad); err == nil && sha == kaynak {
			return nil
		}
	}
	return fmt.Errorf("%s Release'inin açılıp açılmadığı bilinmiyor", ad)
}

// surumAkisiniBekle Release'in başlattığı sürüm akışı bitene kadar bekler. Süreyi çağıran sınırlar.
func (y *Yazar) surumAkisiniBekle(ctx context.Context, ad, kaynak string, bas time.Time) error {
	for {
		var l struct {
			Kosular []struct {
				Yol    string    `json:"path"`
				Olay   string    `json:"event"`
				Dal    string    `json:"head_branch"`
				Durum  string    `json:"status"`
				Sonuc  string    `json:"conclusion"`
				Acilis time.Time `json:"created_at"`
			} `json:"workflow_runs"`
		}
		yol := fmt.Sprintf("/actions/runs?head_sha=%s&per_page=%d", kaynak, sayfaBoyu)
		if y.urun.cagir(ctx, http.MethodGet, yol, nil, http.StatusOK, &l) == nil {
			bitti := false
			for _, k := range l.Kosular {
				switch {
				case k.Acilis.Before(bas) || k.Olay != "release" && k.Olay != "push" && k.Olay != "create":
				case k.Yol != surumAkisi:
					return fmt.Errorf("%s etiketi beklenmeyen bir iş akışını başlattı, imajı kontrol edin", ad)
				case k.Olay != "release" || k.Dal != ad || k.Durum != "completed":
				case k.Sonuc != "success":
					return fmt.Errorf("%s açıldı ama sürüm akışı başarısız", ad)
				default:
					bitti = true
				}
			}
			if bitti {
				return nil
			}
		}
		if y.Uyu(ctx, surumAraligi) != nil {
			return fmt.Errorf("%s açıldı ama sürüm akışı süresinde bitmedi", ad)
		}
	}
}

// imajEtiketleri sürümün ve ilerlettiği kısa etiketlerin yayınlanan imajı gösterdiğini denetler.
func (y *Yazar) imajEtiketleri(ctx context.Context, s surum.Surum, hepsi []surum.Surum, ozet string) error {
	for _, etiket := range append([]string{s.String()}, s.Kayan(hepsi)...) {
		for i := 1; ; i++ {
			if o, err := y.Ozet(ctx, "ghcr.io/"+y.urun.depo, etiket); err == nil && o == ozet {
				break
			}
			if i == okumaSayisi || y.Uyu(ctx, okumaAraligi) != nil {
				return fmt.Errorf("%s imaj etiketi yayınlanan imajı göstermiyor", etiket)
			}
		}
	}
	return nil
}
