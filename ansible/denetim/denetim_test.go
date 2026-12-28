package denetim

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const gorevDosyasi = "roller/traefik/tasks/main.yml"

// sablonGorevi, kurallara uyan bir şablon görevidir; vakalar bunu bozar.
const sablonGorevi = `- name: Dosya konur
  ansible.builtin.template:
    src: a.yml.j2
    dest: /etc/dokploy/traefik/dynamic/a.yml
    owner: root
    group: root
    mode: "0644"
`

// okumaGorevi, kurallara uyan bir okuma görevidir.
const okumaGorevi = `- name: Dosya okunur
  ansible.builtin.slurp:
    src: /etc/dokploy/traefik/dynamic/a.yml
  register: traefik_okunan
  no_log: true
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
		"şablon görevi": {gorevDosyasi: sablonGorevi, "roller/traefik/templates/a.yml.j2": "a: {{ b }}\n"},
		"depo dışı değer no_log ile": {
			gorevDosyasi:                        sablonGorevi + "  no_log: true\n",
			"roller/traefik/templates/a.yml.j2": "a: {{ depo_disi.araliklar }}\n"},
		"yolda basename'li değişken": {
			gorevDosyasi:                        strings.Replace(sablonGorevi, "/etc/dokploy/traefik/dynamic/a.yml", `"/etc/dokploy/traefik/dynamic/{{ item.ad | basename }}.yml"`, 1),
			"roller/traefik/templates/a.yml.j2": "a: 1\n"},
		"okuma görevi": {gorevDosyasi: okumaGorevi},
		"değişken adlı birim": {"roller/birimler/tasks/main.yml": strings.NewReplacer("a.yml.j2", `"skylab-{{ item.ad | basename }}.timer.j2"`,
			"/etc/dokploy/traefik/dynamic/a.yml", `"/etc/systemd/system/skylab-{{ item.ad | basename }}.timer"`).Replace(sablonGorevi)},
		"üyelik sorusu no_log istemez": {gorevDosyasi: "- name: Ad var mı\n  ansible.builtin.assert:\n    that: item in depo_disi\n"},
		"okunan dosyanın çözülmesi":    {gorevDosyasi: "- name: A\n  ansible.builtin.assert:\n    that: (traefik_x | b64decode | from_yaml) | length > 0\n"},
		"makro": {gorevDosyasi: sablonGorevi,
			"roller/traefik/templates/a.yml.j2": "{% macro makro_a(x) %}\n  b: {{ x }}\n{% endmacro %}\na:\n{{ makro_a(1) }}\n"},
		"belge adresi, döngü, yerel geliştirme kökeni": {"envanter/group_vars/all/on_kosul.yml": "on_kosul:\n  - 192.0.2.0/24\n" +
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
		return map[string]string{gorevDosyasi: s, "roller/traefik/templates/a.yml.j2": "a: 1\n"}
	}
	sablon := func(s string) map[string]string {
		return map[string]string{gorevDosyasi: sablonGorevi, "roller/traefik/templates/a.yml.j2": s}
	}
	deger := func(s string) map[string]string {
		return map[string]string{"envanter/group_vars/all/on_kosul.yml": s}
	}
	cfg, err := os.ReadFile("../ansible.cfg")
	if err != nil {
		t.Fatal(err)
	}
	birim := func(s string) map[string]string {
		return map[string]string{"roller/birimler/templates/skylab-x.service.j2": s}
	}
	birimGorevi := func(src, dest string) map[string]string {
		return map[string]string{
			"roller/birimler/tasks/main.yml":   strings.NewReplacer("a.yml.j2", src, "/etc/dokploy/traefik/dynamic/a.yml", dest).Replace(sablonGorevi),
			"roller/birimler/templates/" + src: "[Unit]\n"}
	}
	vakalar := []struct {
		ad, kural string
		dosyalar  map[string]string
	}{
		{"depoda host_vars", KuralDosya, map[string]string{"envanter/host_vars/sunucu.yml": "a: 1\n"}},
		{"rolü olmayan değişken dosyası", KuralDosya, map[string]string{"envanter/group_vars/all/a.yml": "a: 1\n"}},
		{"makine adıyla grup değişkeni (Ansible yüklemez)", KuralDosya, map[string]string{"envanter/group_vars/sunucu/a.yml": "a: 1\n"}},
		{"eklenti", KuralDosya, map[string]string{"roller/traefik/library/x.py": "\n"}},
		{"rol bağımlılığı", KuralDosya, map[string]string{"roller/traefik/meta/main.yml": "a: 1\n"}},
		{"ansible.cfg'ye ek ayar", KuralAyar, map[string]string{"ansible.cfg": "[defaults]\nvault_password_file = x.sh\n"}},
		{"ansible.cfg'de gömülü şablon açık", KuralAyar, map[string]string{"ansible.cfg": strings.Replace(string(cfg), "templates = False", "templates = True", 1)}},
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

		{"loop_control: break_when", KuralAnahtar, gorev(sablonGorevi + "  loop: [1]\n  loop_control:\n    break_when: lookup('pipe', 'id')\n")},
		{"loop_control: loop_var", KuralAnahtar, gorev(sablonGorevi + "  loop: [1]\n  loop_control:\n    loop_var: ansible_python_interpreter\n")},
		{"loop_control: index_var", KuralAnahtar, gorev(sablonGorevi + "  loop: [1]\n  loop_control:\n    index_var: ansible_x\n")},
		{"when içinde ayraç", KuralJinja, gorev(sablonGorevi + "  when: \"{{ traefik_x }}\"\n")},
		{"when listesinde ayraç", KuralJinja, gorev(sablonGorevi + "  when:\n    - true\n    - \"{{ traefik_x }}\"\n")},
		{"that içinde ayraç", KuralJinja, gorev("- name: A\n  ansible.builtin.assert:\n    that: \"{{ traefik_x }}\"\n")},
		{"when içinde kaçışlı ayraç", KuralJinja, gorev(sablonGorevi + `  when: traefik_x == '\x7b\x7b x \x7d\x7d'` + "\n")},
		{"that içinde kaçışlı ayraç", KuralJinja, gorev("- name: A\n  ansible.builtin.assert:\n    that:\n      - '\"\\u007b\\u007b x \\u007d\\u007d\" == traefik_x'\n")},
		{"koşulda sekizlik kaçış", KuralJinja, gorev(sablonGorevi + `  when: traefik_x == '\173\173 x \175\175'` + "\n")},
		{"YAML metninde #jinja2 başlığı", KuralJinja, gorev("- name: A\n  ansible.builtin.assert:\n    that: true\n    fail_msg: \"#jinja2:variable_start_string:'[['\\n[[ lookup('pipe', 'id') }}\"\n")},
		{"kaçışla yazılmış #jinja2 başlığı", KuralJinja, deger("on_kosul: \"\\x23jinja2:variable_start_string:'[['\\n[[ x }}\"\n")},
		{"oyun adında ifade", KuralAnahtar, map[string]string{"sunucu.yml": "- name: \"{{ lookup('pipe', 'id') }}\"\n  hosts: sunucu\n  gather_facts: false\n  roles: []\n"}},
		{"görev adında ifade", KuralAnahtar, gorev(strings.Replace(sablonGorevi, "Dosya konur", "\"{{ x }}\"", 1))},
		{"until", KuralAnahtar, gorev(sablonGorevi + "  until: x\n")},
		{"changed_when", KuralAnahtar, gorev(sablonGorevi + "  changed_when: x\n")},
		{"failed_when", KuralAnahtar, gorev(sablonGorevi + "  failed_when: x\n")},
		{"environment", KuralAnahtar, gorev(sablonGorevi + "  environment: {A: b}\n")},
		{"with_pipe", KuralAnahtar, gorev(sablonGorevi + "  with_pipe: [id]\n")},
		{"module_defaults", KuralAnahtar, gorev(sablonGorevi + "  module_defaults: {}\n")},
		{"notify", KuralAnahtar, gorev(sablonGorevi + "  notify: x\n")},
		{"register Ansible değişkeni", KuralAnahtar, gorev(sablonGorevi + "  register: ansible_python_interpreter\n")},
		{"register başka rolün değişkeni", KuralAnahtar, gorev(sablonGorevi + "  register: birimler\n")},
		{"vars alt çizgili iç değişken", KuralAnahtar, gorev(sablonGorevi + "  vars:\n    _ansible_ansiballz_debugpy_config: {}\n")},
		{"vars bağlantı değişkeni", KuralAnahtar, gorev(sablonGorevi + "  vars:\n    ansible_connection: ssh\n")},
		{"dosya adıyla Ansible değişkeni", KuralAnahtar, map[string]string{"envanter/group_vars/all/ansible_remote.yml": "ansible_remote_tmp: x\n"}},
		{"başka rol Traefik dizinine yazar", KuralYol, map[string]string{"roller/on_kosul/tasks/main.yml": sablonGorevi, "roller/on_kosul/templates/a.yml.j2": "a: 1\n"}},
		{"basename tek başına", KuralYol, gorev(strings.Replace(sablonGorevi, "/etc/dokploy/traefik/dynamic/a.yml", `"/etc/dokploy/traefik/dynamic/{{ item | basename }}"`, 1))},
		{"ara dizinde değişken", KuralYol, gorev(strings.Replace(sablonGorevi, "/etc/dokploy/traefik/dynamic/a.yml", `"/etc/dokploy/traefik/dynamic/{{ item | basename }}/a.yml"`, 1))},
		{"hedef dizin", KuralYol, gorev(strings.Replace(sablonGorevi, "dynamic/a.yml", "dynamic/", 1))},
		{"alt dizine yazma", KuralYol, gorev(strings.Replace(sablonGorevi, "dynamic/a.yml", "dynamic/alt/a.yml", 1))},
		{"çalıştırılabilir kip", KuralAnahtar, gorev(strings.Replace(sablonGorevi, "0644", "4755", 1))},
		{"görünmeyen satır sonu", KuralYaml, deger("# not\u2028a: 1\non_kosul: 1\n")},
		{"yazı yönü karakteri", KuralYaml, deger("on_kosul: \"x\u202ey\"\n")},
		{"ASCII dışı boşluk", KuralYaml, sablon("a: {{ '/x' is\u00a0exists }}\n")},
		{"kaçışla ASCII dışı boşluk", KuralYaml, deger("on_kosul: \"{{ '/x' is\\u3000exists }}\"\n")},

		{"lookup", KuralJinja, sablon("a: {{ lookup('pipe', 'id') }}\n")},
		{"tırnakta }} ile saklanan lookup", KuralJinja, sablon("a: {{ '}}' ~ lookup('pipe', 'id') }}\n")},
		{"lookup'a başka ad", KuralJinja, sablon("{% set f = lookup %}\n")},
		{"süzgeç adı üretilir", KuralJinja, sablon("a: {{ ['/x/*'] | map('file' ~ 'glob') }}\n")},
		{"süzgeç adı bitişik metinlerle", KuralJinja, sablon("a: {{ ['/x/*'] | map('file' 'glob') }}\n")},
		{"süzgeç adı değişkende", KuralJinja, sablon("a: {{ ['/x/*'] | map(traefik_x) }}\n")},
		{"sınama adı değişkende", KuralJinja, sablon("a: {{ ['/x'] | select(traefik_x) }}\n")},
		{"süzgeç satır kırılarak", KuralJinja, sablon("a: {{ '/x/*' |\n  fileglob }}\n")},
		{"tam adlı süzgeç", KuralJinja, sablon("a: {{ '/x/*' | ansible.builtin.fileglob }}\n")},
		{"dosya sınaması", KuralJinja, sablon("a: {{ '/x' is exists }}\n")},
		{"filter deyimi", KuralJinja, sablon("{% filter fileglob %}/x/*{% endfilter %}\n")},
		{"set deyimi", KuralJinja, sablon("{% set f = x %}\n")},
		{"makroya işlev verme", KuralJinja, sablon("{% macro m(f) %}{{ f('id') }}{% endmacro %}\n")},
		{"nesne yöntemi", KuralJinja, sablon("a: {{ ''.format(x) }}\n")},
		{"dizinden çağrı", KuralJinja, sablon("a: {{ x['f']('id') }}\n")},
		{"parantezli çağrı", KuralJinja, sablon("a: {{ (x)('id') }}\n")},
		{"iç nitelik", KuralJinja, sablon("a: {{ x.__class__ }}\n")},
		{"benzer harfle ad", KuralJinja, sablon("a: {{ \uff4cookup('pipe', 'id') }}\n")},
		{"zaman her planda değişir", KuralJinja, sablon("a: {{ now() }}\n")},
		{"süzgeç adı metinde", KuralJinja, sablon("a: {{ ['/x/*'] | map('fileglob') }}\n")},
		{"depodaki metinden YAML", KuralJinja, gorev(sablonGorevi + "  loop: \"{{ traefik_x | from_yaml }}\"\n")},
		{"b64decode ile from_yaml arasında süzgeç", KuralJinja, sablon("a: {{ x | b64decode | default('[]') | from_yaml }}\n")},
		{"map içinde from_yaml", KuralJinja, sablon("a: {{ [x] | map('b64decode') | map('from_yaml') }}\n")},
		{"map içinde map", KuralJinja, sablon("a: {{ [['/x/*']] | map('map', 'fileglob') }}\n")},
		{"map içinde select", KuralJinja, sablon("a: {{ [['/x']] | map('select', 'exists') }}\n")},
		{"map içinde rejectattr", KuralJinja, sablon("a: {{ [[x]] | map('rejectattr', 'a', 'exists') }}\n")},
		{"makro diye geçen işlev", KuralJinja, sablon("a: 1 # {% macro range(x) %}\nb: {{ range(3) }}\n")},
		{"makro adını yorumdan alma", KuralJinja, sablon("{# {% macro f() %} #}\na: {{ f('id') }}\n")},
		{"include", KuralJinja, sablon("{% include 'x' %}\n")},
		{"ayraç değişimi", KuralJinja, sablon("#jinja2: variable_start_string:'[['\na: 1\n")},
		{"when içinde lookup", KuralJinja, gorev(sablonGorevi + "  when: lookup('env', 'X')\n")},
		{"varsayılanda lookup", KuralJinja, deger("on_kosul: \"{{ q('pipe', 'id') }}\"\n")},

		{"no_log yok", KuralGizli, sablon("a: {{ depo_disi.x }}\n")},
		{"no_log değişken", KuralGizli, gorev(sablonGorevi + "  loop: \"{{ depo_disi.x }}\"\n  no_log: \"{{ y }}\"\n")},
		{"gizli sonucu saklama", KuralGizli, gorev(sablonGorevi + "  loop: \"{{ depo_disi.x }}\"\n  no_log: true\n  register: r\n")},
		{"gizli değerden türetme", KuralGizli, deger("on_kosul: \"{{ depo_disi.x }}\"\n")},
		{"gizli değeri depoda tanımlama", KuralAnahtar, deger("depo_disi: {}\n")},
		{"bağlantı değişkeni", KuralAnahtar, deger("ansible_connection: ssh\n")},

		{"okunan dosya çıktıya girer", KuralGizli, gorev(strings.Replace(okumaGorevi, "  no_log: true\n", "", 1))},
		{"okunan dosyanın adı izlenmez", KuralGizli, gorev(strings.Replace(okumaGorevi, "traefik_okunan", "traefik_x", 1))},
		{"okunan içerik başka görevde no_log'suz", KuralGizli, gorev("- name: A\n  ansible.builtin.assert:\n    that: false\n    fail_msg: \"{{ traefik_okunan.results }}\"\n")},
		{"okunan içerik varsayılana taşınır", KuralGizli, deger("on_kosul: \"{{ traefik_okunan.content }}\"\n")},
		{"okunan içerik şablonda", KuralGizli, sablon("a: {{ traefik_okunan.content }}\n")},
		{"başka dosyayı okuma", KuralYol, gorev(strings.Replace(okumaGorevi, "/etc/dokploy/traefik/dynamic/a.yml", "/etc/skylab-infra/ansible/depo-disi.yml", 1))},
		{"uzantısız değişkenle okuma", KuralYol, gorev(strings.Replace(okumaGorevi, "dynamic/a.yml", "dynamic/{{ item | basename }}", 1))},
		{"başka dizini listeleme", KuralYol, gorev("- name: A\n  ansible.builtin.find:\n    paths: /etc/skylab-infra/ansible\n")},
		{"set_fact ile Ansible değişkeni", KuralAnahtar, gorev("- name: A\n  ansible.builtin.set_fact:\n    ansible_python_interpreter: x\n")},
		{"set_fact ile gizli değeri taşıma", KuralGizli, gorev("- name: A\n  ansible.builtin.set_fact:\n    traefik_x: \"{{ depo_disi.x }}\"\n  no_log: true\n")},

		{"boş eşleme", KuralBolum, sablon("http:\n  routers: {}\n  middlewares:\n    a:\n      b: 1\n")},
		{"null bölüm", KuralBolum, sablon("http:\n  routers: null\n")},
		{"değersiz bölüm", KuralBolum, sablon("http:\n  routers:\n  middlewares:\n    a:\n      b: 1\n")},
		{"dosya sonunda bölüm", KuralBolum, sablon("http:\n  routers:\n  # yorum\n")},
		{"döngüyle dolan bölüm", KuralBolum, sablon("http:\n  routers:\n{% for r in x %}\n    a:\n{% endfor %}\n")},
		{"derinde boş eşleme", KuralBolum, sablon("http:\n  middlewares:\n    a:\n      headers: {}\n")},
		{"derinde değersiz anahtar", KuralBolum, sablon("http:\n  middlewares:\n    a:\n      headers:\n    b:\n      c: 1\n")},
		{"üst düzeyde boş tls", KuralBolum, sablon("tls: {}\n")},
		{"koşulla dolan bölüm", KuralBolum, sablon("http:\n  middlewares:\n    a:\n      headers:\n{% if x %}\n        b: 1\n{% endif %}\n")},
		{"liste öğesinde boş eşleme", KuralBolum, sablon("a:\n  - b: {}\n")},
		{"tek satırda iç içe boş eşleme", KuralBolum, sablon("a: {b: {}}\n")},
		{"koşulla başlayan makro", KuralBolum, sablon("{% macro makro_m(x) %}\n{% if x %}\n      a: 1\n{% endif %}\n{% endmacro %}\nb:\n{{ makro_m(1) }}\n")},

		{"birimde kabuk komutu", KuralBirim, birim("[Service]\nExecStart=/bin/sh -c id\n")},
		{"birimde betiğe ek komut", KuralBirim, birim("[Service]\nExecStart=/usr/local/sbin/skylab-x ; /bin/id\n")},
		{"birimde root yetkisi öneki", KuralBirim, birim("[Service]\nExecStart=+/usr/local/sbin/skylab-x\n")},
		{"birimde ExecStartPre", KuralBirim, birim("[Service]\nExecStartPre=/usr/local/sbin/skylab-x\n")},
		{"birimde ortam dosyası", KuralBirim, birim("[Service]\nEnvironmentFile=x\n")},
		{"birim başka birimi başlatır", KuralBirim, birim("[Unit]\nWants=ssh.service\n")},
		{"zamanlayıcı başka birimi koşturur", KuralBirim, birim("[Timer]\nUnit=ssh.service\n")},
		{"yorumda satır devamı", KuralBirim, birim("[Service]\n# a \\\nNice=1\n")},
		{"başka rol birim yazar", KuralYol, gorev(strings.Replace(sablonGorevi, "/etc/dokploy/traefik/dynamic/a.yml", "/etc/systemd/system/skylab-x.service", 1))},
		{"birimde satır devamı", KuralBirim, birim("[Service]\nDescription=a \\\nExecStart=x\n")},
		{"birimde girintili yönerge", KuralBirim, birim("[Service]\n ExecStart=/bin/id\n")},
		{"birimde şablon ifadesi", KuralBirim, birim("[Service]\nDescription={{ x }}\n")},
		{"birim yerine başka şablon", KuralBirim, birimGorevi("a.conf.j2", "/etc/systemd/system/skylab-x.service")},
		{"birim dizinine ek dosya", KuralBirim, birimGorevi("a.conf.j2", "/etc/systemd/system/skylab-x.service.d/a.conf")},
		{"skylab dışı birim", KuralBirim, gorev("- name: A\n  ansible.builtin.systemd_service:\n    name: ssh.service\n    enabled: true\n    state: started\n")},
		{"zamanlayıcıyı durdurma", KuralBirim, gorev("- name: A\n  ansible.builtin.systemd_service:\n    name: skylab-x.timer\n    enabled: true\n    state: stopped\n")},
		{"değişken adlı şablonda gizli değer", KuralGizli, map[string]string{
			gorevDosyasi: strings.Replace(sablonGorevi, "a.yml.j2", `"{{ item | basename }}.yml.j2"`, 1), "roller/traefik/templates/b.yml.j2": "a: {{ depo_disi.x }}\n"}},

		{"tekrar eden anahtar", KuralYaml, deger("on_kosul: 1\non_kosul: 2\n")},
		{"YAML bağlantısı", KuralYaml, deger("on_kosul: &x 1\non_kosul_b: *x\n")},
		{"kasa etiketi", KuralYaml, deger("on_kosul: !vault x\n")},
		{"iki belge", KuralYaml, deger("on_kosul: 1\n---\non_kosul: 1\n")},

		{"IPv4", KuralDeger, deger("on_kosul: 192.168.7.8\n")},
		{"özel ağ", KuralDeger, deger("on_kosul: 10.0.0.0/8\n")},
		{"düzenli ifadede IPv4", KuralDeger, deger("on_kosul: '192\\.168\\.7\\.8'\n")},
		{"yorumda IPv6", KuralDeger, deger("# fd00:7::1\non_kosul: 1\n")},
		{"e-posta", KuralDeger, deger("on_kosul: kisi@kurum.test\n")},
		{"iç adres", KuralDeger, deger("on_kosul: http://core:8080\n")},
		{"https ile iç ad", KuralDeger, deger("on_kosul: https://core/v1\n")},
		{"ad ve port", KuralDeger, deger("on_kosul: core:8080\n")},
		{"iki noktadan sonra iç yol", KuralDeger, deger("on_kosul: x:/root/y\n")},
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
