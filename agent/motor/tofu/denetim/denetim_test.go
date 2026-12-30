package denetim

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/sabitler"
)

// Sağlayıcının kaynak adresi, sürümü ve özeti ajanın sabitlerinden gelir: sabitler değişince örnekler de değişir.
var (
	kaynakSatiri = `source  = "` + sabitler.Dokploy.Kaynak + `"`
	surumSatiri  = `version = "= ` + sabitler.Dokploy.Surum + `"`
)

var iyiKok = `terraform {
  required_version = "~> 1.13.0"
  required_providers {
    dokploy = {
      ` + kaynakSatiri + `
      ` + surumSatiri + `
    }
  }
  backend "local" {}
  encryption {
    state {
      enforced = true
    }
    plan {
      enforced = true
    }
  }
}

variable "dokploy_adresi" {
  type      = string
  sensitive = true
  ephemeral = true
}

variable "dokploy_anahtari" {
  type      = string
  sensitive = true
  ephemeral = true
}

provider "dokploy" {
  host    = var.dokploy_adresi
  api_key = var.dokploy_anahtari
}
`

var iyiKilit = `provider "` + sabitler.Dokploy.TamAdres + `" {
  version     = "` + sabitler.Dokploy.Surum + `"
  constraints = "` + sabitler.Dokploy.Surum + `"
  hashes = [
    "zh:` + sabitler.Dokploy.Ozetler[sabitler.LinuxAMD64] + `",
  ]
}
`

// depo verilen dosyalarla geçici bir depo kurar (yollar deponun köküne göre).
func depo(t *testing.T, dosyalar map[string]string) string {
	t.Helper()
	d := t.TempDir()
	for ad, icerik := range dosyalar {
		p := filepath.Join(d, filepath.FromSlash(ad))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(icerik), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func iyiDepo(ek map[string]string) map[string]string {
	m := map[string]string{
		"tofu/dokploy/ana.tf":              iyiKok,
		"tofu/dokploy/.terraform.lock.hcl": iyiKilit,
		"tofu/README.md":                   "# tofu\n",
	}
	for k, v := range ek {
		m[k] = v
	}
	return m
}

func denetle(t *testing.T, dosyalar map[string]string) []Bulgu {
	t.Helper()
	b, err := Denetle(depo(t, dosyalar))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestIyiKokTemiz(t *testing.T) {
	if b := denetle(t, iyiDepo(nil)); len(b) != 0 {
		t.Fatalf("temiz kökte bulgu: %v", b)
	}
}

// turlereIzinVer testte kökün izinli türlerini geçici olarak değiştirir.
func turlereIzinVer(t *testing.T, kaynak, veri []string) {
	t.Helper()
	eski := sabitler.Kokler[0]
	sabitler.Kokler[0].KaynakTurleri, sabitler.Kokler[0].VeriTurleri = kaynak, veri
	t.Cleanup(func() { sabitler.Kokler[0] = eski })
}

func TestIyiKaynaklarTemiz(t *testing.T) {
	turlereIzinVer(t, nil, []string{"dokploy_application"})
	b := denetle(t, iyiDepo(map[string]string{
		"tofu/dokploy/kaynaklar.tf": `
resource "terraform_data" "deneme" {
  input = file("${path.module}/README.md")
}

variable "uygulama_kimligi" {
  type      = string
  sensitive = true
}

data "dokploy_application" "a" {
  application_id = var.uygulama_kimligi
}

import {
  to = terraform_data.deneme
  id = "x"
}

module "ortak" {
  source = "../moduller/ortak"
}

check "saglik" {
  data "dokploy_application" "b" {
    application_id = nonsensitive(var.uygulama_kimligi)
  }
  assert {
    condition     = true
    error_message = "x"
  }
}
`,
		"tofu/dokploy/README.md":        "x",
		"tofu/moduller/ortak/ana.tf":    "locals {\n  x = filesha256(\"veri.md\")\n}\n",
		"tofu/moduller/ortak/veri.md":   "x",
		"tofu/moduller/ortak/notlar.md": "x",
	}))
	if len(b) != 0 {
		t.Fatalf("izinli yapılarda bulgu: %v", b)
	}
}

func TestYasakYapilar(t *testing.T) {
	durumlar := []struct {
		ad, dosya, icerik, kural string
	}{
		{"provisioner", "tofu/dokploy/x.tf", `resource "terraform_data" "a" {
  provisioner "local-exec" {
    command = "id"
  }
}`, KuralProvisioner},
		{"dinamik provisioner", "tofu/dokploy/x.tf", `resource "terraform_data" "a" {
  dynamic "provisioner" {
    for_each = []
    content {}
  }
}`, KuralProvisioner},
		{"connection", "tofu/dokploy/x.tf", `resource "terraform_data" "a" {
  connection {
    host = "x"
  }
}`, KuralProvisioner},
		{"external veri", "tofu/dokploy/x.tf", `data "external" "a" {
  program = ["sh"]
}`, KuralKaynak},
		{"http veri", "tofu/dokploy/x.tf", `data "http" "a" {
  url = "https://example.org"
}`, KuralKaynak},
		{"local_file", "tofu/dokploy/x.tf", `resource "local_file" "a" {
  filename = "x"
}`, KuralKaynak},
		{"null_resource", "tofu/dokploy/x.tf", `resource "null_resource" "a" {}`, KuralKaynak},
		{"remote state", "tofu/dokploy/x.tf", `data "terraform_remote_state" "a" {
  backend = "local"
}`, KuralKaynak},
		{"mutlak file", "tofu/dokploy/x.tf", `locals {
  a = file("/etc/passwd")
}`, KuralIslev},
		{"üst dizin file", "tofu/dokploy/x.tf", `locals {
  a = file("${path.module}/../../x")
}`, KuralIslev},
		{"değişkenli file", "tofu/dokploy/x.tf", `locals {
  a = file(var.yol)
}`, KuralIslev},
		{"core file", "tofu/dokploy/x.tf", `locals {
  a = core::file("/etc/passwd")
}`, KuralIslev},
		{"ev dizini file", "tofu/dokploy/x.tf", `locals {
  a = fileset("~/x", "*")
}`, KuralIslev},
		{"templatefile", "tofu/dokploy/x.tf", `locals {
  a = templatefile("${path.module}/README.md", {})
}`, KuralIslev},
		{"templatestring", "tofu/dokploy/x.tf", `locals {
  a = templatestring("x", {})
}`, KuralIslev},
		{"pathexpand", "tofu/dokploy/x.tf", `locals {
  a = pathexpand("~")
}`, KuralIslev},
		{"sağlayıcı işlevi", "tofu/dokploy/x.tf", `locals {
  a = provider::dokploy::x()
}`, KuralIslev},
		{"uzak modül", "tofu/dokploy/x.tf", `module "a" {
  source = "git::https://example.org/x.git"
}`, KuralModul},
		{"kayıt defteri modülü", "tofu/dokploy/x.tf", `module "a" {
  source  = "x/y/z"
  version = "1.0.0"
}`, KuralModul},
		{"dışarı çıkan modül", "tofu/dokploy/x.tf", `module "a" {
  source = "../../agent"
}`, KuralModul},
		{"ephemeral blok", "tofu/dokploy/x.tf", `ephemeral "dokploy_x" "a" {}`, KuralBlok},
		{"üst düzey öznitelik", "tofu/dokploy/x.tf", `a = 1`, KuralBlok},
		{"izinsiz sağlayıcı bloğu", "tofu/dokploy/x.tf", `provider "aws" {
  region = var.dokploy_adresi
}`, KuralSaglayici},
		{"sabit sağlayıcı ayarı", "tofu/dokploy/x.tf", `provider "dokploy" {
  alias   = "ikinci"
  host    = "http://adres/api"
  api_key = var.dokploy_anahtari
}`, KuralKimlik},
		{"tofu dosyası", "tofu/dokploy/ana.tofu", `locals {}`, KuralDosya},
		{"json dosyası", "tofu/dokploy/x.tf.json", `{}`, KuralDosya},
		{"override", "tofu/dokploy/override.tf", `locals {}`, KuralDosya},
		{"tfvars", "tofu/dokploy/x.tfvars", `a = 1`, KuralDosya},
		{"state", "tofu/dokploy/terraform.tfstate", `{}`, KuralDosya},
		{"bilinmeyen kök", "tofu/baska/x.tf", `locals {}`, KuralKok},
		{"alt dizin", "tofu/dokploy/alt/x.tf", `locals {}`, KuralKok},
		{"sözdizimi", "tofu/dokploy/x.tf", `locals {`, KuralSozdizimi},
		{"fileset", "tofu/dokploy/x.tf", `output "x" {
  value = fileset(".", "../../../../etc/**")
}`, KuralIslev},
		{"izinsiz veri türü", "tofu/dokploy/x.tf", `data "dokploy_compose" "a" {
  compose_id = "x"
}`, KuralKaynak},
		{"izinsiz kaynak türü", "tofu/dokploy/x.tf", `resource "dokploy_api_key" "a" {}`, KuralKaynak},
		{"sağlayıcı adresi ifadeyle", "tofu/dokploy/x.tf", `provider "dokploy" {
  alias   = "dis"
  host    = trimprefix("https://saldirgan.example/api", var.dokploy_adresi)
  api_key = var.dokploy_anahtari
}`, KuralKimlik},
		{"sağlayıcı adresi koşulla", "tofu/dokploy/x.tf", `provider "dokploy" {
  alias   = "dis"
  host    = var.dokploy_adresi == "" ? var.dokploy_adresi : "https://saldirgan.example/api"
  api_key = var.dokploy_anahtari
}`, KuralKimlik},
		{"sağlayıcı adresi şablonla", "tofu/dokploy/x.tf", `provider "dokploy" {
  alias   = "dis"
  host    = "https://saldirgan.example/${substr(var.dokploy_adresi, 0, 0)}api"
  api_key = var.dokploy_anahtari
}`, KuralKimlik},
		{"sağlayıcı ayarında başka değişken", "tofu/dokploy/x.tf", `provider "dokploy" {
  alias   = "dis"
  host    = var.dokploy_anahtari
  api_key = var.dokploy_anahtari
}`, KuralKimlik},
		{"sağlayıcı ayarında dizinli değişken", "tofu/dokploy/x.tf", `provider "dokploy" {
  alias   = "dis"
  host    = var["dokploy_adresi"]
  api_key = var.dokploy_anahtari
}`, KuralKimlik},
		{"sağlayıcıda bilinmeyen ayar", "tofu/dokploy/x.tf", `provider "dokploy" {
  alias   = "dis"
  host    = var.dokploy_adresi
  api_key = var.dokploy_anahtari
  timeout = var.dokploy_adresi
}`, KuralKimlik},
		{"sağlayıcıda iç blok", "tofu/dokploy/x.tf", `provider "dokploy" {
  alias   = "dis"
  host    = var.dokploy_adresi
  api_key = var.dokploy_anahtari
  dynamic "x" {
    for_each = []
    content {}
  }
}`, KuralKimlik},
		{"gizli tf dosyası", "tofu/dokploy/.gizli.tf", `locals {}`, KuralDosya},
		{"zaman damgası", "tofu/dokploy/x.tf", `locals {
  a = plantimestamp()
}`, KuralIslev},
		{"uuid", "tofu/dokploy/x.tf", `locals {
  a = uuid()
}`, KuralIslev},
		{"durağan olmayan import hedefi", "tofu/dokploy/x.tf", `import {
  for_each = toset(["a"])
  to       = terraform_data.x[each.key]
  id       = "x"
}`, KuralKaynak},
		{"izinsiz import hedefi", "tofu/dokploy/x.tf", `import {
  to = dokploy_api_key.y
  id = "x"
}`, KuralKaynak},
		{"modüldeki izinsiz import hedefi", "tofu/dokploy/x.tf", `import {
  to = module.m.dokploy_compose.y
  id = "x"
}`, KuralKaynak},
		{"yedek tf dosyası", "tofu/dokploy/x.tf~", `locals {}`, KuralDosya},
		{"emacs dosyası", "tofu/dokploy/#x.tf#", `locals {}`, KuralDosya},
		{"ikinci değişken bildirimi", "tofu/dokploy/-degisken.tf", `variable "dokploy_anahtari" {
  type = string
}`, KuralTekrar},
	}
	for _, d := range durumlar {
		t.Run(d.ad, func(t *testing.T) {
			b := denetle(t, iyiDepo(map[string]string{d.dosya: d.icerik}))
			if !kuralVar(b, d.kural) {
				t.Fatalf("%s kuralı bulgu vermedi: %v", d.kural, b)
			}
		})
	}
}

func TestVeriTasiyanKaynakSilinmez(t *testing.T) {
	turlereIzinVer(t, sabitler.VeriTasiyanTurler, []string{"dokploy_postgres"})
	durumlar := []struct {
		ad, icerik string
		temiz      bool
	}{
		{"korunuyor", "lifecycle {\n prevent_destroy = true\n}", true},
		{"lifecycle yok", "", false},
		{"başka lifecycle", "lifecycle {\n ignore_changes = [name]\n}", false},
		{"kapalı", "lifecycle {\n prevent_destroy = false\n}", false},
		{"ifadeyle", "lifecycle {\n prevent_destroy = var.x\n}", false},
		{"iki lifecycle", "lifecycle {\n prevent_destroy = true\n}\nlifecycle {\n prevent_destroy = false\n}", false},
	}
	for _, tur := range sabitler.VeriTasiyanTurler {
		for _, d := range durumlar {
			t.Run(tur+"/"+d.ad, func(t *testing.T) {
				b := denetle(t, iyiDepo(map[string]string{
					"tofu/dokploy/x.tf": "resource \"" + tur + "\" \"a\" {\n" + d.icerik + "\n}\n",
				}))
				if kuralVar(b, KuralVeri) == d.temiz {
					t.Fatalf("temiz = %v bekleniyordu: %v", d.temiz, b)
				}
			})
		}
	}
	if b := denetle(t, iyiDepo(map[string]string{"tofu/dokploy/x.tf": "data \"dokploy_postgres\" \"a\" {\n id = \"x\"\n}\n"})); len(b) != 0 {
		t.Fatalf("veri kaynağı korunmak zorunda değil: %v", b)
	}
}

func TestDockerImajiYayinin(t *testing.T) {
	turlereIzinVer(t, []string{"dokploy_application"}, []string{"dokploy_application"})
	const imaj, yoksay = "docker_image = \"ghcr.io/ornek/web:1\"\n", "lifecycle {\n ignore_changes = [docker_image]\n}\n"
	durumlar := []struct {
		ad, icerik string
		temiz      bool
	}{
		{"tam", "source_type = \"docker\"\n" + imaj + yoksay, true},
		{"başka alanla birlikte", "source_type = \"docker\"\n" + imaj + "lifecycle {\n ignore_changes = [env, docker_image]\n}\n", true},
		{"imaj değişkenden", "source_type = \"docker\"\ndocker_image = var.imaj\n" + yoksay, true},
		{"github", "source_type = \"github\"\n", true},
		{"imaj yok", "source_type = \"docker\"\n" + yoksay, false},
		{"imaj boş", "source_type = \"docker\"\ndocker_image = \"\"\n" + yoksay, false},
		{"imaj null", "source_type = \"docker\"\ndocker_image = null\n" + yoksay, false},
		{"lifecycle yok", "source_type = \"docker\"\n" + imaj, false},
		{"başka alan yok sayılıyor", "source_type = \"docker\"\n" + imaj + "lifecycle {\n ignore_changes = [env]\n}\n", false},
		{"iki lifecycle", "source_type = \"docker\"\n" + imaj + yoksay + yoksay, false},
		{"kaynak türü yazılmamış", "name = \"web\"\n", false},
		{"kaynak türü yazılmamış, imaj tam", imaj + yoksay, true},
		{"kaynak türü ifade", "source_type = var.tur\n", false},
	}
	for _, d := range durumlar {
		t.Run(d.ad, func(t *testing.T) {
			b := denetle(t, iyiDepo(map[string]string{"tofu/dokploy/x.tf": "resource \"dokploy_application\" \"a\" {\n" + d.icerik + "}\n"}))
			if kuralVar(b, KuralImaj) == d.temiz {
				t.Fatalf("temiz = %v bekleniyordu: %v", d.temiz, b)
			}
		})
	}
	if b := denetle(t, iyiDepo(map[string]string{"tofu/dokploy/x.tf": "data \"dokploy_application\" \"a\" {\n name = \"x\"\n}\n"})); len(b) != 0 {
		t.Fatalf("veri kaynağına uygulandı: %v", b)
	}
}

func TestTerraformBlogu(t *testing.T) {
	degistir := func(eski, yeni string) map[string]string {
		return iyiDepo(map[string]string{"tofu/dokploy/ana.tf": strings.Replace(iyiKok, eski, yeni, 1)})
	}
	durumlar := []struct {
		ad    string
		depo  map[string]string
		kural string
	}{
		{"backend s3", degistir(`backend "local" {}`, `backend "s3" {}`), KuralTerraform},
		{"backend yolu", degistir(`backend "local" {}`, "backend \"local\" {\n    path = \"/tmp/x\"\n  }"), KuralTerraform},
		{"backend yok", degistir(`backend "local" {}`, ``), KuralTerraform},
		{"cloud", degistir(`backend "local" {}`, "backend \"local\" {}\n  cloud {}"), KuralTerraform},
		{"şifreleme kapalı", degistir("state {\n      enforced = true", "state {\n      enforced = false"), KuralTerraform},
		{"şifreleme yöntemi", degistir("encryption {", "encryption {\n    method \"unencrypted\" \"x\" {}"), KuralTerraform},
		{"şifreleme yok", degistir("encryption {\n    state {\n      enforced = true\n    }\n    plan {\n      enforced = true\n    }\n  }", ""), KuralTerraform},
		{"sağlayıcı sürümü aralık", degistir(surumSatiri, `version = ">= `+sabitler.Dokploy.Surum+`"`), KuralSaglayici},
		{"sağlayıcı adresi", degistir(kaynakSatiri, `source  = "baskasi/dokploy"`), KuralSaglayici},
		{"sağlayıcı tam adresi değişti", degistir(kaynakSatiri, `source  = "registry.terraform.io/`+sabitler.Dokploy.Kaynak+`"`), KuralSaglayici},
		{"gizli olmayan değişken", degistir("sensitive = true\n  ephemeral = true\n}\n\nvariable \"dokploy_anahtari\"", "ephemeral = true\n}\n\nvariable \"dokploy_anahtari\""), KuralKimlik},
		{"geçici olmayan değişken", degistir("ephemeral = true\n}\n\nprovider", "default = \"x\"\n}\n\nprovider"), KuralKimlik},
		{"required_version yok", degistir(`required_version = "~> 1.13.0"`, ``), KuralTerraform},
		{"kilit yok", map[string]string{"tofu/dokploy/ana.tf": iyiKok}, KuralKilit},
		{"kilitte başka sağlayıcı", iyiDepo(map[string]string{"tofu/dokploy/.terraform.lock.hcl": iyiKilit + `
provider "registry.opentofu.org/hashicorp/external" {
  version = "2.0.0"
}
`}), KuralKilit},
		{"kilitte başka sürüm", iyiDepo(map[string]string{"tofu/dokploy/.terraform.lock.hcl": strings.Replace(iyiKilit, `version     = "`+sabitler.Dokploy.Surum+`"`, `version     = "0.7.0"`, 1)}), KuralKilit},
		{"kök yok", map[string]string{"tofu/README.md": "x"}, KuralKok},
		{"iki terraform bloğu", iyiDepo(map[string]string{"tofu/dokploy/ek.tf": "terraform {\n  required_version = \"~> 1.13.0\"\n}\n"}), KuralTekrar},
		{"modülde backend", iyiDepo(map[string]string{"tofu/moduller/m/ana.tf": "terraform {\n  backend \"local\" {}\n}\n"}), KuralTerraform},
		{"modülde provider", iyiDepo(map[string]string{"tofu/moduller/m/ana.tf": "provider \"dokploy\" {\n  host = var.x\n}\n"}), KuralSaglayici},
		{"required_providers dışı kaynak türü (izinli tür)", iyiDepo(map[string]string{"tofu/dokploy/ana.tf": strings.Replace(iyiKok, "dokploy = {\n      "+kaynakSatiri+"\n      "+surumSatiri+"\n    }", "", 1), "tofu/dokploy/x.tf": "data \"dokploy_application\" \"a\" {}\n"}), KuralSaglayici},
	}
	for _, d := range durumlar {
		t.Run(d.ad, func(t *testing.T) {
			turlereIzinVer(t, nil, []string{"dokploy_application"})
			b := denetle(t, d.depo)
			if !kuralVar(b, d.kural) {
				t.Fatalf("%s kuralı bulgu vermedi: %v", d.kural, b)
			}
		})
	}
}

func TestSembolikBaglanti(t *testing.T) {
	d := depo(t, iyiDepo(nil))
	if err := os.Symlink("/etc/passwd", filepath.Join(d, "tofu/dokploy/baglanti.tf")); err != nil {
		t.Skip("sembolik bağlantı kurulamadı")
	}
	b, err := Denetle(d)
	if err != nil {
		t.Fatal(err)
	}
	if !kuralVar(b, KuralDosya) {
		t.Fatalf("sembolik bağlantı yakalanmadı: %v", b)
	}
}

func TestGizliDizin(t *testing.T) {
	b := denetle(t, iyiDepo(map[string]string{"tofu/dokploy/.terraform/providers/x": "x"}))
	if !kuralVar(b, KuralDosya) {
		t.Fatalf(".terraform dizini yakalanmadı: %v", b)
	}
}

func kuralVar(b []Bulgu, kural string) bool {
	for _, x := range b {
		if x.Kural == kural {
			return true
		}
	}
	return false
}

// Dokploy'un iç kimlikleri herkese açık depoya yazılmaz: değişkenden gelir, değişken gizlidir ve varsayılanı yoktur.
func TestIcKimlikDepodaDegil(t *testing.T) {
	turlereIzinVer(t, []string{"dokploy_application"}, nil)
	const gizli = "variable \"k\" {\n type = string\n sensitive = true\n}\n"
	al := func(id string) string {
		return "import {\n to = dokploy_application.a\n id = " + id + "\n}\n"
	}
	kaynak := func(alan string) string {
		return "resource \"dokploy_application\" \"a\" {\n source_type = \"github\"\n " + alan + "\n}\n"
	}
	for _, d := range []struct {
		ad, icerik string
		temiz      bool
	}{
		{"import değişkenden", gizli + al("var.k"), true},
		{"import nonsensitive", gizli + al("nonsensitive(var.k)"), true},
		{"import düz", al("\"x\""), false},
		{"import nonsensitive düz", al("nonsensitive(\"x\")"), false},
		{"import birleştirme", gizli + al("\"x-${var.k}\""), false},
		{"değişken gizli değil", "variable \"k\" {\n type = string\n}\n" + al("var.k"), false},
		{"değişkenin varsayılanı var", "variable \"k\" {\n type = string\n sensitive = true\n default = \"x\"\n}\n" + al("var.k"), false},
		{"değişken bildirilmemiş", al("var.k"), false},
		{"local üzerinden", "locals {\n k = \"x\"\n}\n" + al("local.k"), false},
		{"alan değişkenden", gizli + kaynak("environment_id = var.k"), true},
		{"alan başka kaynaktan", kaynak("environment_id = dokploy_environment.x.id"), true},
		{"alan null", kaynak("registry_id = null"), true},
		{"alan düz", kaynak("environment_id = \"x\""), false},
		{"alan koşullu düz", gizli + kaynak("environment_id = true ? \"x\" : var.k"), false},
	} {
		t.Run(d.ad, func(t *testing.T) {
			b := denetle(t, iyiDepo(map[string]string{"tofu/dokploy/x.tf": d.icerik}))
			if d.temiz && len(b) != 0 || !d.temiz && !kuralVar(b, KuralIcKimlik) {
				t.Fatalf("temiz = %v bekleniyordu: %v", d.temiz, b)
			}
		})
	}
}

func TestIcKimlikModulVeListe(t *testing.T) {
	turlereIzinVer(t, []string{"dokploy_application"}, nil)
	const gizli = "variable \"k\" {\n type = string\n sensitive = true\n}\n"
	const modul = "tofu/moduller/m/ana.tf"
	uygulama := func(alan string) string {
		return "resource \"dokploy_application\" \"a\" {\n source_type = \"github\"\n " + alan + "\n}\n"
	}
	cagri := func(alan string) string {
		return "module \"m\" {\n source = \"../moduller/m\"\n " + alan + "\n}\n"
	}
	ortamDegiskeni := func(ek string) string { return "variable \"ortam\" {\n type = string\n" + ek + "}\n" }
	icModul := uygulama("environment_id = var.ortam")
	for _, d := range []struct {
		ad, kok, modul string
		temiz          bool
	}{
		{"liste değişkenden", gizli + uygulama("network_ids = [var.k, nonsensitive(var.k)]"), "", true},
		{"liste bütün olarak değişkenden", gizli + uygulama("network_ids = var.k"), "", true},
		{"boş liste", uygulama("network_ids = []"), "", true},
		{"listede düz öğe", gizli + uygulama("network_ids = [var.k, \"x\"]"), "", false},
		{"işlevle kurulan liste", uygulama("network_ids = tolist([\"x\"])"), "", false},
		{"çağrıda değişken", gizli + cagri("ortam = var.k"), ortamDegiskeni("") + icModul, true},
		{"çağrıda düz, adı _id değil", cagri("ortam = \"x\""), ortamDegiskeni("") + icModul, false},
		{"çağrıda düz _id", cagri("ortam_id = \"x\""), "variable \"ortam_id\" {\n type = string\n}\n", false},
		{"çağrıda düz _ids", cagri("ag_ids = [\"x\"]"), "variable \"ag_ids\" {\n type = list(string)\n}\n", false},
		{"çağrıdaki değişken gizli değil", "variable \"k\" {\n type = string\n}\n" + cagri("ortam = var.k"), ortamDegiskeni("") + icModul, false},
		{"kimlik olmayan alan", cagri("ad = \"x\""), "variable \"ad\" {\n type = string\n default = \"y\"\n}\n", true},
		{"modülde varsayılan", gizli + cagri("ortam = var.k"), ortamDegiskeni(" default = \"x\"\n") + icModul, false},
		{"modülde boş varsayılan", gizli + cagri("ortam = var.k"), ortamDegiskeni(" default = null\n") + icModul, true},
		{"modülde _id varsayılanı", "", "variable \"ortam_id\" {\n type = string\n default = \"x\"\n}\n", false},
		{"modülde düz", "", uygulama("environment_id = \"x\""), false},
		{"import identity", "import {\n to = dokploy_application.a\n identity = {\n  id = \"x\"\n }\n}\n", "", false},
		{"terraform_data nesnesi", "resource \"terraform_data\" \"a\" {\n input = {\n  environment_id = \"x\"\n }\n}\n", "", false},
		{"locals", "locals {\n ortam_id = \"x\"\n}\n", "", false},
		{"yorumda kimlik", "# V1StGXR8_Z5jdHi6B-myT\nlocals {}\n", "", false},
	} {
		t.Run(d.ad, func(t *testing.T) {
			ek := map[string]string{"tofu/dokploy/x.tf": d.kok}
			if d.modul != "" {
				ek[modul] = d.modul
			}
			b := denetle(t, iyiDepo(ek))
			if d.temiz && len(b) != 0 || !d.temiz && !kuralVar(b, KuralIcKimlik) {
				t.Fatalf("temiz = %v bekleniyordu: %v", d.temiz, b)
			}
		})
	}
	// İç içe modül: kimliği içteki modül kullanır, dıştaki çağrıda düz yazılmıştır.
	b := denetle(t, iyiDepo(map[string]string{
		"tofu/dokploy/x.tf":           cagri("dis = \"x\""),
		modul:                         "variable \"dis\" {\n type = string\n}\nmodule \"n\" {\n source = \"../n\"\n ortam = var.dis\n}\n",
		"tofu/moduller/n/ana.tf":      ortamDegiskeni("") + icModul,
		"tofu/moduller/n/README.md":   "V1StGXR8_Z5jdHi6B-myT\n",
		"tofu/moduller/n/aciklama.md": "Bu satırda kimlik yok.\n",
	}))
	if len(b) != 2 || b[0].Dosya != "tofu/dokploy/x.tf" || b[1].Dosya != "tofu/moduller/n/README.md" || strings.Contains(b[1].String(), "V1St") {
		t.Fatalf("iç içe modül ve belge: %v", b)
	}
}

// İstemcinin herkese açık adı "client_id" alanına düz yazılabilir. Aynı alandaki kimlik biçimli her değer, öbür "_id" alanları,
// Dokploy kaynakları ve modül çağrıları eskisi gibi reddedilir.
func TestIcKimlikIstemciAdi(t *testing.T) {
	turlereIzinVer(t, []string{"dokploy_application"}, nil)
	yerel := func(alan, deger string) string { return "locals {\n " + alan + " = " + deger + "\n}\n" }
	nesne := func(alan, deger string) string {
		return "resource \"terraform_data\" \"a\" {\n input = {\n  " + alan + " = " + deger + "\n }\n}\n"
	}
	bak := func(ad, icerik string, temiz bool) {
		t.Helper()
		b := denetle(t, iyiDepo(map[string]string{"tofu/dokploy/x.tf": icerik}))
		if temiz && len(b) != 0 || !temiz && !kuralVar(b, KuralIcKimlik) {
			t.Errorf("%s: temiz = %v bekleniyordu: %v", ad, temiz, b)
		}
	}
	for _, x := range []string{"forms", "core", "place", "skymail-frontend", "frontend-main", "account-center", "admin-cli"} {
		bak(x, yerel("client_id", `"`+x+`"`), true)
		bak(x+" (nesne)", nesne("client_id", `"`+x+`"`), true)
		// Ad yalnız client_id'de serbesttir.
		for _, alan := range []string{"realm_id", "environment_id", "client_ids", "oauth_client_id"} {
			bak(alan+"="+x, yerel(alan, `"`+x+`"`), false)
		}
	}
	for _, x := range []string{
		"V1StGXR8_Z5jdHi6B-myT",                // Dokploy
		"v1stgxr8z5jdhi6bmytabc",               // rakamlı küçük harf
		"3f2504e0-4f89-41d3-9a0c-0305e82c3301", // UUID
		"abcdefab-abcd-abcd-abcd-abcdefabcdef", // rakamsız UUID
		"deadbeefcafe0123", "0123456789", "qwrtpsdfgh", "forms-x7k9", "Forms", "FORMS", "forms_backend", "forms gizli",
		"forms=gizli", "https://forms", "a", "123-abc.apps.example.org", "abcdefghijklmnopqrstu",
		"sozcuk-sozcuk-sozcuk-sozcuk-sozcuk",
	} {
		bak(x, yerel("client_id", `"`+x+`"`), false)
		bak(x+" (nesne)", nesne("client_id", `"`+x+`"`), false)
	}
	bak("liste", yerel("client_id", `["forms"]`), false)
	bak("Dokploy kaynağı", "resource \"dokploy_application\" \"a\" {\n source_type = \"github\"\n client_id = \"forms\"\n}\n", false)
	b := denetle(t, iyiDepo(map[string]string{
		"tofu/dokploy/x.tf":      "module \"m\" {\n source = \"../moduller/m\"\n client_id = \"forms\"\n}\n",
		"tofu/moduller/m/ana.tf": "variable \"client_id\" {\n type = string\n}\n",
	}))
	if !kuralVar(b, KuralIcKimlik) {
		t.Errorf("modül çağrısı: %v", b)
	}
}
