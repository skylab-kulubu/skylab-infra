package akis

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/toplu/imaj"
)

// bellekteYayin provaYazari'nın tek uygulamasıdır. Her yazım isteğini kaydeder.
type bellekteYayin struct {
	an                   time.Time
	kayit                dagitim
	yazilan              []string
	durumlar             []github.DagitimDurumu
	pr                   yayinPR
	birlesen             commit
	kosu                 imaj.Kosu
	onay                 politika.Kisi
	yetkili              func(string, int64) bool
	imzaHatasi, surumYok bool
	eksikKosu            int
	imzaSonrasi          func(*yayinPR)
	prBekleme            time.Duration
}

func yeniProva() *bellekteYayin {
	g := istek()
	k, _ := ornek(g)
	u := k[0].Urun
	bas := strings.Repeat("3", 40)
	kaynak := commit{SHA: bas, Agac: u.Agac, Ebeveyn: u.OncekiProduction, Konu: "yayın (toplu 312)"}
	sonuc := kaynak
	sonuc.SHA = strings.Repeat("4", 40)
	bot := github.Kisi{Login: "skylab-deployer[bot]", Tur: "Bot"}
	return &bellekteYayin{
		an: g.Simdi, onay: politika.Kisi{Login: "sahte-onaylayici", ID: 73},
		yetkili: func(ad string, id int64) bool { return ad == "sahte-onaylayici" && id == 73 },
		durumlar: []github.DagitimDurumu{
			{Durum: "in_progress", Aciklama: "hazırlık tamam", Olusturan: bot, Olusturma: g.Simdi},
			{Durum: "success", Olusturan: bot, Olusturma: g.Simdi},
		},
		pr: yayinPR{No: 41, Baslik: kaynak.Konu, Aday: kaynak, BasSHA: bas, Taban: "production", Acik: true, Kontroller: "success", Gate: "success",
			Birlestirme: "CLEAN", Production: u.OncekiProduction, Ozet: u.OncekiOzet},
		birlesen: sonuc,
		kosu: imaj.Kosu{
			ID: 2, Numara: 1, Deneme: 1, Ad: "GHCR", Yol: ".github/workflows/ghcr.yml", Olay: "push", Dal: "production",
			SHA: sonuc.SHA, Durum: "completed", Sonuc: "success",
			Isler: []imaj.Is{{Ad: "imaj / derle", Sonuc: "skipped"}, {Ad: "imaj / terfi", Sonuc: "success", Adimlar: []imaj.Adim{
				{Ad: "Test edilmiş imajın kanıtını doğrula (attestation)", Sonuc: "success"},
				{Ad: "Test edilmiş imajı terfi ettir (yeniden derleme yok)", Sonuc: "success"},
			}}},
		},
	}
}

func (y *bellekteYayin) simdi() time.Time { return y.an }
func (y *bellekteYayin) dagitimAc(d dagitim) (int64, error) {
	y.kayit = d
	y.yazilan = append(y.yazilan, "kayıt")
	return 86, nil
}
func (y *bellekteYayin) durum(id int64) (github.DagitimDurumu, error) {
	if id != 86 || len(y.durumlar) == 0 {
		return github.DagitimDurumu{}, errors.New("durum yok")
	}
	d := y.durumlar[0]
	y.durumlar = y.durumlar[1:]
	return d, nil
}
func (y *bellekteYayin) prHazirla(u plan.Urun, iz string) (yayinPR, error) {
	y.yazilan = append(y.yazilan, "PR")
	y.an = y.an.Add(y.prBekleme)
	if u.Ad != "skymail-frontend" || iz != "(toplu 312)" {
		return yayinPR{}, errors.New("yanlış ürün veya iz")
	}
	return y.pr, nil
}

func (y *bellekteYayin) prDurumu(no int) (yayinPR, error) {
	if no != y.pr.No {
		return yayinPR{}, errors.New("PR bulunamadı")
	}
	return y.pr, nil
}

func (y *bellekteYayin) squash(no int, basSHA, iz string) (commit, error) {
	y.yazilan = append(y.yazilan, "squash")
	if no != 41 || basSHA != y.pr.Aday.SHA || iz != "(toplu 312)" {
		return commit{}, errors.New("baş değişti")
	}
	return y.birlesen, nil
}
func (y *bellekteYayin) bosCommit(ebeveyn, iz string) (commit, error) {
	y.yazilan = append(y.yazilan, "yeniden tetikle")
	y.kosu.SHA = strings.Repeat("5", 40)
	return commit{SHA: y.kosu.SHA, Ebeveyn: ebeveyn, Agac: y.birlesen.Agac, Konu: "tekrar " + iz}, nil
}
func (y *bellekteYayin) bildir(id int64, aciklama string) error {
	if id != 86 || aciklama != "terfi tamam" {
		return errors.New("bildirim hatası")
	}
	y.yazilan = append(y.yazilan, "bildir")
	return nil
}
func (y *bellekteYayin) surum(u plan.Urun, commitSHA string) (bool, error) {
	if commitSHA != y.kosu.SHA || u.Ad != "skymail-frontend" {
		return false, errors.New("sürüm hedefi")
	}
	if y.surumYok {
		return false, nil
	}
	y.yazilan = append(y.yazilan, "sürüm")
	return true, nil
}
func (y *bellekteYayin) Kosular(_ context.Context, s string) ([]imaj.Kosu, error) {
	if s != y.kosu.SHA {
		return nil, errors.New("başka commit")
	}
	if y.eksikKosu > 0 {
		y.eksikKosu--
		y.an = y.an.Add(3 * time.Minute)
		y.durumlar[0].Olusturma = y.an
		return nil, nil
	}
	return []imaj.Kosu{y.kosu}, nil
}
func (y *bellekteYayin) Ozet(context.Context, string, string) (string, error) {
	return "sha256:" + strings.Repeat("c", 64), nil
}
func (y *bellekteYayin) Dogrula(context.Context, string, string) error {
	if y.imzaHatasi {
		return errors.New("imza yok")
	}
	if y.imzaSonrasi != nil {
		y.imzaSonrasi(&y.pr)
	}
	return nil
}
func (y *bellekteYayin) Saglik(context.Context, string) (int, error) {
	panic("terfide sandbox çağrısı yok")
}

func (y *bellekteYayin) calistir(t *testing.T) (string, error) {
	t.Helper()
	g := istek()
	return yayinProvasi(t.Context(), g, okuma(ornek), hazir(t, g), y.onay, y.yetkili, y)
}

func TestYayinSirasi(t *testing.T) {
	y := yeniProva()
	sonuc, err := y.calistir(t)
	if err != nil || sonuc != "GEÇTİ" || !slices.Equal(y.yazilan, []string{"kayıt", "PR", "squash", "bildir", "sürüm"}) {
		t.Fatalf("sıra %v: %s %v", y.yazilan, sonuc, err)
	}
	g := istek()
	d := y.kayit
	if d.Ref != g.KaynakCommit || d.Ortam != "production" || d.Gorev != "deploy:toplu" || d.Otomatik || d.Denetimler == nil || len(d.Denetimler) != 0 ||
		d.Yuk.Deneme != g.Deneme || d.Yuk.Kosu != g.Kosu || d.Yuk.Surum != 1 || d.Yuk.PlanSHA256 != hazir(t, g).Ozet {
		t.Fatalf("kayıt uyuşmadı: %+v", d)
	}
	b, _ := json.Marshal(d)
	if !strings.Contains(string(b), `"required_contexts":[]`) || !strings.Contains(string(b), `"payload":{`) || !strings.Contains(string(b), `"auto_merge":false`) {
		t.Fatal("kayıt JSON alanları eksik")
	}
}

func TestYazarIlkHatadaDurur(t *testing.T) {
	for _, v := range []struct {
		ad  string
		son string
		boz func(*bellekteYayin)
	}{
		{"kural yok", "", func(y *bellekteYayin) { y.yetkili = nil }},
		{"gerçek kural sahte hesabı reddeder", "", func(y *bellekteYayin) { y.yetkili = politika.OnaylayiciMi }},
		{"aynı kimlik başka ad", "", func(y *bellekteYayin) { y.onay.Login = "baska" }},
		{"onaysız", "", func(y *bellekteYayin) { y.onay = politika.Kisi{} }},
		{"aynı ad başka hesap", "", func(y *bellekteYayin) { y.onay.ID++ }},
		{"başka durum yazarı", "kayıt", func(y *bellekteYayin) { y.durumlar[0].Olusturan.Login = "baska" }},
		{"hazırlık eski", "kayıt", func(y *bellekteYayin) { y.an = y.an.Add(3*time.Hour + time.Second) }},
		{"hazırlık gelecekte", "kayıt", func(y *bellekteYayin) { y.durumlar[0].Olusturma = y.an.Add(time.Second) }},
		{"hazırlık yok", "kayıt", func(y *bellekteYayin) { y.durumlar[0].Durum = "queued" }},
		{"PR başı değişti", "PR", func(y *bellekteYayin) { y.pr.BasSHA = y.birlesen.SHA }},
		{"ağaç", "PR", func(y *bellekteYayin) { y.pr.Aday.Agac = y.birlesen.SHA }},
		{"ebeveyn", "PR", func(y *bellekteYayin) { y.pr.Aday.Ebeveyn = y.birlesen.SHA }},
		{"kontroller", "PR", func(y *bellekteYayin) { y.pr.Kontroller = "pending" }},
		{"zorunlu iş eksik", "PR", func(y *bellekteYayin) { y.pr.Gate = "" }},
		{"zorunlu iş atlandı", "PR", func(y *bellekteYayin) { y.pr.Gate = "skipped" }},
		{"zorunlu iş kırmızı", "PR", func(y *bellekteYayin) { y.pr.Gate = "failure" }},
		{"kontrol süresi doldu", "PR", func(y *bellekteYayin) { y.prBekleme = 40*time.Minute + time.Second }},
		{"birleştirme", "PR", func(y *bellekteYayin) { y.pr.Birlestirme = "BLOCKED" }},
		{"arada yayın", "PR", func(y *bellekteYayin) { y.pr.Production = y.birlesen.SHA }},
		{"özet kayması", "PR", func(y *bellekteYayin) { y.pr.Ozet = "" }},
		{"imza", "PR", func(y *bellekteYayin) { y.imzaHatasi = true }},
		{"imza sırasında production değişti", "PR", func(y *bellekteYayin) { y.imzaSonrasi = func(p *yayinPR) { p.Production = y.birlesen.SHA } }},
		{"imza sırasında imaj değişti", "PR", func(y *bellekteYayin) {
			y.imzaSonrasi = func(p *yayinPR) { p.Ozet = "sha256:" + strings.Repeat("a", 64) }
		}},
		{"imza sırasında PR başı değişti", "PR", func(y *bellekteYayin) {
			y.imzaSonrasi = func(p *yayinPR) { p.BasSHA = y.birlesen.SHA; p.Aday.SHA = p.BasSHA }
		}},
		{"imza sırasında kontroller düştü", "PR", func(y *bellekteYayin) { y.imzaSonrasi = func(p *yayinPR) { p.Gate = "failure" } }},
		{"imza sırasında hazırlık eskidi", "PR", func(y *bellekteYayin) { y.imzaSonrasi = func(*yayinPR) { y.an = y.an.Add(3*time.Hour + time.Second) } }},
		{"squash izi", "squash", func(y *bellekteYayin) { y.birlesen.Konu = "yayın (toplu 313)" }},
		{"squash ebeveyni", "squash", func(y *bellekteYayin) { y.birlesen.Ebeveyn = y.pr.Aday.SHA }},
		{"yeniden derlendi", "squash", func(y *bellekteYayin) { y.kosu.Isler[0].Sonuc = "success" }},
		{"koşu hiç gelmedi", "yeniden tetikle", func(y *bellekteYayin) { y.eksikKosu = 2 }},
		{"ajan reddetti", "bildir", func(y *bellekteYayin) { y.durumlar[1].Durum = "failure" }},
		{"sahte başarı", "bildir", func(y *bellekteYayin) { y.durumlar[1].Olusturan.Login = "baska" }},
	} {
		t.Run(v.ad, func(t *testing.T) {
			y := yeniProva()
			v.boz(y)
			_, err := y.calistir(t)
			var son string
			if len(y.yazilan) > 0 {
				son = y.yazilan[len(y.yazilan)-1]
			}
			if err == nil || son != v.son {
				t.Fatalf("%v: %v", y.yazilan, err)
			}
		})
	}
}

func TestEksikKosuBirKezTetiklenir(t *testing.T) {
	y := yeniProva()
	y.eksikKosu = 1
	y.surumYok = true
	sonuc, err := y.calistir(t)
	if err != nil || sonuc != "BEKLİYOR" || !slices.Equal(y.yazilan, []string{"kayıt", "PR", "squash", "yeniden tetikle", "bildir"}) {
		t.Fatalf("%v: %s %v", y.yazilan, sonuc, err)
	}
}
