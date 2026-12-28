package sabitler

import (
	"regexp"
	"strings"
	"testing"
)

// Her sağlayıcının özet listesi tam olarak bir yolla doğrulanır: GPG imzası (parmak izi ve anahtar adresi) ya da
// GitHub artifact attestation (depo, iş akışı, dal, commit). İkisi birden ya da hiçbiri olursa CI'daki imza denetimi o
// sağlayıcıyı atlayabilir.
func TestSaglayiciDogrulamaYolu(t *testing.T) {
	reParmak := regexp.MustCompile(`^[0-9A-F]{40}$`)
	reOzet := regexp.MustCompile(`^[0-9a-f]{64}$`)
	reCommit := regexp.MustCompile(`^[0-9a-f]{40}$`)
	for _, s := range Saglayicilar {
		gpg := s.ImzaParmakIzi != "" || s.AnahtarAdresi != ""
		switch {
		case gpg && s.Kanit != nil:
			t.Errorf("%s: hem GPG hem kaynak kanıtı tanımlı", s.Kaynak)
		case gpg:
			if !reParmak.MatchString(s.ImzaParmakIzi) || !strings.HasPrefix(s.AnahtarAdresi, "https://") {
				t.Errorf("%s: GPG parmak izi ya da anahtar adresi geçersiz", s.Kaynak)
			}
		case s.Kanit != nil:
			k := s.Kanit
			if strings.Count(k.Depo, "/") != 1 || !strings.HasPrefix(k.IsAkisi, k.Depo+"/.github/workflows/") ||
				!strings.HasPrefix(k.Ref, "refs/heads/") || !reCommit.MatchString(k.Commit) {
				t.Errorf("%s: kaynak kanıtı tanımı geçersiz: %+v", s.Kaynak, *k)
			}
		default:
			t.Errorf("%s: özet listesini doğrulayacak yol yok", s.Kaynak)
		}
		if !strings.HasPrefix(s.OzetListesiBicimi, "https://") || !strings.HasPrefix(s.AdresBicimi, "https://") {
			t.Errorf("%s: adresler https değil", s.Kaynak)
		}
		for p, oz := range s.Ozetler {
			if !reOzet.MatchString(oz) {
				t.Errorf("%s %s: özet geçersiz", s.Kaynak, p)
			}
		}
		if s.TamAdres != "registry.opentofu.org/"+s.Kaynak {
			t.Errorf("%s: tam adres %s", s.Kaynak, s.TamAdres)
		}
	}
}

// Dokploy'a yazma ayrı bir adımla açılır. Bu test, listenin başka bir değişikliğin içinde fark edilmeden açılmasını
// önler; yazma açılırken burası da bilerek değişir.
func TestDokployYazmaKapali(t *testing.T) {
	for _, k := range Kokler {
		if len(k.DokployYazma) != 0 {
			t.Errorf("%s: yazma uçları açık: %v", k.Ad, k.DokployYazma)
		}
	}
}
