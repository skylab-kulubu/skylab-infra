package yazar

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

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
)

var _ akis.Yazar = (*Yazar)(nil)

// Surum yayınlanan main commit'ine sürüm etiketini ve Release'i açar. Release ürünün sürüm akışını başlatır, o da var
// olan imaja sürüm etiketlerini ekler. Akış bitince etiketlerin yayınlanan imajı gösterdiği denetlenir. Release
// açıldıktan sonraki hatada sürümün adı da döner. Yayın sürerken başka bir sürüm açıldıysa ad ya da not onaydakinden
// farklı çıkar ve Release açılmaz.
func (y *Yazar) Surum(ctx context.Context, k akis.Kanit, production string) (string, error) {
	u := k.Urun
	a, err := surum.Bul(ctx, y.oku, y.urun.depo, u)
	if err != nil {
		return "", err
	}
	ad := a.String()
	if ad != k.Surum || !a.Var && a.Not(surum.BirlesinceBelli) != k.SurumNotu {
		return "", errors.New("sürüm ya da notu onaylanandan farklı, Release açılmadı")
	}
	if a.Var {
		return ad, y.imajEtiketleri(ctx, a, u.HedefOzet)
	}
	if err := y.akislar(ctx, u.KaynakSHA); err != nil {
		return "", err
	}
	const imaj = "ghcr.io/" + politika.Sahip + "/" + pilot
	if o, err := y.Ozet(ctx, imaj, politika.OrtamProduction); err != nil || o != u.HedefOzet {
		return "", errors.New("production etiketi yayınlanan imajı göstermiyor")
	}
	bas := y.Simdi().Add(-saatPayi)
	if err := y.surumAc(ctx, ad, u.KaynakSHA, a.Not(production)); err != nil {
		return "", err
	}
	if err := y.surumAkisiniBekle(ctx, ad, u.KaynakSHA, bas); err != nil {
		return ad, err
	}
	if sha, err := surum.Oku(y.oku).EtiketCommiti(ctx, ad); err != nil || sha != u.KaynakSHA {
		return ad, errors.New("sürüm etiketi yayınlanan commit'i göstermiyor")
	}
	return ad, y.imajEtiketleri(ctx, a, u.HedefOzet)
}

var (
	yorum = regexp.MustCompile(`#.*`)
	// tetikler bir iş akışının on: bölümüdür: anahtarın satırı ve ardından gelen girintili ya da boş satırlar.
	tetikler     = regexp.MustCompile(`(?m)^["']?on["']?[ \t]*:.*(?:\n(?:[ \t].*)?)*`)
	etiketTetigi = regexp.MustCompile(`\b(release|create|tags|tags-ignore)\b`)
	pushTetigi   = regexp.MustCompile(`\bpush\b`)
	dalSuzgeci   = regexp.MustCompile(`\bbranches\b`)
)

func (y *Yazar) oku(ctx context.Context, yol string, v any) error {
	return y.urun.cagir(ctx, http.MethodGet, yol, nil, http.StatusOK, v)
}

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
		if sha, err := surum.Oku(y.oku).EtiketCommiti(ctx, ad); err == nil && sha == kaynak {
			return nil
		}
	}
	return fmt.Errorf("%s Release'inin açılıp açılmadığı bilinmiyor", ad)
}

// surumAkisiniBekle Release'in başlattığı sürüm akışı bitene kadar bekler. Süreyi çağıran sınırlar.
func (y *Yazar) surumAkisiniBekle(ctx context.Context, ad, kaynak string, bas time.Time) error {
	type liste struct {
		Kosular []struct {
			SHA    string    `json:"head_sha"`
			Yol    string    `json:"path"`
			Olay   string    `json:"event"`
			Dal    string    `json:"head_branch"`
			Durum  string    `json:"status"`
			Sonuc  string    `json:"conclusion"`
			Acilis time.Time `json:"created_at"`
		} `json:"workflow_runs"`
	}
	for {
		// head_sha süzgeci var olan bir koşuyu gizleyebilir. Son koşulara süzgeçsiz de bakılır.
		var suzulen, son liste
		if y.oku(ctx, fmt.Sprintf("/actions/runs?head_sha=%s&per_page=%d", kaynak, sayfaBoyu), &suzulen) == nil &&
			y.oku(ctx, fmt.Sprintf("/actions/runs?per_page=%d", sayfaBoyu), &son) == nil {
			bitti := false
			for _, k := range append(suzulen.Kosular, son.Kosular...) {
				switch {
				case k.SHA != kaynak:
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
func (y *Yazar) imajEtiketleri(ctx context.Context, a surum.Aday, ozet string) error {
	for _, etiket := range append([]string{a.String()}, a.Kayan(a.Hepsi)...) {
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
