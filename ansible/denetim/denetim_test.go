package denetim

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const gorevDosyasi = "roller/deneme/tasks/main.yml"

// sablonGorevi, kurallara uyan bir şablon görevidir; vakalar bunu bozar.
const sablonGorevi = `- name: Dosya konur
  ansible.builtin.template:
    src: a.yml.j2
    dest: /etc/dokploy/traefik/dynamic/a.yml
    owner: root
    mode: "0644"
`

// kur deponun gerçek ansible/ dizinini kopyalar ve üzerine verilen dosyaları yazar.
func kur(t *testing.T, dosyalar map[string]string) string {
	t.Helper()
	depo := t.TempDir()
	if err := os.CopyFS(filepath.Join(depo, dizin), os.DirFS("..")); err != nil {
		t.Fatal(err)
	}
	for ad, icerik := range dosyalar {
		p := filepath.Join(depo, dizin, filepath.FromSlash(ad))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(icerik), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return depo
}

func denetle(t *testing.T, depo string) []Bulgu {
	t.Helper()
	b, err := Denetle(depo)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDepoKurallaraUyar(t *testing.T) {
	for _, b := range denetle(t, filepath.Join("..", "..")) {
		t.Error(b)
	}
}

func TestIzinliYazim(t *testing.T) {
	vakalar := map[string]map[string]string{
		"şablon görevi": {gorevDosyasi: sablonGorevi, "roller/deneme/templates/a.yml.j2": "a: {{ b }}\n"},
		"depo dışı değer no_log ile": {
			gorevDosyasi:                       sablonGorevi + "  no_log: true\n",
			"roller/deneme/templates/a.yml.j2": "a: {{ depo_disi.araliklar }}\n"},
		"yolda basename'li değişken": {
			gorevDosyasi:                       strings.Replace(sablonGorevi, "/etc/dokploy/traefik/dynamic/a.yml", `"/etc/dokploy/traefik/dynamic/{{ item.ad | basename }}"`, 1),
			"roller/deneme/templates/a.yml.j2": "a: 1\n"},
		"üyelik sorusu no_log istemez": {gorevDosyasi: "- name: Ad var mı\n  ansible.builtin.assert:\n    that: item in depo_disi\n"},
		"belge adresi, döngü, yerel geliştirme kökeni": {"envanter/group_vars/all/a.yml": "a:\n  - 192.0.2.0/24\n" +
			"  - 2001:db8::/32\n  - 127.0.0.1\n  - ^http://(localhost|127\\.0\\.0\\.1)(:[0-9]{1,5})?$\n  - https://yildizskylab.com\n"},
	}
	for ad, dosyalar := range vakalar {
		t.Run(ad, func(t *testing.T) {
			for _, b := range denetle(t, kur(t, dosyalar)) {
				t.Error(b)
			}
		})
	}
}

func TestYasaklar(t *testing.T) {
	gorev := func(s string) map[string]string {
		return map[string]string{gorevDosyasi: s, "roller/deneme/templates/a.yml.j2": "a: 1\n"}
	}
	sablon := func(s string) map[string]string {
		return map[string]string{gorevDosyasi: sablonGorevi, "roller/deneme/templates/a.yml.j2": s}
	}
	deger := func(s string) map[string]string {
		return map[string]string{"envanter/group_vars/all/a.yml": s}
	}
	traefik := func(s string) map[string]string {
		return map[string]string{"roller/traefik/templates/a.yml.j2": s}
	}
	birim := func(s string) map[string]string {
		return map[string]string{"roller/birimler/templates/skylab-x.service.j2": s}
	}
	birimGorevi := func(src, dest string) map[string]string {
		return map[string]string{gorevDosyasi: strings.NewReplacer("a.yml.j2", src, "/etc/dokploy/traefik/dynamic/a.yml", dest).Replace(sablonGorevi),
			"roller/deneme/templates/" + src: "a\n"}
	}
	vakalar := []struct {
		ad, kural string
		dosyalar  map[string]string
	}{
		{"depoda host_vars", KuralDosya, map[string]string{"envanter/host_vars/sunucu.yml": "a: 1\n"}},
		{"makine adıyla grup değişkeni (Ansible yüklemez)", KuralDosya, map[string]string{"envanter/group_vars/sunucu/a.yml": "a: 1\n"}},
		{"eklenti", KuralDosya, map[string]string{"roller/deneme/library/x.py": "\n"}},
		{"rol bağımlılığı", KuralDosya, map[string]string{"roller/deneme/meta/main.yml": "a: 1\n"}},
		{"ansible.cfg'ye ek ayar", KuralAyar, map[string]string{"ansible.cfg": "[defaults]\nvault_password_file = x.sh\n"}},
		{"envanterde başka makine", KuralAyar, map[string]string{"envanter/sunucu.yml": "all:\n  hosts:\n    baska: {ansible_connection: ssh}\n"}},
		{"oyunda pre_tasks", KuralAnahtar, map[string]string{"sunucu.yml": "- name: A\n  hosts: sunucu\n  gather_facts: false\n  roles: []\n  pre_tasks: []\n"}},
		{"oyun başka makinede", KuralAyar, map[string]string{"sunucu.yml": "- name: A\n  hosts: all\n  gather_facts: false\n  roles: []\n"}},

		{"command", KuralModul, gorev("- name: A\n  ansible.builtin.command:\n    cmd: id\n")},
		{"kısa adlı modül", KuralAnahtar, gorev("- name: A\n  shell: id\n")},
		{"satır içi bağımsız değişken", KuralAnahtar, gorev("- name: A\n  ansible.builtin.stat: path=/x\n")},
		{"delegate_to", KuralAnahtar, gorev(sablonGorevi + "  delegate_to: x\n")},
		{"validate komut koşar", KuralAnahtar, gorev(strings.Replace(sablonGorevi, "    owner: root", "    validate: sh %s", 1))},
		{"adsız görev", KuralAnahtar, gorev(strings.Replace(sablonGorevi, "name: Dosya konur", "when: true", 1))},
		{"başka yere yazma", KuralYol, gorev(strings.Replace(sablonGorevi, "/etc/dokploy/traefik/dynamic/a.yml", "/etc/skylab-infra/ansible/a", 1))},
		{"üst dizine çıkma", KuralYol, gorev(strings.Replace(sablonGorevi, "dynamic/a.yml", "dynamic/../a.yml", 1))},
		{"değişkenle başlayan yol", KuralYol, gorev(strings.Replace(sablonGorevi, "/etc/dokploy/traefik/dynamic/a.yml", `"{{ x }}/a.yml"`, 1))},
		{"yolda basename'siz değişken", KuralYol, gorev(strings.Replace(sablonGorevi, "/etc/dokploy/traefik/dynamic/a.yml", `"/etc/dokploy/traefik/dynamic/{{ x }}"`, 1))},
		{"şablon rolün dışından", KuralYol, gorev(strings.Replace(sablonGorevi, "a.yml.j2", "../../x.j2", 1))},
		{"başka değişken dosyası", KuralYol, gorev("- name: A\n  ansible.builtin.include_vars:\n    file: /etc/skylab-infra/ansible/x\n    name: x\n  no_log: true\n")},

		{"lookup", KuralJinja, sablon("a: {{ lookup('pipe', 'id') }}\n")},
		{"tırnakta }} ile saklanan lookup", KuralJinja, sablon("a: {{ '}}' ~ lookup('pipe', 'id') }}\n")},
		{"lookup'a başka ad", KuralJinja, sablon("{% set f = lookup %}\n")},
		{"süzgeç adı metinde", KuralJinja, sablon("a: {{ ['/x/*'] | map('fileglob') }}\n")},
		{"include", KuralJinja, sablon("{% include 'x' %}\n")},
		{"ayraç değişimi", KuralJinja, sablon("#jinja2: variable_start_string:'[['\na: 1\n")},
		{"when içinde lookup", KuralJinja, gorev(sablonGorevi + "  when: lookup('env', 'X')\n")},
		{"varsayılanda lookup", KuralJinja, deger("a: \"{{ q('pipe', 'id') }}\"\n")},

		{"no_log yok", KuralGizli, sablon("a: {{ depo_disi.x }}\n")},
		{"no_log değişken", KuralGizli, gorev(sablonGorevi + "  loop: \"{{ depo_disi.x }}\"\n  no_log: \"{{ y }}\"\n")},
		{"gizli sonucu saklama", KuralGizli, gorev(sablonGorevi + "  loop: \"{{ depo_disi.x }}\"\n  no_log: true\n  register: r\n")},
		{"gizli değerden türetme", KuralGizli, deger("a: \"{{ depo_disi.x }}\"\n")},
		{"gizli değeri depoda tanımlama", KuralAnahtar, deger("depo_disi: {}\n")},
		{"bağlantı değişkeni", KuralAnahtar, deger("ansible_connection: ssh\n")},

		{"okunan dosya çıktıya girer", KuralGizli, gorev("- name: A\n  ansible.builtin.slurp:\n    src: /etc/dokploy/traefik/dynamic/a.yml\n")},
		{"başka dosyayı okuma", KuralYol, gorev("- name: A\n  ansible.builtin.slurp:\n    src: /etc/skylab-infra/ansible/depo-disi.yml\n  no_log: true\n")},
		{"başka dizini listeleme", KuralYol, gorev("- name: A\n  ansible.builtin.find:\n    paths: /etc/skylab-infra/ansible\n")},

		{"boş eşleme", KuralBolum, traefik("http:\n  routers: {}\n  middlewares:\n    a:\n      b: 1\n")},
		{"null bölüm", KuralBolum, traefik("http:\n  routers: null\n")},
		{"değersiz bölüm", KuralBolum, traefik("http:\n  routers:\n  middlewares:\n    a:\n      b: 1\n")},
		{"dosya sonunda bölüm", KuralBolum, traefik("http:\n  routers:\n  # yorum\n")},
		{"döngüyle dolan bölüm", KuralBolum, traefik("http:\n  routers:\n{% for r in x %}\n    a:\n{% endfor %}\n")},

		{"birimde kabuk komutu", KuralBirim, birim("[Service]\nExecStart=/bin/sh -c id\n")},
		{"birimde betiğe ek komut", KuralBirim, birim("[Service]\nExecStart=/usr/local/sbin/skylab-x ; /bin/id\n")},
		{"birimde root yetkisi öneki", KuralBirim, birim("[Service]\nExecStart=+/usr/local/sbin/skylab-x\n")},
		{"birimde ExecStartPre", KuralBirim, birim("[Service]\nExecStartPre=/usr/local/sbin/skylab-x\n")},
		{"birimde ortam dosyası", KuralBirim, birim("[Service]\nEnvironmentFile=x\n")},
		{"birimde satır devamı", KuralBirim, birim("[Service]\nDescription=a \\\nExecStart=x\n")},
		{"birimde girintili yönerge", KuralBirim, birim("[Service]\n ExecStart=/bin/id\n")},
		{"birimde şablon ifadesi", KuralBirim, birim("[Service]\nDescription={{ x }}\n")},
		{"birim yerine başka şablon", KuralBirim, birimGorevi("a.conf.j2", "/etc/systemd/system/skylab-x.service")},
		{"birim dizinine ek dosya", KuralBirim, birimGorevi("a.conf.j2", "/etc/systemd/system/skylab-x.service.d/a.conf")},
		{"skylab dışı birim", KuralBirim, gorev("- name: A\n  ansible.builtin.systemd_service:\n    name: ssh.service\n    enabled: true\n    state: started\n")},
		{"zamanlayıcıyı durdurma", KuralBirim, gorev("- name: A\n  ansible.builtin.systemd_service:\n    name: skylab-x.timer\n    enabled: true\n    state: stopped\n")},
		{"değişken adlı şablonda gizli değer", KuralGizli, map[string]string{
			gorevDosyasi: strings.Replace(sablonGorevi, "a.yml.j2", `"{{ item | basename }}.yml.j2"`, 1), "roller/deneme/templates/b.yml.j2": "a: {{ depo_disi.x }}\n"}},

		{"tekrar eden anahtar", KuralYaml, deger("a: 1\na: 2\n")},
		{"YAML bağlantısı", KuralYaml, deger("a: &x 1\nb: *x\n")},
		{"kasa etiketi", KuralYaml, deger("a: !vault x\n")},
		{"iki belge", KuralYaml, deger("a: 1\n---\nb: 1\n")},

		{"IPv4", KuralDeger, deger("a: 192.168.7.8\n")},
		{"özel ağ", KuralDeger, deger("a: 10.0.0.0/8\n")},
		{"düzenli ifadede IPv4", KuralDeger, deger("a: '192\\.168\\.7\\.8'\n")},
		{"yorumda IPv6", KuralDeger, deger("# fd00:7::1\na: 1\n")},
		{"e-posta", KuralDeger, deger("a: kisi@kurum.test\n")},
		{"iç adres", KuralDeger, deger("a: http://core:8080\n")},
		{"iç yol", KuralDeger, sablon("a: /root/x\n")},
		{"README'de iç yol", KuralDeger, map[string]string{"README.md": "Yedek `/var/lib/x` altında.\n"}},
	}
	for _, v := range vakalar {
		t.Run(v.ad, func(t *testing.T) {
			b := denetle(t, kur(t, v.dosyalar))
			for _, x := range b {
				if x.Kural == v.kural {
					return
				}
			}
			t.Errorf("%q bulgusu bekleniyordu, bulunan: %v", v.kural, b)
		})
	}
}

func TestSembolikBaglanti(t *testing.T) {
	depo := kur(t, nil)
	degiskenler := filepath.Join(depo, dizin, "envanter/group_vars/all")
	if err := os.MkdirAll(degiskenler, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(degiskenler, "a.yml")); err != nil {
		t.Fatal(err)
	}
	if b := denetle(t, depo); len(b) != 1 || b[0].Kural != KuralDosya {
		t.Errorf("dosya bulgusu bekleniyordu: %v", b)
	}
}
