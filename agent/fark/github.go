package fark

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

// GitHubDizini deponun istenen GitHub ayarlarının dizinidir.
const GitHubDizini = "github"

// Okuyucu platform deposunun API'sinden okur; yol deponun yoluna eklenir.
type Okuyucu interface {
	Oku(ctx context.Context, yol string, v any) error
}

type nesne = map[string]any

// istenenGitHub github/ayarlar.json'dur: dal → kural türü → parametreleri, ortam → alanları.
type istenenGitHub struct {
	Dallar   map[string]nesne `json:"dallar"`
	Ortamlar map[string]nesne `json:"ortamlar"`
}

// GitHub deponun dal kurallarını ve ortamlarını github/ayarlar.json ile karşılaştırır. Issue'ya ayrıntı yazılmaz: hangi
// korumanın eksik olduğu bir açık tarifidir.
func GitHub(gh Okuyucu, girdi func(context.Context) (motor.Girdi, error)) Kaynak {
	const ad = "github-ayarlari"
	return Kaynak{Ad: ad, Bak: func(ctx context.Context) (Sonuc, error) {
		g, err := girdi(ctx)
		if err != nil {
			return Sonuc{}, err
		}
		b, err := os.ReadFile(filepath.Join(g.Dizin, GitHubDizini, "ayarlar.json"))
		if err != nil {
			return Sonuc{}, err
		}
		var i istenenGitHub
		d := json.NewDecoder(bytes.NewReader(b))
		d.DisallowUnknownFields()
		if err := d.Decode(&i); err != nil || len(i.Dallar) == 0 || len(i.Ortamlar) == 0 {
			return Sonuc{}, errors.Join(errors.New("ayarlar.json geçersiz"), err)
		}
		farklar, err := githubFarklari(ctx, gh, i)
		if err != nil || len(farklar) == 0 {
			return Sonuc{Durum: FarkYok}, err
		}
		slices.Sort(farklar)
		oz := sha256.Sum256([]byte(strings.Join(farklar, "\n")))
		s := Sonuc{Durum: Fark, Iz: hex.EncodeToString(oz[:])}
		for _, f := range farklar {
			s.Satirlar = append(s.Satirlar, rapor.Yeni("fark", ad, rapor.Bilgi, f))
		}
		return s, nil
	}}
}

func githubFarklari(ctx context.Context, gh Okuyucu, i istenenGitHub) ([]string, error) {
	var l []string
	for dal, istenen := range i.Dallar {
		var kurallar []struct {
			Type       string `json:"type"`
			Parameters any    `json:"parameters"`
		}
		if err := gh.Oku(ctx, "/rules/branches/"+url.PathEscape(dal)+"?per_page=100", &kurallar); err != nil {
			return nil, err
		}
		canli := nesne{}
		for _, k := range kurallar {
			if _, var_ := canli[k.Type]; var_ {
				l = append(l, fmt.Sprintf("dal %s: %s kuralı iki kez", dal, k.Type))
			}
			if k.Parameters == nil {
				k.Parameters = nesne{}
			}
			canli[k.Type] = k.Parameters
		}
		l = append(l, karsilastir("dal "+dal+": kural ", istenen, canli)...)
	}

	var y struct {
		Toplam   int     `json:"total_count"`
		Ortamlar []nesne `json:"environments"`
	}
	if err := gh.Oku(ctx, "/environments?per_page=100", &y); err != nil {
		return nil, err
	}
	if len(y.Ortamlar) != y.Toplam {
		return nil, errors.New("ortam listesi eksik")
	}
	canli := nesne{}
	for _, o := range y.Ortamlar {
		ad, _ := o["name"].(string)
		dallar := []any{}
		if o["deployment_branch_policy"] != nil {
			var p struct {
				Toplam int   `json:"total_count"`
				Dallar []any `json:"branch_policies"`
			}
			if err := gh.Oku(ctx, "/environments/"+url.PathEscape(ad)+"/deployment-branch-policies?per_page=100", &p); err != nil {
				return nil, err
			}
			if len(p.Dallar) != p.Toplam {
				return nil, errors.New("ortamın dal listesi eksik")
			}
			dallar = p.Dallar
		}
		o["dallar"] = dallar
		canli[ad] = o
		if !onaylayicilarTaniniyor(o) {
			l = append(l, "ortam "+ad+": onaylayıcı ajanın listesinde değil")
		}
	}
	istenen := nesne{}
	for ad, o := range i.Ortamlar {
		istenen[ad] = o
		if c, var_ := canli[ad].(nesne); var_ {
			for _, alan := range slices.Sorted(maps.Keys(o)) {
				if !icerir(o[alan], c[alan]) {
					l = append(l, fmt.Sprintf("ortam %s: %s farklı", ad, alan))
				}
			}
			canli[ad] = o // alanları karşılaştırıldı
		}
	}
	return append(l, karsilastir("ortam ", istenen, canli)...), nil
}

// karsilastir iki listeyi adlarıyla karşılaştırır: eksik, fazla ve içeriği farklı olanlar.
func karsilastir(onek string, istenen, canli nesne) []string {
	var l []string
	for ad, i := range istenen {
		if c, var_ := canli[ad]; !var_ {
			l = append(l, onek+ad+" yok")
		} else if !icerir(i, c) {
			l = append(l, onek+ad+" farklı")
		}
	}
	for ad := range canli {
		if _, var_ := istenen[ad]; !var_ {
			l = append(l, onek+ad+" fazla")
		}
	}
	return l
}

// icerir canlının, istenende yazılı her değeri taşıdığını söyler. Canlıdaki fazla alan fark değildir; listelerin ise boyu
// da tutmalıdır, sırası önemsizdir.
func icerir(istenen, canli any) bool {
	switch i := istenen.(type) {
	case nesne:
		c, var_ := canli.(nesne)
		for k, v := range i {
			var_ = var_ && icerir(v, c[k])
		}
		return var_
	case []any:
		c, _ := canli.([]any)
		if canli == nil || len(c) != len(i) {
			return false
		}
		c = slices.Clone(c)
		for _, v := range i {
			n := slices.IndexFunc(c, func(x any) bool { return icerir(v, x) })
			if n < 0 {
				return false
			}
			c = slices.Delete(c, n, n+1)
		}
		return true
	}
	return istenen == canli
}

func onaylayicilarTaniniyor(ortam nesne) bool {
	kurallar, _ := ortam["protection_rules"].([]any)
	for _, k := range kurallar {
		kural, _ := k.(nesne)
		l, _ := kural["reviewers"].([]any)
		for _, o := range l {
			x, _ := o.(nesne)
			kisi, _ := x["reviewer"].(nesne)
			login, _ := kisi["login"].(string)
			id, _ := kisi["id"].(float64)
			if !politika.OnaylayiciMi(login, int64(id)) {
				return false
			}
		}
	}
	return true
}
