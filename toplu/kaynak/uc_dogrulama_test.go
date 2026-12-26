package kaynak

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/toplu/akis"
)

type ucNesne = map[string]any

// Yalnız dış servislerin yanıtları sahtedir. PR, CI, imaj ve plan
// denetimlerinin tümü gerçek okuyucudan geçer.
type ucProvasi struct {
	t             *testing.T
	github        ucNesne
	hedef, onceki string
	imzaHatasi    error
	oncekiHatasi  error
	saglikHatasi  error
	imzaSayisi    int
	kosan         string // Sandbox'ın çalıştırdığı commit.
}

func yeniUcProvasi(t *testing.T) *ucProvasi {
	p := &ucProvasi{t: t, github: sahteGitHub(oncekiSHA),
		hedef: "sha256:" + strings.Repeat("1", 64), onceki: "sha256:" + strings.Repeat("2", 64), kosan: oncekiSHA}
	// #11 ekip dışından. #12 ise kaynak sınırının ötesinde, etiket aranmaz.
	p.etiket("yayina-hazir", "ornekyazar")
	return p
}

func (p *ucProvasi) etiket(ad, kim string) {
	etiket := ucNesne{"name": ad}
	pr := p.github["/pulls/11"].(ucNesne)
	pr["labels"] = append(pr["labels"].([]any), etiket)
	olaylar := p.github["/issues/11/events"].([]any)
	p.github["/issues/11/events"] = append(olaylar, ucNesne{
		"event": "labeled", "label": etiket, "actor": ucNesne{"login": kim}, "created_at": "2026-12-01T12:00:00Z",
	})
}

func (p *ucProvasi) RoundTrip(r *http.Request) (*http.Response, error) {
	yol, uygun := strings.CutPrefix(r.URL.Path, "/repos/"+ornekDepo)
	v, varMi := p.github[yol]
	if r.Method != http.MethodGet || r.Body != nil || r.URL.Scheme != "https" || r.URL.Host != "api.github.com" || !uygun || !varMi {
		p.t.Error("izinli ürün okumaları dışında istek")
		return nil, errors.New("beklenmeyen istek")
	}
	if yol == "/actions/runs" && (r.URL.Query().Get("head_sha") != oncekiSHA || r.URL.Query().Has("status")) {
		p.t.Error("koşular seçilen tam SHA ile ve durum süzgeci olmadan aranmalı")
	}
	return yanit(v)
}

func (p *ucProvasi) Ozet(_ context.Context, ad, etiket string) (string, error) {
	if ad != "ghcr.io/"+ornekDepo {
		p.t.Error("pilot dışındaki imaj sorgulandı")
	}
	switch etiket {
	case "sha-" + oncekiSHA[:7]:
		return p.hedef, nil
	case "production":
		return p.onceki, p.oncekiHatasi
	default:
		p.t.Error("beklenmeyen imaj etiketi")
		return "", errors.New("etiket yok")
	}
}

func (p *ucProvasi) Dogrula(_ context.Context, sha, ozet string) error {
	p.imzaSayisi++
	if sha != oncekiSHA || ozet != p.hedef {
		p.t.Error("imza seçilen kaynağa ve imaj özetine bağlı değil")
	}
	return p.imzaHatasi
}

func (p *ucProvasi) Saglik(_ context.Context, adres string) (int, error) {
	if adres != "https://sandbox-mail.yildizskylab.com/api/health" {
		p.t.Error("pilot dışındaki sağlık ucu sorgulandı")
	}
	return http.StatusOK, p.saglikHatasi
}

func (p *ucProvasi) Derleme(context.Context, string) (string, error) { return p.kosan, nil }

func (p *ucProvasi) okuyucu() akis.Okuyucu {
	i := Yeni("deneme", urunu)
	i.tasiyici, i.dis = p, p
	return i
}

func TestGolgePilotUctanUca(t *testing.T) {
	g := akis.Girdi{
		Kosu: 701, Deneme: 2, KaynakCommit: strings.Repeat("f", 40), AjanSurumu: akis.AjanSurumu,
		Urunler: []akis.Istek{{Ad: "skymail-frontend", KaynakSHA: oncekiSHA}},
		Ekip:    []string{"ornekekip"}, Simdi: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC),
	}
	p := yeniUcProvasi(t)
	c, err := akis.Hazirla(t.Context(), g, p.okuyucu())
	if err != nil {
		t.Fatal(err)
	}
	ajan, err := plan.Ayristir(c.Plan)
	if err != nil {
		t.Fatal(err)
	}
	beklenen := plan.Urun{Ad: "skymail-frontend", KaynakSHA: oncekiSHA, Agac: oncekiAgac,
		OncekiProduction: uretimSHA, OncekiOzet: p.onceki, HedefOzet: p.hedef}
	if ajan.Surum != 1 || plan.Ozet(c.Plan) != c.Ozet || len(ajan.Urunler) != 1 || ajan.Urunler[0] != beklenen {
		t.Fatal("ajan seçilen kaynağı ve imaj özetlerini aynı planda okuyamadı")
	}
	kapsam, disarida, ok := strings.Cut(c.OnayMetni, "Girmeyen")
	if !ok || !strings.Contains(kapsam, "#11") || strings.Contains(kapsam, "#12") || !strings.Contains(disarida, "#12") {
		t.Fatal("onay özeti seçilen kaynak sınırını göstermiyor")
	}

	// b, v1.0.0'dan (d) sonraki tek commit'tir.
	if want := "**Sürüm** · Yayın doğrulanınca `v1.0.1` açılır. Notun tam metni:\n\n```text\nproduction <birleşince belli olur> (ağaç " + oncekiAgac +
		") = main " + oncekiSHA + "\nproduction özeti: ghcr.io/" + ornekDepo + "@" + p.hedef + "\n\n### Düzeltme\n\n- örnek (#11)\n\n" +
		"Önceki sürüm: v1.0.0 · https://github.com/" + ornekDepo + "/compare/v1.0.0...v1.0.1\n```\n"; !strings.Contains(c.OnayMetni, want) {
		t.Fatalf("onay metninde sürüm notu yok:\n%s", c.OnayMetni)
	}

	sonra := g
	sonra.Simdi = g.Simdi.Add(time.Hour)
	tekrar, err := akis.Dogrula(t.Context(), sonra, p.okuyucu(), c.Plan, c.Ozet, c.KanitOzeti)
	if err != nil || !bytes.Equal(tekrar.Plan, c.Plan) || p.imzaSayisi != 2 {
		t.Fatalf("aynı imaj ve plan doğrulanamadı, imza denetimi %d, hata %v", p.imzaSayisi, err)
	}

	t.Run("aynı imaj koşusunda yalnız başarısız kanıt işi yeniden koştu", func(t *testing.T) {
		p := yeniUcProvasi(t)
		son := p.github["/actions/runs/22/attempts/2/jobs"].(ucNesne)
		isler := son["jobs"].([]any)
		kanit, sandbox := maps.Clone(isler[0].(ucNesne)), maps.Clone(isler[1].(ucNesne))
		kanit["id"], kanit["run_attempt"], kanit["conclusion"] = 120, 1, "failure"
		sandbox["id"], sandbox["run_attempt"] = 121, 1
		p.github["/actions/runs/22/attempts/1/jobs"] = ucNesne{"total_count": 2, "jobs": []any{kanit, sandbox}}
		son["total_count"], son["jobs"] = 1, isler[:1]
		onay, err := akis.Hazirla(t.Context(), g, p.okuyucu())
		if err != nil {
			t.Fatal(err)
		}
		yeni, err := akis.Dogrula(t.Context(), sonra, p.okuyucu(), onay.Plan, onay.Ozet, onay.KanitOzeti)
		if err != nil || !bytes.Equal(yeni.Plan, c.Plan) || p.imzaSayisi != 2 {
			t.Fatalf("önceki sandbox ve yeni imza kanıtı aynı imaja bağlanamadı, hata %v", err)
		}
	})

	t.Run("onay beklerken main ilerlerse yeni PR kapsama alınmaz", func(t *testing.T) {
		// Kaynak SHA verilmez. İlk okumada main #11'de, ikinci okumada #12'de.
		ilk := yeniUcProvasi(t)
		gecmis := ilk.github["/commits"].([]any)[1:]
		ilk.github["/branches/main"].(ucNesne)["commit"] = gecmis[0]
		ilk.github["/commits"] = gecmis
		istek := g
		istek.Urunler = []akis.Istek{{Ad: "skymail-frontend"}}
		onay, err := akis.Hazirla(t.Context(), istek, ilk.okuyucu())
		if err != nil || strings.Contains(onay.OnayMetni, "#12") {
			t.Fatalf("ilk plan hatalı, hata %v", err)
		}
		istek.Simdi = sonra.Simdi
		yeni, err := akis.Dogrula(t.Context(), istek, yeniUcProvasi(t).okuyucu(), onay.Plan, onay.Ozet, onay.KanitOzeti)
		if err != nil || !bytes.Equal(yeni.Plan, onay.Plan) || !strings.Contains(yeni.OnayMetni, "#12") {
			t.Fatalf("yeni PR kaynak sınırının dışında kalmadı, hata %v", err)
		}
	})

	t.Run("hedef ve plan birlikte değiştirilse de eski kanıt kullanılamaz", func(t *testing.T) {
		p := yeniUcProvasi(t)
		p.hedef = "sha256:" + strings.Repeat("5", 64)
		ham := bytes.Replace(c.Plan, []byte(beklenen.HedefOzet), []byte(p.hedef), 1)
		if _, err := plan.Ayristir(ham); err != nil || bytes.Equal(ham, c.Plan) {
			t.Fatal("değiştirilmiş geçerli bir v1 planı kurulamadı")
		}
		if _, err := akis.Dogrula(t.Context(), sonra, p.okuyucu(), ham, plan.Ozet(ham), c.KanitOzeti); err == nil {
			t.Fatal("plan ve imaj birlikte değiştirilince eski kanıt kabul edildi")
		}
	})

	// Ajanın v1 planı aynıdır. Değişen geçerli kapsam için yeni onay gerekir.
	for ad, degistir := range map[string]func(*ucProvasi){
		"PR başı değişti": func(p *ucProvasi) {
			p.github["/pulls/11"].(ucNesne)["head"] = ucNesne{"sha": strings.Repeat("9", 40)}
		},
		"aynı yazar etiketi kaldırıp yeniden koydu": func(p *ucProvasi) {
			olaylar := p.github["/issues/11/events"].([]any)
			sil, ekle := maps.Clone(olaylar[0].(ucNesne)), maps.Clone(olaylar[0].(ucNesne))
			sil["event"], sil["created_at"] = "unlabeled", "2026-12-02T12:15:00Z"
			ekle["created_at"] = "2026-12-02T12:30:00Z"
			p.github["/issues/11/events"] = append(olaylar, sil, ekle)
		},
	} {
		t.Run(ad, func(t *testing.T) {
			p := yeniUcProvasi(t)
			degistir(p)
			yeni, err := akis.Hazirla(t.Context(), g, p.okuyucu())
			if err != nil || !bytes.Equal(yeni.Plan, c.Plan) || yeni.KanitOzeti == c.KanitOzeti {
				t.Fatalf("kapsam değişikliği kanıt özetine yansımadı, hata %v", err)
			}
			if _, err := akis.Dogrula(t.Context(), sonra, p.okuyucu(), c.Plan, c.Ozet, c.KanitOzeti); err == nil {
				t.Fatal("yeni kapsam eski kanıtla doğrulandı")
			}
		})
	}

	for ad, degistir := range map[string]func(*ucProvasi){
		"production aynı ağaçta ilerledi": func(p *ucProvasi) {
			p.github["/branches/production"].(ucNesne)["commit"].(ucNesne)["sha"] = strings.Repeat("8", 40)
		},
		"etiketi sahibi koymadı": func(p *ucProvasi) {
			p.github["/issues/11/events"].([]any)[0].(ucNesne)["actor"] = ucNesne{"login": "ornekekip"}
		},
		"yayın engellendi": func(p *ucProvasi) { p.etiket("yayin-engeli", "ornekekip") },
		"CI sonradan başarısız": func(p *ucProvasi) {
			p.github["/actions/runs"].(ucNesne)["workflow_runs"].([]any)[0].(ucNesne)["conclusion"] = "failure"
		},
		"production imajı değişti":   func(p *ucProvasi) { p.onceki = "sha256:" + strings.Repeat("3", 64) },
		"production özeti okunamadı": func(p *ucProvasi) { p.oncekiHatasi = errors.New("özet okunamadı") },
		"imzalı hedef değişti":       func(p *ucProvasi) { p.hedef = "sha256:" + strings.Repeat("4", 64) },
		"araya sürüm girdi": func(p *ucProvasi) {
			p.github["/releases"] = append(p.github["/releases"].([]any), ucNesne{"tag_name": "v1.0.1"})
			p.github["/commits/v1.0.1"] = ucNesne{"sha": oncekiSHA}
		},
		"imza artık doğrulanmıyor": func(p *ucProvasi) { p.imzaHatasi = errors.New("kanıt yok") },
	} {
		t.Run(ad, func(t *testing.T) {
			p := yeniUcProvasi(t)
			degistir(p)
			sonuc, err := akis.Dogrula(t.Context(), sonra, p.okuyucu(), c.Plan, c.Ozet, c.KanitOzeti)
			if err == nil || len(sonuc.Plan) != 0 || sonuc.OnayMetni != "" {
				t.Fatal("değişen kanıtla yayın planı döndü")
			}
		})
	}
}
