// Package etiket toplu yayının (release train) PR etiket kapılarını denetler: hangi PR'ın
// yayına girebileceğine etiketlerden ve kimin koyduğundan karar verir (ADR 0105).
//
// Denetim saf işlevdir: PR'ın bilgisi (yazar, birleştiren, etiketler, etiket olayları, göç commit'i) girer,
// karar çıkar. GitHub'dan okuma ayrı ince katmandadır (toplu/ghpr).
//
// Kurallar:
//   - PR main'e birleşmiş olmalı (taban dalı main).
//   - yayin-engeli etiketi varsa DUR (neden PR yorumunda).
//   - yayina-hazir (G23): yazar ekip dışıysa etiketi yazar, birleştiren ekip dışıysa birleştiren koyar
//     (labeled olayının yapanı). Otomasyon hesabı (yustyy) hiçbir zaman koyamaz. İzin listesindeki botların
//     PR'ları (Dependabot; sihirbazların AUTHORS_OK'u) yazar yönünden etiket aramaz; birleştiren ekip dışıysa
//     yine birleştirenin etiketi gerekir. İzin listesinde olmayan bot yazar ve ekip dışı bot birleştiren DUR. Yazar
//     da birleştiren de ekipteyse etiket aranmaz. Yazar ve birleştiren ekip dışında ve ayrı kişilerse etiketi
//     ikisinden biri koyar (etiket bir kez konur).
//   - goc-incelendi (G6): PR göç dosyası taşıyorsa etiketi ekip listesindeki biri, göç dosyalarına dokunan son
//     commit'ten SONRA koymuş olmalı. Commit zamanı commit'in içindeki committer tarihidir: commit'i yapan
//     belirler, push zamanı değildir. Geriye tarihlenmiş bir göç commit'i etiketten sonra itilirse bu kapı onu
//     ayırt edemez; göç içeriğine bağlı güvence toplu yayının onay ekranındaki göç listesidir (yol + sha256).
//
// Etiket adları büyük/küçük harf duyarsız karşılaştırılır (GitHub'da da öyle). Etiketin kimin koyduğu olay kaydından okunur: her etiketin geçerli olayı, ardından kaldırılmamış son labeled
// olayıdır. Olay kaydının sonucu PR'ın bugünkü etiketleriyle tutmazsa (ör. etiket depodan silinip yeniden
// açılmış) DUR: kimin koyduğu bilinmeyen etikete güvenilmez.
package etiket

import (
	"bufio"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// Etiket adları (ürün depolarında aynı adlarla açılır).
const (
	YayinaHazir  = "yayina-hazir"
	YayinEngeli  = "yayin-engeli"
	GocIncelendi = "goc-incelendi"
)

// Olay türleri (GitHub issue events).
const (
	Eklendi    = "labeled"
	Kaldirildi = "unlabeled"
)

// VarsayilanBotlar: yazar yönünden etiket aramayan botlar (bugünkü sihirbazların AUTHORS_OK'u). REST API
// Dependabot'u "dependabot[bot]", gh CLI "app/dependabot" diye verir.
var VarsayilanBotlar = []string{"dependabot[bot]", "app/dependabot"}

// VarsayilanOtomasyon: yayina-hazir etiketini hiçbir zaman koyamayan otomasyon hesapları (#124/#129 olayı).
var VarsayilanOtomasyon = []string{"yustyy"}

// Olay: bir etiket olayı.
type Olay struct {
	Tur    string // Eklendi ya da Kaldirildi
	Etiket string
	Yapan  string
	Zaman  time.Time
}

// PR: kapının gördüğü PR bilgisi.
type PR struct {
	Depo        string
	No          int
	Taban       string // PR'ın birleştiği dal
	Yazar       string
	Birlestiren string
	Birlesti    bool
	// Etiketler PR'ın bugünkü etiketleri; Olaylar etiket olay kaydı (sırası önemsiz, zamana göre dizilir).
	Etiketler []string
	Olaylar   []Olay
	// Goc: PR göç dosyası ekliyor ya da değiştiriyor. GocSonCommit göç dosyalarına dokunan son commit'in zamanı.
	Goc          bool
	GocSonCommit time.Time
}

// Kurallar: ekip ve izin listeleri. Botlar ya da Otomasyon nil ise varsayılanlar kullanılır; Ekip boşsa DUR.
type Kurallar struct {
	Ekip      []string // skylab-infra ekip.liste
	Botlar    []string // yazar yönünden etiket aramayan botlar
	Otomasyon []string // yayina-hazir koyamayan hesaplar
}

// AnaDal: toplu yayının yayınladığı dal.
const AnaDal = "main"

// Koyan: bir etiketin geçerli olayı.
type Koyan struct {
	Yapan string
	Zaman time.Time
}

// Karar: Gecer false ise Nedenler DUR nedenleridir. Uyarilar yayını durdurmaz.
type Karar struct {
	Gecer    bool
	Nedenler []string
	Uyarilar []string
	// GerekenKoyanlar yayina-hazir'ı koyabilecekler (boşsa etiket gerekmez).
	GerekenKoyanlar []string
	Hazir           *Koyan
	GocInceleme     *Koyan
}

// EkipListesi ekip.liste biçimini okur: satır başına bir GitHub adı; # ile başlayan satırlar ve boş satırlar atlanır.
func EkipListesi(r io.Reader) ([]string, error) {
	var ekip []string
	sc := bufio.NewScanner(r)
	for no := 1; sc.Scan(); no++ {
		s := strings.TrimSpace(sc.Text())
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		if strings.ContainsAny(s, " \t#") {
			return nil, fmt.Errorf("ekip.liste %d. satır: tek ad beklenir", no)
		}
		ekip = append(ekip, s)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(ekip) == 0 {
		return nil, fmt.Errorf("ekip.liste boş")
	}
	return ekip, nil
}

func icinde(ad string, liste []string) bool {
	for _, l := range liste {
		if strings.EqualFold(ad, l) {
			return true
		}
	}
	return false
}

// botMu GitHub'ın bot ve uygulama hesabı adlarını tanır.
func botMu(ad string) bool {
	return strings.HasSuffix(strings.ToLower(ad), "[bot]") || strings.HasPrefix(strings.ToLower(ad), "app/")
}

// GecerliEtiketler olay kaydından her etiketin geçerli olayını çıkarır (kaldırılmış etiketler yok; anahtar küçük harf).
func GecerliEtiketler(olaylar []Olay) map[string]Koyan {
	o := append([]Olay(nil), olaylar...)
	sort.SliceStable(o, func(i, j int) bool { return o[i].Zaman.Before(o[j].Zaman) })
	g := map[string]Koyan{}
	for _, x := range o {
		switch x.Tur {
		case Eklendi:
			g[strings.ToLower(x.Etiket)] = Koyan{Yapan: x.Yapan, Zaman: x.Zaman}
		case Kaldirildi:
			delete(g, strings.ToLower(x.Etiket))
		}
	}
	return g
}

// Denetle PR'ın etiket kapılarını denetler.
func Denetle(pr PR, k Kurallar) Karar {
	var kr Karar
	dur := func(f string, a ...any) { kr.Nedenler = append(kr.Nedenler, fmt.Sprintf(f, a...)) }
	uyar := func(f string, a ...any) { kr.Uyarilar = append(kr.Uyarilar, fmt.Sprintf(f, a...)) }
	ad := fmt.Sprintf("%s#%d", pr.Depo, pr.No)

	if k.Botlar == nil {
		k.Botlar = VarsayilanBotlar
	}
	if k.Otomasyon == nil {
		k.Otomasyon = VarsayilanOtomasyon
	}
	if len(k.Ekip) == 0 {
		dur("ekip listesi boş")
	}
	switch {
	case !pr.Birlesti || pr.Birlestiren == "":
		dur("%s birleşmemiş", ad)
	case pr.Taban != AnaDal:
		dur("%s %s'e değil %q dalına birleşmiş", ad, AnaDal, pr.Taban)
	}

	gecerli := GecerliEtiketler(pr.Olaylar)
	for _, e := range []string{YayinaHazir, YayinEngeli, GocIncelendi} {
		_, olayda := gecerli[e]
		if olayda != icinde(e, pr.Etiketler) {
			dur("%s: %s etiketinin olay kaydı bugünkü etiketlerle tutmuyor (kimin koyduğu bilinmiyor)", ad, e)
			delete(gecerli, e)
		}
	}

	if _, engel := gecerli[YayinEngeli]; engel {
		dur("%s yayin-engeli etiketli: production'a gitmemeli (neden PR yorumunda)", ad)
	}

	// yayina-hazir (G23, W10).
	yazarBot := icinde(pr.Yazar, k.Botlar)
	switch {
	case pr.Yazar == "":
		dur("%s: yazar bilinmiyor", ad)
	case yazarBot:
	case botMu(pr.Yazar):
		dur("%s: yazar %s izin listesinde olmayan bir bot", ad, pr.Yazar)
	case !icinde(pr.Yazar, k.Ekip):
		kr.GerekenKoyanlar = append(kr.GerekenKoyanlar, pr.Yazar)
	}
	switch {
	case pr.Birlestiren == "" || icinde(pr.Birlestiren, k.Ekip):
	case botMu(pr.Birlestiren):
		dur("%s: birleştiren %s bir bot ve ekipte değil", ad, pr.Birlestiren)
	case !icinde(pr.Birlestiren, kr.GerekenKoyanlar):
		kr.GerekenKoyanlar = append(kr.GerekenKoyanlar, pr.Birlestiren)
	}
	hazir, hazirVar := gecerli[YayinaHazir]
	if hazirVar {
		kr.Hazir = &hazir
	}
	switch {
	case len(kr.GerekenKoyanlar) == 0:
		if hazirVar {
			uyar("%s: yazar ve birleştiren ekipte; yayina-hazir gerekmez (%s koymuş)", ad, hazir.Yapan)
		}
	case !hazirVar:
		dur("%s: başkasının işi; yayına girmeden sahibi yayina-hazir koymalı (%s)", ad, strings.Join(kr.GerekenKoyanlar, " ya da "))
	case icinde(hazir.Yapan, k.Otomasyon):
		dur("%s: yayina-hazir'ı otomasyon hesabı %s koymuş; etiketi sahibi koyar (%s)", ad, hazir.Yapan, strings.Join(kr.GerekenKoyanlar, " ya da "))
	case !icinde(hazir.Yapan, kr.GerekenKoyanlar):
		dur("%s: yayina-hazir'ı %s koymuş; etiketi sahibi koyar (%s)", ad, hazir.Yapan, strings.Join(kr.GerekenKoyanlar, " ya da "))
	}

	// goc-incelendi (G6).
	inceleme, incelemeVar := gecerli[GocIncelendi]
	if incelemeVar {
		kr.GocInceleme = &inceleme
	}
	switch {
	case !pr.Goc:
		if incelemeVar {
			uyar("%s: göç dosyası yok; goc-incelendi gerekmez", ad)
		}
	case pr.GocSonCommit.IsZero():
		dur("%s: göç dosyasının son commit'i ölçülemedi", ad)
	case !incelemeVar:
		dur("%s göç taşıyor; goc-incelendi etiketi yok (kilit ve geri dönüş incelemesi)", ad)
	case !icinde(inceleme.Yapan, k.Ekip):
		dur("%s: goc-incelendi'yi ekip dışından %s koymuş", ad, inceleme.Yapan)
	case !inceleme.Zaman.After(pr.GocSonCommit):
		dur("%s: goc-incelendi göç dosyasının son commit'inden (%s) önce konmuş; yeniden incelenmeli", ad, pr.GocSonCommit.UTC().Format(time.RFC3339))
	}

	kr.Gecer = len(kr.Nedenler) == 0
	return kr
}
