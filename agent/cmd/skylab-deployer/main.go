// Komut skylab-deployer, production sunucusundaki yayın ajanıdır. Onaylayıcı GitHub'da bir yayını onaylayınca onaylı işi
// GitHub'dan kendisi çeker; sunucuya gelen bir bağlantı açılmaz. Bu sürüm yalnız gölge kipte çalışır: doğrular,
// denetler ve raporlar, hiçbir şeye yazmaz. Kurulum (systemd birimi, OpenBao AppRole kimliği, Dokploy anahtarı) bilet
// 07'nin sihirbazıyla yapılır; ayrıntı agent/README.md.
//
// Kullanım:
//
//	skylab-deployer calis   -bao-adresi http://127.0.0.1:8200   servis döngüsü
//	skylab-deployer bir-kez -bao-adresi …                      bir yoklama, süren işler, sonra çık
//	skylab-deployer surum                                       sürümü yaz
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/ajan"
	"github.com/skylab-kulubu/skylab-infra/agent/docker"
	"github.com/skylab-kulubu/skylab-infra/agent/dokploy"
	"github.com/skylab-kulubu/skylab-infra/agent/ghcr"
	"github.com/skylab-kulubu/skylab-infra/agent/github"
	"github.com/skylab-kulubu/skylab-infra/agent/gunluk"
	"github.com/skylab-kulubu/skylab-infra/agent/kayit"
	"github.com/skylab-kulubu/skylab-infra/agent/kilit"
	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/openbao"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/sunucu"
)

// surum derlemede verilir: -ldflags "-X main.surum=vX.Y.Z". Yerel derleme "dev"dir ve hiçbir planı kabul etmez
// (plan dosyası bir sürüm adı ister).
var surum = "dev"

type ayar struct {
	kip, gunluk, tamGunluk, baoAdresi, baoMount, appYolu, dokployYolu, dokployAlani, dokployAdresi string
	aralik                                                                                         time.Duration
	yenidenDenetle                                                                                 bool
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "kullanım: skylab-deployer calis|bir-kez|surum [seçenekler]")
		os.Exit(64)
	}
	komut := os.Args[1]
	if komut == "surum" {
		fmt.Println(surum)
		return
	}
	var a ayar
	fs := flag.NewFlagSet(komut, flag.ExitOnError)
	fs.StringVar(&a.kip, "kip", "golge", "çalışma kipi; bu sürümde yalnız golge")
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
	_ = fs.Parse(os.Args[2:])

	ctx, dur := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer dur()
	if err := calistir(ctx, komut, a, os.Stdout); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "skylab-deployer:", err)
		os.Exit(1)
	}
}

func calistir(ctx context.Context, komut string, a ayar, cikti io.Writer) error {
	if a.kip != "golge" {
		return errors.New("bu sürüm yalnız gölge kipte çalışır (canlı kip bilet 13)")
	}
	if komut != "calis" && komut != "bir-kez" {
		return fmt.Errorf("bilinmeyen komut %q", komut)
	}
	if a.baoAdresi == "" {
		return errors.New("-bao-adresi gerekli")
	}
	g, err := gunluk.Ac(a.gunluk)
	if err != nil {
		return err
	}
	tam := &rapor.TamGunluk{Dizin: a.tamGunluk}

	bao := &openbao.Istemci{Adres: a.baoAdresi}
	gizli := &sirlar{bao: bao, mount: a.baoMount, dokployYolu: a.dokployYolu, dokployAlani: a.dokployAlani}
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
	gh := &github.Istemci{Jeton: uyg, Sahip: politika.Sahip, Depo: politika.Depo}

	dk := &docker.Istemci{}
	dokployAdresi := a.dokployAdresi
	if dokployAdresi == "" {
		dokployAdresi = fmt.Sprintf("http://127.0.0.1:%d", dk.DokployPortu(ctx))
	}
	dp := &dokploy.Istemci{Taban: dokployAdresi, Anahtar: gizli.dokployAnahtari}

	ag := &ajan.Ajan{
		GitHub:      gh,
		Dogrulayici: &kayit.Dogrulayici{GitHub: gh, Gunluk: g, AjanSurumu: surum},
		Gunluk:      g,
		Kapilar:     kilit.Kapilar{Birimler: kilit.Systemd{}},
		OrtakKilit:  kilit.OrtakKilit,
		ProcLocks:   kilit.ProcLocks,
		Dokploy:     dp,
		Denetci: &sunucu.Denetci{Dokploy: dp, Docker: dk, GHCR: &ghcr.Istemci{}, Saglik: sunucu.HTTPSaglik{},
			Iz: sunucu.GitHubIz{}, SaglikAraligi: 5 * time.Second},
		Motorlar:       motor.Motorlar(),
		Tam:            tam,
		Cikti:          cikti,
		YenidenDenetle: a.yenidenDenetle,
	}
	fmt.Fprintf(cikti, "skylab-deployer %s gölge kipte başladı (yazım yok)\n", surum)
	_ = tam.Yaz("başladı: sürüm %s, gölge kip", surum)
	if komut == "bir-kez" {
		ag.SurenleriSur(ctx, ag.Yokla(ctx))
		ag.SonraKos(ctx)
		return nil
	}
	return ag.Calis(ctx, a.aralik)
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
