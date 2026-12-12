package kilit

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestSystemdCakismaKapisi(t *testing.T) {
	const (
		aciklama    = "SKY LAB toplu: yaz"
		servis      = "yaz.service loaded deactivating stop-sigterm "
		zamanlayici = "geri.timer loaded active waiting "
		diger       = "skylab-deployer.service loaded active running SKY LAB yayın ajanı\n" +
			"skylab-deployer-yaz.service loaded activating start start SKY LAB kendi işi\n" +
			"skylab-ajan-okuma-x.service loaded active running Plan\n" +
			"bekci.service loaded active running SKY LAB: sertifika bekçisi\n"
	)
	for _, c := range []struct {
		ad, liste, gercek, gecici, neden string
	}{
		{"boş liste", "", "", "", ""},
		{"ajan ve diğer işler", diger, "", "", ""},
		{"iş sütunu yok", servis + aciklama, "", "yes", NedenSihirbaz},
		{"durduruluyor", servis + "stop    " + aciklama, aciklama, "yes", NedenSihirbaz},
		{"başlatılıyor", "yaz.service loaded activating start start " + aciklama, aciklama, "yes", NedenSihirbaz},
		{"yenileniyor", "yaz.service loaded reloading reload reload " + aciklama, aciklama, "yes", NedenSihirbaz},
		{"karma listede zamanlayıcı", diger + zamanlayici + "start " + aciklama, aciklama, "yes", NedenSihirbaz},
		{"kalıcı", servis + "stop " + aciklama, aciklama, "no", ""},
		{"etkin değil", "yaz.service loaded inactive dead " + aciklama, "", "", ""},
		{"servis veya zamanlayıcı değil", "yaz.socket loaded active listening " + aciklama, "", "", ""},
		{"stop açıklamaya ait", servis + "stop " + aciklama, "stop " + aciklama, "", ""},
		{"yanlış önek", servis + "Diğer " + aciklama, "Diğer " + aciklama, "", ""},
		{"farklı boşluk", servis + "SKY  LAB toplu: yaz", "", "", ""},
		{"liste okunamadı", "hata", "", "", NedenOkunamadi},
		{"yarım satır", diger + "yaz.service loaded", "", "", NedenOkunamadi},
		{"açıklama okunamadı", servis + "stop " + aciklama, "hata", "", NedenOkunamadi},
		{"açıklama boş", servis + "stop " + aciklama, "", "", NedenOkunamadi},
		{"açıklama değişti", servis + "stop " + aciklama, "Başka", "", NedenOkunamadi},
		{"açıklama kısaldı", servis + "stop " + aciklama, "toplu: yaz", "", NedenOkunamadi},
		{"geçicilik okunamadı", servis + aciklama, "", "hata", NedenOkunamadi},
		{"geçicilik boş", servis + aciklama, "", "", NedenOkunamadi},
		{"geçicilik bozuk", servis + aciklama, "", "maybe", NedenOkunamadi},
		{"geçicilik belirsiz", servis + aciklama, "", "yes\nno", NedenOkunamadi},
	} {
		t.Run(c.ad, func(t *testing.T) {
			_, _, k, _, _ := evreKur(t)
			k.Birimler = Systemd{Komut: func(_ context.Context, ad string, arg ...string) ([]byte, error) {
				var sonuc string
				switch ad + " " + strings.Join(arg, " ") {
				case "systemctl list-units --type=service,timer --state=active,activating,deactivating,reloading --plain --no-legend --no-pager --full":
					sonuc = c.liste
				case "systemctl show --property=Description --value -- yaz.service", "systemctl show --property=Description --value -- geri.timer":
					sonuc = c.gercek
				case "systemctl show --property=Transient --value -- yaz.service", "systemctl show --property=Transient --value -- geri.timer":
					sonuc = c.gecici
				default:
					t.Fatalf("beklenmeyen sorgu %s %v", ad, arg)
				}
				if sonuc == "hata" {
					return nil, errors.New("okunamadı")
				}
				return []byte(sonuc + "\n"), nil
			}}
			kr := k.Denetle(context.Background())
			if kr.Bekle != (c.neden != "") || strings.Join(kr.Nedenler, ",") != c.neden {
				t.Fatalf("karar %+v, beklenen neden %q", kr, c.neden)
			}
		})
	}
}

func TestEvreSystemdOkunanaVeYaziciBiteneKadarBekler(t *testing.T) {
	kl, sahip, k, saat, bildirim := evreKur(t)
	denetim := 0
	k.Birimler = Systemd{Komut: func(_ context.Context, _ string, arg ...string) ([]byte, error) {
		if arg[0] == "list-units" {
			denetim++
			if denetim > 2 {
				return nil, nil
			}
			return []byte("yaz.service loaded deactivating stop-sigterm stop SKY LAB toplu: yaz\n"), nil
		}
		if arg[1] == "--property=Description" {
			return []byte("SKY LAB toplu: yaz\n"), nil
		}
		if denetim == 1 {
			return nil, nil
		}
		return []byte("yes\n"), nil
	}}
	b := VarsayilanBekleme()
	b.Saat, b.Uyu = saat.simdi, saat.uyu
	b.Bildir = func(n string) {
		*bildirim = append(*bildirim, n)
		if _, err := os.Stat(sahip); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("beklerken sahip satırı yazıldı")
		}
	}
	yazdi := 0
	err := Evre(context.Background(), kl, sahip, k, b, "x", func(context.Context) error { yazdi++; return nil })
	beklenen := []string{"çakışan iş bekleniyor: " + NedenOkunamadi, "çakışan iş bekleniyor: " + NedenSihirbaz}
	if err != nil || yazdi != 1 || denetim != 3 || !slices.Equal(*bildirim, beklenen) {
		t.Fatalf("hata %v, yazdı %d, denetim %d, bildirim %v", err, yazdi, denetim, *bildirim)
	}
}
