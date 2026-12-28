package fark

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/motor"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
)

// Olcer ayar motorunun salt okur yarısıdır.
type Olcer interface {
	Ad() string
	Drift(ctx context.Context, g motor.Girdi) (motor.Plan, error)
}

// Motor ayar motorunun salt okur yarısını kaynağa çevirir. girdi main'in başındaki içeriktir; acik plan satırının
// herkese açık issue'ya yazılabilecek kısmını verir, boşsa satır yazılmaz.
func Motor(m Olcer, girdi func(context.Context) (motor.Girdi, error), acik func(ileti string) string) Kaynak {
	return Kaynak{Ad: m.Ad(), Bak: func(ctx context.Context) (Sonuc, error) {
		g, err := girdi(ctx)
		if err != nil {
			return Sonuc{}, err
		}
		p, err := m.Drift(ctx, g)
		// Motorun beklettiği satır (canlıda olmayan servis girişi) plana girmez ve planı doldurmaz; ama yeni bir giriş mi
		// bekleniyor, var olan mı silindi, motor bilemez. İkisi de farktır.
		bekleyen := ""
		for _, x := range p.Satirlar {
			if x.Sonuc == rapor.Bekle {
				bekleyen += "\n" + x.Ileti
			}
		}
		switch {
		case err != nil:
			return Sonuc{}, err
		case p.Kapali:
			return Sonuc{Durum: Kapali, Neden: "motor bu ajanda açık değil"}, nil
		case p.Bos && !p.Durdu && bekleyen == "":
			return Sonuc{Durum: FarkYok}, nil
		}
		s := Sonuc{Durum: Fark, Iz: p.Ozet() + bekleyen, Satirlar: p.Satirlar}
		for _, x := range p.Satirlar {
			if a := acik(x.Ileti); a != "" {
				s.Acik = append(s.Acik, a)
			}
		}
		return s, nil
	}}
}

var reTofuKaynagi = regexp.MustCompile(`^[^:()]+(?: \(dizinli\))?: [\p{L} ]+`)

// TofuAcik kaynağın türünü, adını ve eylemi bırakır; değişen özniteliklerin adları yalnız postaya gider.
func TofuAcik(ileti string) string { return strings.TrimSpace(reTofuKaynagi.FindString(ileti)) }

var reRabbitAcik = regexp.MustCompile(`^(tanımda olmayan )?(exchange|kuyruk|bağ|policy)(:| [^(])`)

// RabbitmqAcik yalnız exchange, kuyruk, bağ ve policy satırlarını bırakır; adı bunlardan biri olan bir servisin satırı
// parantezle sürer. Kullanıcı, izin, vhost ve çalışma parametresi
// farkı bir erişim açığını tarif edebilir; yalnız postaya gider.
func RabbitmqAcik(ileti string) string {
	if reRabbitAcik.MatchString(ileti) {
		return ileti
	}
	return ""
}

// sonucOmru: başka bir gece denetiminin sonucu bu kadar eskiyse o denetim bu gece koşmamıştır.
const sonucOmru = 24 * time.Hour

// OpenBaoYolu ve KeycloakYolu sunucudaki gece denetimlerinin sonuç dosyalarıdır. İkisi de kendi postasını gönderir.
const (
	OpenBaoYolu  = "/var/lib/openbao-politika-denetim/son"
	KeycloakYolu = "/var/lib/skylab-keycloak-alarm/sapma.state"
)

var reOpenBao = regexp.MustCompile(`^(\S+) (FARK|TAMAM) ([0-9]{1,5})\n?$`)

// OpenBao politika denetiminin son sonucunu okur: "<an> FARK <sayı>" ya da "<an> TAMAM <sayı>".
func OpenBao(yol string, saat func() time.Time) Kaynak {
	return dosyaKaynagi("openbao-politika", yol, saat, func(b []byte) (time.Time, Sonuc, error) {
		m := reOpenBao.FindSubmatch(b)
		if m == nil {
			return time.Time{}, Sonuc{}, errors.New("sonuç satırı beklenen biçimde değil")
		}
		z, err := time.Parse(time.RFC3339, string(m[1]))
		if string(m[2]) == "TAMAM" {
			return z, Sonuc{Durum: FarkYok}, err
		}
		return z, Sonuc{Durum: Fark, Iz: string(m[2]) + " " + string(m[3])}, err
	})
}

var reIz = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Keycloak rol eşlemesi denetiminin durum dosyasını okur (ANAHTAR=değer): LAST_RC 0 fark yok, 1 fark var, 2 ölçülemedi;
// LAST_OK son başarılı ölçümün anı, FP farkın özeti.
func Keycloak(yol string, saat func() time.Time) Kaynak {
	return dosyaKaynagi("keycloak-eslemeler", yol, saat, func(b []byte) (time.Time, Sonuc, error) {
		v := map[string]string{}
		for _, s := range strings.Split(string(b), "\n") {
			if a, d, var_ := strings.Cut(s, "="); var_ {
				v[a] = d
			}
		}
		sn, err := strconv.ParseInt(v["LAST_OK"], 10, 64)
		if err != nil {
			return time.Time{}, Sonuc{}, errors.New("başarılı ölçüm yok")
		}
		z := time.Unix(sn, 0)
		switch {
		case v["LAST_RC"] == "0":
			return z, Sonuc{Durum: FarkYok}, nil
		case v["LAST_RC"] == "1" && reIz.MatchString(v["FP"]):
			return z, Sonuc{Durum: Fark, Iz: v["FP"]}, nil
		}
		return z, Sonuc{}, errors.New("son ölçüm sonuç vermedi")
	})
}

func dosyaKaynagi(ad, yol string, saat func() time.Time, coz func([]byte) (time.Time, Sonuc, error)) Kaynak {
	return Kaynak{Ad: ad, KendiPostasi: true, Bak: func(context.Context) (Sonuc, error) {
		if _, err := os.Stat(filepath.Dir(yol)); errors.Is(err, fs.ErrNotExist) {
			return Sonuc{Durum: Kapali, Neden: "denetim bu sunucuda kurulu değil"}, nil
		}
		f, err := os.Open(yol)
		if err != nil {
			return Sonuc{}, err
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, 64<<10))
		if err != nil {
			return Sonuc{}, err
		}
		z, s, err := coz(b)
		if err != nil {
			return Sonuc{}, fmt.Errorf("%s: %w", yol, err)
		}
		if yas := saat().Sub(z); yas > sonucOmru || yas < -time.Hour {
			return Sonuc{}, fmt.Errorf("%s: son sonuç bu geceden değil", yol)
		}
		return s, nil
	}}
}

// GirdiKur motorların kaynağına main'in başındaki içeriği veren işlevi kurar.
func GirdiKur(bas func(context.Context) (string, error), hazirla func(context.Context, string) (string, error)) func(context.Context) (motor.Girdi, error) {
	return func(ctx context.Context) (motor.Girdi, error) {
		sha, err := bas(ctx)
		if err != nil {
			return motor.Girdi{}, err
		}
		d, err := hazirla(ctx, sha)
		return motor.Girdi{Commit: sha, Dizin: d}, err
	}
}
