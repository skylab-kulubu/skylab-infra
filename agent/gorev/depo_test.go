package gorev

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const depoKoku = "../../" + Dizin

// Depodaki betikler bash'te çözülür.
func TestDepoBetikleri(t *testing.T) {
	l, err := filepath.Glob(depoKoku + "/*/betik.sh")
	if err != nil || len(l) == 0 {
		t.Fatal(l, err)
	}
	for _, yol := range l {
		if b, err := exec.Command("bash", "-n", yol).CombinedOutput(); err != nil {
			t.Errorf("%s: %v %s", yol, err, b)
		}
	}
}

// Önbellek temizliği sahte bir curl ile: doğru adrese doğru istek gider, belirteç curl'ün komut satırına ve çıktıya girmez,
// tutmayan yanıt görevi düşürür.
func TestCdnOnbellekTemizligi(t *testing.T) {
	const belirtec = "deneme-belirteci"
	bolge := strings.Repeat("a1", 16)
	x, err := Oku(depoKoku, "cdn-onbellek-temizligi")
	if err != nil {
		t.Fatal(err)
	}
	for ad, d := range map[string]struct {
		bolge, curl string
		tamam       bool
	}{
		"tuttu":         {bolge, `echo '{"success": true, "errors": []}'`, true},
		"reddedildi":    {bolge, `echo '{"success":false,"errors":[{"code":10000}]}'; exit 22`, false},
		"yanıt başka":   {bolge, `echo '{"success":false}'`, false},
		"ulaşılamadı":   {bolge, `exit 28`, false},
		"bölge bozuk":   {"../" + bolge, `echo '{"success":true}'`, false},
		"bölge okunmaz": {"", `echo '{"success":true}'`, false},
	} {
		t.Run(ad, func(t *testing.T) {
			dizin, sirlar := t.TempDir(), t.TempDir()
			yaz := func(yol, metin string) {
				if err := os.WriteFile(yol, []byte(metin), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			yaz(filepath.Join(dizin, "curl"), "#!/bin/bash\nprintf '%s\\n' \"$@\" > '"+dizin+"/arg'\ncat > '"+dizin+"/girdi'\n"+d.curl+"\n")
			yaz(filepath.Join(sirlar, "cloudflare-onbellek"), belirtec)
			yaz(filepath.Join(sirlar, "cloudflare-bolge"), d.bolge)
			c := exec.Command("bash", "-euo", "pipefail", filepath.Join(depoKoku, x.Ad, "betik.sh"))
			c.Env = []string{"PATH=" + dizin + ":/usr/bin:/bin", "CREDENTIALS_DIRECTORY=" + sirlar}
			var hata bytes.Buffer
			c.Stderr = &hata
			cikti, err := c.Output()
			_, cerr := x.Degerler(strings.Split(string(cikti), "\n"))
			if (err == nil) != d.tamam || (cerr == nil) != d.tamam {
				t.Errorf("çıkış %v, çıktı %q (%v), hata %q", err, cikti, cerr, hata.String())
			}
			arg, _ := os.ReadFile(filepath.Join(dizin, "arg"))
			if strings.Contains(string(arg)+string(cikti)+hata.String(), belirtec) {
				t.Error("belirteç komut satırında ya da çıktıda")
			}
			if d.bolge != bolge {
				if len(arg) != 0 {
					t.Errorf("bozuk bölgeyle istek gitti: %s", arg)
				}
				return
			}
			girdi, _ := os.ReadFile(filepath.Join(dizin, "girdi"))
			if string(girdi) != "Authorization: Bearer "+belirtec+"\n" || !strings.Contains(string(arg), "\nhttps://api.cloudflare.com/client/v4/zones/"+bolge+"/purge_cache\n") ||
				!strings.Contains(string(arg), "\n{\"hosts\":[\"cdn.yildizskylab.com\"]}\n") {
				t.Errorf("istek:\n%s\n%s", arg, girdi)
			}
		})
	}
}
