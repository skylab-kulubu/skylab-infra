package imaj

import (
	"bytes"
	"encoding/json"

	"github.com/skylab-kulubu/skylab-infra/toplu/urun"
)

// gh 2.100.0 --signer-workflow yolun başını eşler ve imajı özetten
// doğrular. Tam imzalayan ve imaj adı aynı verificationResult içinde olmalı.
// https://github.com/cli/cli/blob/v2.100.0/pkg/cmd/attestation/verify/policy.go#L149-L168
func kanitGecerli(ham []byte, u urun.Urun, kaynakSHA, ozet string) bool {
	var kayitlar []json.RawMessage
	if json.Unmarshal(ham, &kayitlar) != nil {
		return false
	}
	eslesti := false
	for _, kayit := range kayitlar {
		sonuc := nesne(nesne(kayit)["verificationResult"])
		sertifika := nesne(nesne(sonuc["signature"])["certificate"])
		bildirim := nesne(sonuc["statement"])
		var konular []json.RawMessage
		if sertifika == nil || json.Unmarshal(bildirim["subject"], &konular) != nil || len(konular) == 0 {
			return false
		}
		aday := false
		for _, konu := range konular {
			k := nesne(konu)
			ad := k.dize("name")
			ozetler := nesne(k["digest"])
			if ad == "" || len(ozetler) == 0 {
				return false
			}
			if ad == u.Imaj() {
				if aday || "sha256:"+ozetler.dize("sha256") != ozet {
					return false
				}
				aday = true
			}
		}
		if aday && bildirim.dize("predicateType") == "https://slsa.dev/provenance/v1" && sertifika.uygun(u, kaynakSHA) {
			eslesti = true
		}
	}
	return eslesti
}

// Ürün ortak iş akışını tam SHA ile çağırır. Sürüm değişebilir, ancak
// sertifikadaki iki kimlik de o imzalayanın tam commit'ini göstermeli.
// İmajını kendi akışında derleyen üründe imzalayan, kaynağın kendisidir:
// kimlikler main dalını, imzalayanın commit'i de kaynak commit'i gösterir.
func (s alanlar) uygun(u urun.Urun, kaynakSHA string) bool {
	sha := s.dize("buildSignerDigest")
	kaynakDepo := "https://github.com/" + u.Depo()
	akis := kaynakDepo + "/" + u.Hat.Imaj.Yol + "@refs/heads/main"
	kimlik := "https://github.com/" + u.Hat.Imzalayan + "@" + sha
	if u.Hat.Imzalayan == u.Depo()+"/"+u.Hat.Imaj.Yol {
		if kimlik = akis; sha != kaynakSHA {
			return false
		}
	}
	return gecerliSHA(sha) &&
		s.dize("subjectAlternativeName") == kimlik && s.dize("buildSignerURI") == kimlik &&
		s.dize("buildConfigURI") == akis &&
		s.dize("sourceRepositoryURI") == kaynakDepo && s.dize("sourceRepositoryRef") == "refs/heads/main" &&
		s.dize("sourceRepositoryDigest") == kaynakSHA && s.dize("runnerEnvironment") == "github-hosted"
}

type alanlar map[string]json.RawMessage

func (a alanlar) dize(ad string) string {
	var s string
	if json.Unmarshal(a[ad], &s) != nil {
		return ""
	}
	return s
}

// JSON'un tamamı yukarıda ayrıştırıldı. Kanıt yolundaki nesnelerde
// anahtarlar birebir ve tekil olmalı. Başka alanlar denetime katılmaz.
func nesne(ham json.RawMessage) alanlar {
	d := json.NewDecoder(bytes.NewReader(ham))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	a := alanlar{}
	for d.More() {
		t, err := d.Token()
		ad, ok := t.(string)
		var v json.RawMessage
		if err != nil || !ok || a[ad] != nil || d.Decode(&v) != nil {
			return nil
		}
		a[ad] = v
	}
	return a
}
