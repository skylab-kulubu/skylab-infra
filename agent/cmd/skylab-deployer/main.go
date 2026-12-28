// Komut skylab-deployer, production sunucusundaki yayın ajanıdır. Onaylayıcı GitHub'da bir yayını onaylayınca onaylı işi
// GitHub'dan kendisi çeker; sunucuya gelen bir bağlantı açılmaz. Varsayılan gölge kiptir: doğrular, denetler ve
// raporlar, hiçbir şeye yazmaz. Canlı kip -kip canli ile birlikte -canli-urunler, -canli-ayar ya da -canli-gorev ister. Kurulum
// (systemd birimi, OpenBao AppRole kimliği, Dokploy anahtarı) kurulum sihirbazıyla yapılır; ayrıntı agent/README.md.
//
// Kullanım:
//
//	skylab-deployer calis   -bao-adresi http://127.0.0.1:8200   servis döngüsü
//	skylab-deployer bir-kez -bao-adresi …                      bir yoklama, süren işler, sonra çık
//	skylab-deployer surum                                       sürümü yaz
//	skylab-deployer urunler                                     derlemedeki ürünleri ve göç düzenlerini yaz
//	skylab-deployer dokploy-olc -bao-adresi …                  Dokploy sağlayıcısının salt okur içe aktarma ölçümü
//	skylab-deployer rabbitmq-plan -ortam … -dizin …            RabbitMQ'nun depodaki tanımlardan farkı (salt okur)
//	skylab-deployer gece-farki -bao-adresi …                   gece farkını bir kez ölçer ve yazar (posta ve issue yok)
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/ajan"
	"github.com/skylab-kulubu/skylab-infra/agent/docker"
	"github.com/skylab-kulubu/skylab-infra/agent/dokploy"
	"github.com/skylab-kulubu/skylab-infra/agent/fark"
	"github.com/skylab-kulubu/skylab-infra/agent/ghcr"
	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/gocisi"
	"github.com/skylab-kulubu/skylab-infra/agent/gorev"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/icerik"
	"github.com/skylab-kulubu/skylab-infra/agent/kayit"
	"github.com/skylab-kulubu/skylab-infra/agent/kilit"
	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/ansible"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/rabbitmq"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/arac"
	"github.com/skylab-kulubu/skylab-infra/agent/motor/tofu/sabitler"
	"github.com/skylab-kulubu/skylab-infra/agent/openbao"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/sunucu"
	"github.com/skylab-kulubu/skylab-infra/agent/uygula"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

// surum derlemede verilir: -ldflags "-X main.surum=vX.Y.Z". Yerel derleme "dev"dir ve hiçbir planı kabul etmez
// (plan dosyası bir sürüm adı ister).
var surum = "dev"

type ayar struct {
	canliAyar, canliGorev, geceFarki, geceFarkiIssue, geceFarkiAnsible                                           bool
	kip, canliUrunler, gunluk, tamGunluk, baoAdresi, baoMount, appYolu, dokployYolu, dokployAlani, dokployAdresi string
	aralik                                                                                                       time.Duration
	yenidenDenetle                                                                                               bool

	// OpenTofu motorları (ayar planı): araçlar ve state, onaylı commit içerikleri, state'in yedek kopyası, yalıtım.
	tofu, tofuYalitim                                         bool
	tofuDizini, icerikDizini, tofuYedekHedefi, tofuYedekAyari string
	tofuYerelDegiskenler, tofuKullanici, rabbitmq             string
	olcumRaporu, olcumHaric                                   string
}

func main() {
	komutSatiri(calistir)
}

func komutSatiri(calistir func(context.Context, string, ayar, io.Writer) error) {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "kullanım: skylab-deployer calis|bir-kez|surum|urunler [seçenekler]")
		os.Exit(64)
	}
	komut := os.Args[1]
	if komut == "surum" {
		fmt.Println(surum)
		return
	}
	if komut == "urunler" {
		os.Exit(urunler(os.Args[2:], os.Stdout, os.Stderr))
	}
	if komut == "tofu-sarmal" {
		// OpenTofu'nun yalıtımlı biriminin içinde: ortamı standart girişten alıp OpenTofu'yu başlatır.
		if err := tofu.SarmalayiciCalistir(os.Args[2:], os.Stdin); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(70)
		}
		return
	}
	if komut == "rabbitmq-plan" {
		os.Exit(rabbitmqPlan(os.Args[2:], os.Stdout, os.Stderr))
	}
	// flag, komut adını yardım metnine yazar. Tanınmayan girdiyi yansıtma.
	if komut != "calis" && komut != "bir-kez" && komut != "dokploy-olc" && komut != "gece-farki" {
		fmt.Fprintln(os.Stderr, "skylab-deployer: bilinmeyen komut")
		os.Exit(1)
	}
	var a ayar
	fs := flag.NewFlagSet(komut, flag.ExitOnError)
	fs.StringVar(&a.kip, "kip", "golge", "çalışma kipi: golge (yazmaz) ya da canli")
	fs.StringVar(&a.canliUrunler, "canli-urunler", "", "canlı kipte ajanın production'a yazabileceği ürünler (virgüllü)")
	fs.BoolVar(&a.canliAyar, "canli-ayar", false, "canlı kipte ajan ayar planını GitHub'a yazar ve onaylanan planı uygular")
	fs.BoolVar(&a.canliGorev, "canli-gorev", false, "canlı kipte ajan onaylanan tek seferlik görevleri koşar")
	fs.BoolVar(&a.geceFarki, "gece-farki", false, "her sabah canlı ayarların depodan farkını topla, yeni farkı postala (salt okur)")
	fs.BoolVar(&a.geceFarkiIssue, "gece-farki-issue", false, "gece farkını platform deposunda issue olarak da tut (App'te issues: write ister)")
	fs.BoolVar(&a.geceFarkiAnsible, "gece-farki-ansible", false, "gece farkında sunucu ayarlarına da bak: Ansible'ı denetim kipinde koş (salt okur)")
	fs.StringVar(&a.gunluk, "gunluk", gunluk.VarsayilanKok, "günlük kökü")
	fs.StringVar(&a.tamGunluk, "tam-gunluk", rapor.VarsayilanTamGunluk, "0600 tam günlük dizini")
	fs.StringVar(&a.baoAdresi, "bao-adresi", "", "OpenBao adresi (iç ağ)")
	fs.StringVar(&a.baoMount, "bao-mount", "kv/ops", "OpenBao KV v2 bağlama yeri")
	fs.StringVar(&a.appYolu, "github-app-yolu", "deployer/github-app", "skylab-deployer App kaydının KV yolu")
	fs.StringVar(&a.dokployYolu, "dokploy-yolu", "deployer/dokploy", "ajanın Dokploy API anahtarının KV yolu")
	fs.StringVar(&a.dokployAlani, "dokploy-alani", "value", "Dokploy anahtarının KV alanı")
	fs.StringVar(&a.dokployAdresi, "dokploy-adresi", "", "Dokploy API adresi (boşsa Docker'dan algılanır: http://127.0.0.1:<port>)")
	fs.DurationVar(&a.aralik, "aralik", 30*time.Second, "yoklama aralığı")
	fs.BoolVar(&a.yenidenDenetle, "yeniden-denetle", false, "geçmiş salt okur denetimleri yeniden koştur")
	fs.BoolVar(&a.tofu, "tofu", true, "OpenTofu ayar motorları (ayar planı kayıtlarında plan hesaplar)")
	fs.StringVar(&a.tofuDizini, "tofu-dizini", "/var/lib/skylab-deployer/tofu", "OpenTofu araçları, state'ler ve çalışma dizinleri")
	fs.StringVar(&a.icerikDizini, "icerik-dizini", "/var/lib/skylab-deployer/icerik", "onaylı commit içerikleri (salt okur açılır)")
	fs.StringVar(&a.tofuYedekHedefi, "tofu-yedek-hedefi", "", "state'in şifreli kopyasının rclone hedefi; yalnız -canli-ayar ile verilir")
	fs.StringVar(&a.tofuYedekAyari, "tofu-yedek-ayari", "/etc/skylab-db-backup/rclone.conf", "rclone ayar dosyası (yalnız -canli-ayar ile okunur)")
	fs.BoolVar(&a.tofuYalitim, "tofu-yalitim", true, "OpenTofu'yu root olmayan, ağı yalnız 127.0.0.1'e açık geçici systemd biriminde koş")
	fs.StringVar(&a.tofuKullanici, "tofu-kullanici", "skylab-tofu", "OpenTofu'nun koştuğu sistem kullanıcısı (yalıtımda)")
	fs.StringVar(&a.olcumRaporu, "olcum-raporu", "/var/lib/skylab-deployer/olcum/dokploy-olc.json", "ölçüm raporu (0600 JSON; dokploy-olc)")
	fs.StringVar(&a.olcumHaric, "olcum-haric", "", "katalog dışında ayrıca atlanacak appName parçaları (virgüllü; dokploy-olc)")
	fs.StringVar(&a.tofuYerelDegiskenler, "tofu-yerel-degiskenler", "/etc/skylab-infra/yerel.tfvars", "public depoya yazılmayan değişken değerleri (varsa)")
	fs.StringVar(&a.rabbitmq, "rabbitmq", "", "RabbitMQ planı da hesaplanacak ortamlar: sandbox, production (virgüllü; boş: kapalı)")
	_ = fs.Parse(os.Args[2:])

	ctx, dur := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer dur()
	err := calistir(ctx, komut, a, os.Stdout)
	if komut == "dokploy-olc" && (ctx.Err() != nil || errors.Is(err, context.Canceled)) {
		fmt.Fprintln(os.Stderr, "skylab-deployer: ölçüm iptal edildi, raporu kullanmayın")
		os.Exit(1)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "skylab-deployer:", err)
		os.Exit(1)
	}
}

// urunler derlemeye gömülü ürünleri "ad|ortam|göç düzeni" satırlarıyla yazar. Sunucudaki betikler ajanın hangi ürünün göçünü
// nasıl uyguladığını buradan öğrenir ve satırı bütün olarak karşılaştırır: yeni bilgi yeni bir komutla verilir, satıra alan
// eklenmez. Hiçbir ayar, sır ya da servis okumaz.
func urunler(fazla []string, cikti, hata io.Writer) int {
	if len(fazla) > 0 {
		fmt.Fprintln(hata, "skylab-deployer: urunler seçenek almaz")
		return 64
	}
	var b strings.Builder
	for _, u := range politika.Urunler() {
		duzen := "yok"
		if u.Goc {
			duzen = string(u.Veritabani.Duzen)
		}
		fmt.Fprintf(&b, "%s|%s|%s\n", u.Ad, u.Ortam, duzen)
	}
	if _, err := io.WriteString(cikti, b.String()); err != nil {
		fmt.Fprintln(hata, "skylab-deployer: ürünler yazılamadı")
		return 1
	}
	return 0
}

func calistir(ctx context.Context, komut string, a ayar, cikti io.Writer) error {
	canliUrunler, err := kipDenetle(komut, a)
	if err != nil {
		return err
	}
	canli := a.kip == "canli"
	if a.baoAdresi == "" {
		return errors.New("-bao-adresi gerekli")
	}
	tam := &rapor.TamGunluk{Dizin: a.tamGunluk}

	bao := &openbao.Istemci{Adres: a.baoAdresi}
	gizli := &sirlar{bao: bao, mount: a.baoMount, dokployYolu: a.dokployYolu, dokployAlani: a.dokployAlani}
	dk := &docker.Istemci{}
	dp, err := dokployIstemcisi(ctx, a.dokployAdresi, dk, gizli.dokployAnahtari)
	if err != nil {
		return err
	}
	if komut == "dokploy-olc" {
		return dokployOlc(ctx, a, dp, tam, cikti)
	}
	appKaydi, err := gizli.oku(ctx, a.appYolu)
	if err != nil {
		return fmt.Errorf("GitHub App kaydı: %w", err)
	}
	kimlik, err := github.KimlikAyristir(appKaydi)
	if err != nil {
		return err
	}
	clear(appKaydi)
	uyg := &github.Uygulama{Kimlik: kimlik, Depolar: []string{politika.Depo}, Izinler: github.GolgeIzinleri()}
	if canli {
		uyg.Izinler = github.CanliIzinleri()
	}
	gh := &github.Istemci{Jeton: uyg, Sahip: politika.Sahip, Depo: politika.Depo}

	kapilar := kilit.Kapilar{Birimler: kilit.Systemd{}}
	rmq, err := rabbitmqMotorlari(a, kapilar, gh.SonDegisim, func(f string, x ...any) { _ = tam.Yaz(f, x...) })
	if err != nil {
		return err
	}
	motorlar := append(motor.Motorlar(), rmq...)
	durumDizini := filepath.Dir(a.gunluk)
	var ic ajan.Icerik
	if a.tofu {
		ic = &icerik.Kaynak{GitHub: gh, Kok: a.icerikDizini, Dizinler: []string{sabitler.AyarDizini, rabbitmq.Dizin, fark.GitHubDizini, ansible.Dizin}}
		kurucu := &arac.Kurucu{Dizin: filepath.Join(a.tofuDizini, "araclar")}
		var calistirici tofu.Calistirici = tofu.Dogrudan{}
		if a.tofuYalitim {
			// Yalıtımlı birimde ajanın durum dizini gizlenir; OpenTofu'nun dizinleri onun altında olmalı (yoksa başka
			// köklerin state'i birimde görünürdü).
			for _, d := range []string{a.tofuDizini, a.icerikDizini} {
				if r, err := filepath.Rel(durumDizini, d); err != nil || r == "." || strings.HasPrefix(r, "..") {
					return fmt.Errorf("%s ajanın durum dizininin (%s) altında olmalı", d, durumDizini)
				}
			}
			kendi, err := os.Executable()
			if err != nil {
				return err
			}
			calistirici = tofu.Systemd{Kullanici: a.tofuKullanici, Sarmalayici: kendi, Gizle: durumDizini, Araclar: kurucu.Dizin}
		}
		// Planla eski bir yedeği tazeleyebilir: uygulamayan ajanın motoruna yedekleyici verilmez.
		var yedek tofu.Yedekleyici
		if a.canliAyar {
			yedek = tofu.Rclone{Ayar: a.tofuYedekAyari, Hedef: a.tofuYedekHedefi}
		}
		calisma := filepath.Join(a.tofuDizini, "calisma")
		if komut == "gece-farki" {
			// Servis aynı anda koşuyor olabilir; her süreç yalnız kendi çalışma dizinini temizler.
			calisma = filepath.Join(calisma, "gece-farki")
		}
		for _, k := range sabitler.Kokler {
			motorlar = append(motorlar, &tofu.Motor{
				Kok:              k,
				Kurucu:           kurucu,
				State:            filepath.Join(a.tofuDizini, "state", k.Ad),
				Calisma:          filepath.Join(calisma, k.Ad),
				BaoAdresi:        a.baoAdresi,
				BaoGiris:         gizli.giris,
				DokployAdresi:    dp.Taban,
				Dokploy:          dp.Anahtar,
				YerelDegiskenler: a.tofuYerelDegiskenler,
				Yedek:            yedek,
				Calistirici:      calistirici,
				Gunluk:           func(f string, x ...any) { _ = tam.Yaz(f, x...) },
			})
		}
	}

	var sunucuAyarlari fark.Olcer
	if a.geceFarkiAnsible {
		sunucuAyarlari = &ansible.Motor{
			Kurulum:  ansible.VarsayilanKurulum,
			DepoDisi: ansible.DepoDisi,
			MainBasi: func(ctx context.Context) (string, error) { return gh.DalBasi(ctx, politika.AnaDal) },
			Gunluk:   func(f string, x ...any) { _ = tam.Yaz(f, x...) },
		}
	}
	toplayici := &fark.Toplayici{
		Dosya:     filepath.Join(filepath.Dir(a.gunluk), "gece-farki.json"),
		Kaynaklar: farkKaynaklari(motorlar, sunucuAyarlari, gh, ic),
		Posta:     rapor.RotatorUyarisi{},
		Mesgul: func(ctx context.Context) bool {
			return kilit.TutuluMu(kilit.OrtakKilit, kilit.ProcLocks) != kilit.Bos || kapilar.Denetle(ctx).Bekle
		},
		Yaz: func(l ...rapor.Satir) {
			for _, s := range l {
				fmt.Fprintln(cikti, s.Metin())
				_ = tam.Yaz("%s", s.Metin())
			}
		},
		Ayrinti: func(f string, x ...any) { _ = tam.Yaz(f, x...) },
		Saat:    time.Now,
	}
	if komut == "gece-farki" {
		for _, s := range toplayici.Olc(ctx) {
			if s.Durum == fark.Okunamadi {
				return errors.New("en az bir kaynak okunamadı")
			}
		}
		return nil
	}

	// Günlüğü yalnız servis açar: açılış, yarım kalmış kayıtları temizler.
	g, err := gunluk.Ac(a.gunluk)
	if err != nil {
		return err
	}
	vt := &veritabani.Istemci{Kap: func(ctx context.Context) (string, error) { return dk.KosanKap(ctx, politika.PostgresKabi) }}
	gocIsi := &gocisi.Kosucu{Docker: dk, Ayrinti: func(f string, x ...any) { _ = tam.Yaz(f, x...) }}
	dokum := &veritabani.Dokumcu{Istemci: vt, Dizin: veritabani.VarsayilanDokumDizini, Alici: veritabani.VarsayilanAlici}
	ag := &ajan.Ajan{
		GitHub:      gh,
		Dogrulayici: &kayit.Dogrulayici{GitHub: gh, Gunluk: g, AjanSurumu: surum},
		Gunluk:      g,
		Kapilar:     kapilar,
		OrtakKilit:  kilit.OrtakKilit,
		ProcLocks:   kilit.ProcLocks,
		Dokploy:     dp,
		Denetci: &sunucu.Denetci{Dokploy: dp, Docker: dk, GHCR: &ghcr.Istemci{}, Saglik: sunucu.HTTPSaglik{}, Isaret: sunucu.HTTPSaglik{},
			Iz: sunucu.GitHubIz{}, SaglikAraligi: 5 * time.Second,
			Goc: &sunucu.GocKaynaklari{
				Veritabani: vt, Dokploy: dp, Docker: dk, BosAlan: sunucu.BosAlan, DokumHazir: dokum.Hazir,
				DokumDizini: filepath.Dir(dokum.Dizin), // dizini ilk döküm açar
				GocIsi:      gocIsi,
				KilitBos:    func() bool { return kilit.TutuluMu(kilit.OrtakKilit, kilit.ProcLocks) == kilit.Bos },
			}},
		Sahip:          vt,
		GocKabi:        dk.YasayanKap,
		Motorlar:       motorlar,
		Icerik:         ic,
		GorevIcerik:    &icerik.Kaynak{GitHub: gh, Kok: filepath.Join(durumDizini, "gorev"), Dizinler: []string{gorev.Dizin}},
		Tam:            tam,
		Cikti:          cikti,
		YenidenDenetle: a.yenidenDenetle,
	}
	if canli {
		ag.Canli = &ajan.Canli{Urunler: canliUrunler, Ayar: a.canliAyar, GitHub: gh, Dokploy: dp, Sureler: uygula.UrunSureleri,
			Uyari: rapor.RotatorUyarisi{}, Dokum: dokum, SahipDosyasi: kilit.SahipDosyasi, Bekleme: kilit.VarsayilanBekleme(),
			GocIsi: gocIsi}
		if a.canliGorev {
			ag.Canli.Gorev = &ajan.Gorev{Teshis: vt.Teshis, Sir: gizli.gorevSirri, Betik: &gorev.Kosucu{Gizle: durumDizini,
				SoketKoku: gorev.SoketKoku, SystemdRun: "/usr/bin/systemd-run", Systemctl: "/usr/bin/systemctl"}}
		}
	}
	if a.geceFarki {
		ag.Fark = toplayici
	}
	if a.geceFarkiIssue {
		issue := &github.Uygulama{Kimlik: kimlik, Depolar: uyg.Depolar, Izinler: github.IssueIzinleri()}
		toplayici.Defter = &github.Istemci{Jeton: issue, Sahip: politika.Sahip, Depo: politika.Depo}
	}
	basladi := baslangicMetni(canli, canliUrunler, a.canliAyar, a.canliGorev)
	fmt.Fprintf(cikti, "skylab-deployer %s %s\n", surum, basladi)
	_ = tam.Yaz("sürüm %s %s", surum, basladi)
	if komut == "bir-kez" {
		ag.GorevDurdur(ctx)
		ag.SahipDenetle(ctx)
		ag.SurenleriSur(ctx, ag.Yokla(ctx))
		ag.SonraKos(ctx)
		return nil
	}
	return ag.Calis(ctx, a.aralik)
}

// baslangicMetni ajanın açılışta yazdığı kiptir. Kurulum, yükseltme ve canlıya alma sihirbazları ajanın beklenen kipte
// açıldığını bu metni birebir arayarak anlar: var olan biçim değişmez, yeni bilgi sona eklenir.
func baslangicMetni(canli bool, urunler []string, ayar, gorev bool) string {
	if !canli {
		return "gölge kipte başladı (yazım yok)"
	}
	l := strings.Join(urunler, ", ")
	if l == "" {
		l = "yok"
	}
	metin := "canlı kipte başladı (yazılabilen ürünler: " + l + ")"
	if ayar {
		metin += "; ayar planını uygular"
	}
	if gorev {
		metin += "; onaylı görevleri koşar"
	}
	return metin
}

// kipDenetle anahtarları birlikte okur; ajanın yazabileceği ürünler döner. Belirsiz ya da eksik bir ayar gölgeye düşmez,
// ajan başlamaz: hangi kipte koştuğu her zaman açık olsun.
func kipDenetle(komut string, a ayar) ([]string, error) {
	var l []string
	for _, ad := range strings.Split(a.canliUrunler, ",") {
		if ad = strings.TrimSpace(ad); ad == "" {
			continue
		}
		if u, var_ := politika.UrunBul(ad); !var_ || !u.CanliOlabilir {
			return nil, errors.New("-canli-urunler içinde canlı kipe açılamayan bir ürün var")
		}
		if !slices.Contains(l, ad) {
			l = append(l, ad)
		}
	}
	switch {
	case a.kip == "golge" && (len(l) > 0 || a.canliAyar || a.canliGorev):
		return nil, errors.New("-canli-urunler, -canli-ayar ve -canli-gorev yalnız -kip canli ile verilir; gölge kipte ajan hiçbir şeye yazmaz")
	case a.kip != "golge" && a.kip != "canli":
		return nil, errors.New("-kip golge ya da canli olmalı")
	case a.kip == "canli" && (komut == "dokploy-olc" || komut == "gece-farki"):
		return nil, errors.New("ölçüm yalnız gölge kipte koşar")
	case a.kip == "canli" && len(l) == 0 && !a.canliAyar && !a.canliGorev:
		return nil, errors.New("-kip canli için -canli-urunler, -canli-ayar ya da -canli-gorev gerekli; hiçbiri yoksa gölge kip kullanılır")
	case a.geceFarkiIssue && (a.kip != "canli" || !a.geceFarki):
		return nil, errors.New("-gece-farki-issue yalnız -kip canli ve -gece-farki ile verilir; gölge kipte ajan hiçbir şeye yazmaz")
	case a.geceFarkiAnsible && komut != "gece-farki" && !a.geceFarki:
		return nil, errors.New("-gece-farki-ansible yalnız -gece-farki ile verilir")
	case a.geceFarkiAnsible && !a.tofu:
		return nil, errors.New("-gece-farki-ansible, -tofu kapalıyken çalışmaz")
	case a.canliAyar && !a.tofu:
		return nil, errors.New("-canli-ayar, -tofu kapalıyken çalışmaz")
	case a.canliAyar && !tofu.HedefGecerli(a.tofuYedekHedefi):
		return nil, errors.New("-canli-ayar için geçerli bir -tofu-yedek-hedefi gerekli")
	case !a.canliAyar && a.tofuYedekHedefi != "":
		return nil, errors.New("-tofu-yedek-hedefi yalnız -canli-ayar ile verilir")
	}
	return l, nil
}

// sirlar OpenBao'dan okunan sırları bellekte tutar. Dokploy anahtarı gece döndüğü için on dakikada bir yeniden
// okunur. AppRole kimliği systemd LoadCredential'dan gelir.
type sirlar struct {
	bao                *openbao.Istemci
	mount, dokployYolu string
	dokployAlani       string

	mu       sync.Mutex
	dk       *string
	dkZamani time.Time
}

func (s *sirlar) giris(ctx context.Context) (openbao.Token, error) {
	rid, sid, err := openbao.Kimlik(os.Getenv("CREDENTIALS_DIRECTORY"))
	if err != nil {
		return openbao.Token{}, err
	}
	return s.bao.Giris(ctx, rid, sid)
}

func (s *sirlar) oku(ctx context.Context, yol string) ([]byte, error) {
	t, err := s.giris(ctx)
	if err != nil {
		return nil, err
	}
	return s.bao.KVOku(ctx, t, s.mount, yol)
}

func (s *sirlar) dokployAnahtari(ctx context.Context, taze bool) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !taze && s.dk != nil && time.Since(s.dkZamani) < 10*time.Minute {
		return *s.dk, nil
	}
	t, err := s.giris(ctx)
	if err != nil {
		return "", err
	}
	v, err := s.bao.KVAlan(ctx, t, s.mount, s.dokployYolu, s.dokployAlani)
	if err != nil {
		return "", err
	}
	s.dk, s.dkZamani = &v, time.Now()
	return v, nil
}

// gorevSirri görevlere ayrılmış yoldan bir sır okur: görev ajanın kendi sırlarını isteyemez.
func (s *sirlar) gorevSirri(ctx context.Context, ad string) (string, error) {
	t, err := s.giris(ctx)
	if err != nil {
		return "", err
	}
	return s.bao.KVAlan(ctx, t, s.mount, "gorev/"+ad, "value")
}

// dokployIstemcisi, doğrudan okumalar ve OpenTofu vekili için aynı adresi ve anahtar denetimini kullanır.
func dokployIstemcisi(ctx context.Context, adres string, dk *docker.Istemci, anahtar tofu.DokployAnahtari) (*dokploy.Istemci, error) {
	if adres != "" {
		return &dokploy.Istemci{Taban: adres, Anahtar: anahtar}, nil
	}
	dogrula := func(ctx context.Context, beklenen int) (int, error) {
		p := dk.DokployPortu(ctx)
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if p == 0 || (beklenen != 0 && p != beklenen) {
			return 0, errors.New("Dokploy servisinin yerel TCP portu değişti veya doğrulanamadı")
		}
		return p, nil
	}
	port, err := dogrula(ctx, 0)
	if err != nil {
		return nil, err
	}
	return &dokploy.Istemci{
		Taban: fmt.Sprintf("http://127.0.0.1:%d", port),
		Anahtar: func(ctx context.Context, taze bool) (string, error) {
			// Ajan çalışırken port başka bir servise geçebilir. Önbellekteki anahtar da bu denetimden geçer.
			if _, err := dogrula(ctx, port); err != nil {
				return "", err
			}
			deger, err := anahtar(ctx, taze)
			if err != nil {
				return "", err
			}
			// OpenBao yanıtı gecikebilir. Göndermeden hemen önce aynı hedefi tekrar doğrula.
			if _, err := dogrula(ctx, port); err != nil {
				return "", err
			}
			return deger, nil
		},
	}, nil
}

// dokployOlc Dokploy sağlayıcısının salt okur içe aktarma ölçümüdür (tofu.Olcum): hiçbir şey yazmaz.
func dokployOlc(ctx context.Context, a ayar, dp *dokploy.Istemci, tam *rapor.TamGunluk, cikti io.Writer) error {
	kurucu := &arac.Kurucu{Dizin: filepath.Join(a.tofuDizini, "araclar")}
	var calistirici tofu.Calistirici = tofu.Dogrudan{}
	if a.tofuYalitim {
		gizle := filepath.Dir(a.gunluk)
		if r, err := filepath.Rel(gizle, a.tofuDizini); err != nil || r == "." || strings.HasPrefix(r, "..") {
			return fmt.Errorf("%s ajanın durum dizininin (%s) altında olmalı", a.tofuDizini, gizle)
		}
		kendi, err := os.Executable()
		if err != nil {
			return err
		}
		calistirici = tofu.Systemd{Kullanici: a.tofuKullanici, Sarmalayici: kendi, Gizle: gizle, Araclar: kurucu.Dizin}
	}
	var haric []string
	for _, h := range strings.Split(a.olcumHaric, ",") {
		if h = strings.TrimSpace(h); h != "" {
			haric = append(haric, h)
		}
	}
	o := &tofu.Olcum{
		Kurucu: kurucu, Calisma: filepath.Join(a.tofuDizini, "calisma", "olcum"), Calistirici: calistirici,
		DokployAdresi: dp.Taban, Dokploy: dp.Anahtar, Okuyucu: dp,
		Haric: haric, Cikti: cikti, Rapor: a.olcumRaporu,
		Gunluk: func(f string, x ...any) { _ = tam.Yaz(f, x...) },
	}
	_, err := o.Kos(ctx)
	return err
}
