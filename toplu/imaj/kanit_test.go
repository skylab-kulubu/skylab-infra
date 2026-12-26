package imaj

import (
	"strings"
	"testing"
)

// gh 2.100.0 çıktısında kanıt ve doğrulanmış içerik yan yanadır.
// Yalnız denetlenen alanların sentetik değerlerini taşıyoruz.
const (
	sahteImzalayan   = "1111111111111111111111111111111111111111"
	sahteAkis        = "https://github.com/skylab-kulubu/e-skylab/.github/workflows/ghcr-yayin.yml@" + sahteImzalayan
	sahteKonu        = `{"name":"ghcr.io/skylab-kulubu/skymail-frontend","digest":{"sha256":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"}}`
	dogrulanmisKayit = `{"attestation":{},"verificationResult":{
		"signature":{"certificate":{
			"subjectAlternativeName":"` + sahteAkis + `",
			"buildSignerURI":"` + sahteAkis + `",
			"buildSignerDigest":"` + sahteImzalayan + `",
			"buildConfigURI":"https://github.com/skylab-kulubu/skymail-frontend/.github/workflows/ghcr.yml@refs/heads/main",
			"sourceRepositoryURI":"https://github.com/skylab-kulubu/skymail-frontend",
			"sourceRepositoryRef":"refs/heads/main",
			"sourceRepositoryDigest":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			"runnerEnvironment":"github-hosted"
		}},
		"statement":{"predicateType":"https://slsa.dev/provenance/v1","subject":[` + sahteKonu + `]}
	}}`
)

func TestDogrulanmisKayit(t *testing.T) {
	kanit := func(kayitlar ...string) string { return "[" + strings.Join(kayitlar, ",") + "]" }
	denetle := func(ham string) bool { return kanitGecerli([]byte(ham), urunu, kaynak, hedef) }
	farkliSurum := strings.ReplaceAll(dogrulanmisKayit, sahteImzalayan, strings.Repeat("2", 40))
	benzerAd := strings.ReplaceAll(dogrulanmisKayit, "ghcr-yayin.yml@", "ghcr-yayin.yml-eski@")
	for _, ham := range []string{kanit(dogrulanmisKayit), kanit(farkliSurum), kanit(dogrulanmisKayit, dogrulanmisKayit), kanit(benzerAd, dogrulanmisKayit)} {
		if !denetle(ham) {
			t.Fatal("aynı kayıttaki tam imza ve imaj kabul edilmedi")
		}
	}
	degistir := func(eski, yeni string) string { return strings.Replace(dogrulanmisKayit, eski, yeni, 1) }
	baskaAd := strings.Replace(sahteKonu, urunu.Imaj(), urunu.Imaj()+"-diger", 1)
	baskaOzet := strings.Replace(sahteKonu, hedef[7:], onceki[7:], 1)
	for ad, ham := range map[string]string{
		"boş":               "",
		"yarım":             kanit(dogrulanmisKayit)[:81],
		"dizi değil":        dogrulanmisKayit,
		"artık veri":        kanit(dogrulanmisKayit) + "[]",
		"sonuç yok":         "[]",
		"doğrulanmamış":     kanit(degistir("verificationResult", "hamSonuc")),
		"eksik kayıt":       kanit(dogrulanmisKayit, "{}"),
		"yanlış anahtar":    kanit(degistir("buildSignerURI", "buildSignerUri")),
		"çift anahtar":      kanit(degistir(`"subjectAlternativeName"`, `"subjectAlternativeName":"başka","subjectAlternativeName"`)),
		"benzer iş akışı":   kanit(benzerAd),
		"farklı sertifika":  kanit(degistir(sahteAkis, sahteAkis+"0")),
		"farklı imzalayan":  kanit(degistir(`"buildSignerURI":"`, `"buildSignerURI":"yanlış`)),
		"farklı ref":        kanit(strings.ReplaceAll(dogrulanmisKayit, "@"+sahteImzalayan, "@refs/heads/main")),
		"farklı çağıran":    kanit(degistir("workflows/ghcr.yml@", "workflows/yanlis.yml@")),
		"farklı depo":       kanit(degistir(`"sourceRepositoryURI":"`, `"sourceRepositoryURI":"diger`)),
		"farklı dal":        kanit(degistir(`"sourceRepositoryRef":"refs/heads/main"`, `"sourceRepositoryRef":"refs/heads/Main"`)),
		"farklı kaynak":     kanit(degistir(kaynak, production)),
		"yerel koşucu":      kanit(degistir("github-hosted", "self-hosted")),
		"yanlış kanıt türü": kanit(degistir("provenance/v1", "provenance/v2")),
		"yanlış imaj":       kanit(degistir(sahteKonu, baskaAd)),
		"yanlış özet":       kanit(degistir(sahteKonu, baskaOzet)),
		"kısa özet":         kanit(degistir(hedef[7:], hedef[7:19])),
		"boş konu":          kanit(degistir(sahteKonu, "")),
		"çelişkili özetler": kanit(degistir(sahteKonu, sahteKonu+","+baskaOzet)),
		"çapraz konular":    kanit(degistir(sahteKonu, baskaAd+","+baskaOzet)),
		"çapraz imzalar":    kanit(benzerAd, degistir(sahteKonu, baskaAd)),
	} {
		t.Run(ad, func(t *testing.T) {
			if denetle(ham) {
				t.Fatal("yanlış veya eksik kanıt kabul edildi")
			}
		})
	}
}
