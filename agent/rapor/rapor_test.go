package rapor

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Kabul: özet satırlarında IP, e-posta ya da değer deseni yok. Satır kuran her yol düşmanca girdiyle denenir.
func TestOzetSatirlarindaIPEpostaDegerYok(t *testing.T) {
	kotu := []string{
		"bağlantı reddedildi: dial tcp 192.0.2.10:3001",
		"dial tcp [2001:db8::1]:443: connect: refused",
		"sunucu fe80::1 yanıt vermedi",
		"alıcı ops@example.com",
		"DATABASE_URL=postgres://u:p@db/x",
		"anahtar " + "ghs" + "_0123456789abcdefghijklmnopqrstuvwxyzAB", // sahte; depoda bitişik yazılmaz (gitleaks)
		"https://mail.example.org/api/health?token=x",
		"saat 12:30:00",
		`"değer"`,
		"çok satır\nikinci",
		strings.Repeat("a ", 150),
	}
	ipv4 := regexp.MustCompile(`[0-9]{1,3}(\.[0-9]{1,3}){3}`)
	eposta := regexp.MustCompile(`\S+@\S+`)
	for _, k := range kotu {
		s := Yeni("hazirlik", "skymail-frontend", Kaldi, k)
		for _, m := range []string{s.Metin(), DurumAciklamasi(s), Ozet([]Satir{s})} {
			if ipv4.MatchString(m) || eposta.MatchString(m) || strings.Contains(m, "=") || strings.Contains(m, "::") ||
				strings.Contains(m, "ghs_") || strings.Contains(m, "://") || strings.Contains(m, "12:30:00") {
				t.Errorf("%q → %q", k, m)
			}
		}
		if s.Ileti != GizliIleti {
			t.Errorf("%q gizlenmedi", k)
		}
	}
	// İzinli iletiler aynen geçer.
	for _, iyi := range []string{
		"koşan özet GHCR :production ile aynı (d34db33fc0de)",
		"2/2 görev sağlıklı; Swarm güncellemesi tamam",
		"bekle: gece-yedegi",
		"plan özeti tutmuyor — kayıt reddedildi",
		"dış sağlık 3/3 (200)",
	} {
		if s := Yeni("dogrula", "skymail-frontend", Gecti, iyi); s.Ileti != iyi {
			t.Errorf("izinli ileti gizlendi: %q", iyi)
		}
	}
	// Adım ve ürün adları da serbest metin taşıyamaz.
	if s := Yeni("adım 192.0.2.1", "ops@example.com", Gecti, ""); strings.Contains(s.Metin(), "192") || strings.Contains(s.Metin(), "@") {
		t.Errorf("ad alanı sızdı: %q", s.Metin())
	}
}

func TestKisaOzetVeAciklama(t *testing.T) {
	if KisaOzet("sha256:"+strings.Repeat("ab", 32)) != "abababababab" || KisaOzet("x y") != "?" {
		t.Fatal("kısa özet")
	}
	s := Yeni("dogrula", "skymail-frontend", Gecti, strings.Repeat("ç", 190))
	if n := len([]rune(DurumAciklamasi(s))); n > 140 {
		t.Fatalf("açıklama %d karakter", n)
	}
}

func TestTamGunluk(t *testing.T) {
	d := filepath.Join(t.TempDir(), "log")
	tg := &TamGunluk{Dizin: d, Saat: func() time.Time { return time.Date(2026, 12, 8, 1, 2, 3, 0, time.UTC) }}
	if err := tg.Yaz("hata: %v", "dial tcp 192.0.2.10:3001\nikinci"); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(d)
	ff, err := os.Stat(filepath.Join(d, "2026-12-08.log"))
	if err != nil || fi.Mode().Perm() != 0o700 || ff.Mode().Perm() != 0o600 {
		t.Fatalf("izinler %v %v %v", fi.Mode(), ff, err)
	}
	b, _ := os.ReadFile(filepath.Join(d, "2026-12-08.log"))
	if strings.Count(string(b), "\n") != 1 {
		t.Fatalf("satır bölündü: %q", b)
	}
}

func TestRotatorUyarisi(t *testing.T) {
	var yol string
	var arg []string
	var girdi []byte
	r := RotatorUyarisi{Komut: func(_ context.Context, y string, a []string, g []byte) error { yol, arg, girdi = y, a, g; return nil }}
	if err := r.Gonder(context.Background(), "yayın ajanı: skymail-frontend KALDI", []Satir{Yeni("dogrula", "skymail-frontend", Kaldi, "dial tcp 192.0.2.1:1")}); err != nil {
		t.Fatal(err)
	}
	if yol != VarsayilanRotator || len(arg) != 2 || arg[0] != "--send-alert" {
		t.Fatalf("%s %v", yol, arg)
	}
	if strings.Contains(string(girdi), "192.0.2.1") {
		t.Fatalf("posta gövdesi adres taşıyor: %q", girdi)
	}
	if err := r.Gonder(context.Background(), "konu x=y", nil); err == nil {
		t.Fatal("izinsiz konu gönderildi")
	}
}

func TestGercekBoyTokenVeGizliBicimler(t *testing.T) {
	kotu := []string{
		"token ghs_" + strings.Repeat("aB3", 12), // GitHub kurulum token'ı, 40 karakter
		"ghp_" + strings.Repeat("Zz9", 12),       // kişisel token
		"github_pat_11ABCDEFG",                   // ince taneli kişisel token öneki
		"anahtar " + strings.Repeat("Ab1_-", 8),  // Cloudflare biçiminde 40 karakter
		"hvs.CAESIabc",                           // OpenBao token'ı
		"eyJhbGciOiJSUzI1NiJ9",                   // JWT başı
		"AKIA" + "ABCDEFGHIJKLMNOP",              // AWS anahtar kimliği (sahte; bitişik yazılmaz)
		"１９２.１６８.１.１",                            // tam genişlikte IP
		"۱۹۲.۱۶۸.۱.۱",                            // Arapça-Hint rakamlarla IP
		"makine ip-10-0-0-5 yanıt vermedi",       // IP taşıyan makine adı
		"ｇｈｓ_ｘ",                                  // tam genişlikte harfler
		"Ωmega",                                  // Latin olmayan harf
	}
	for _, k := range kotu {
		if Temiz(k) == nil {
			t.Errorf("geçti: %q", k)
		}
	}
	// Tam commit ve özet de geçmez: rastgele onaltılık bir sırla aynı biçimdedir; public metinde kısaltma kullanılır.
	for _, k := range []string{"commit " + strings.Repeat("a1", 20), "özet " + strings.Repeat("c", 64), "anahtar " + strings.Repeat("0f", 32)} {
		if Temiz(k) == nil {
			t.Errorf("uzun onaltılık geçti: %q", k)
		}
	}
	for _, iyi := range []string{
		"commit " + KisaOzet(strings.Repeat("a1", 20)),
		"özet " + KisaOzet("sha256:"+strings.Repeat("c", 64)),
		"İş akışı ağır, çağrı şimdi ölçülüyor; ÖÇŞĞÜ",
	} {
		if err := Temiz(iyi); err != nil {
			t.Errorf("izinli ileti reddedildi: %q (%v)", iyi, err)
		}
	}
}

// Satır Yeni'den geçmeden kurulsa bile yazılırken bütün alanlar süzülür.
func TestDogrudanKurulanSatirSuzulur(t *testing.T) {
	s := Satir{Adim: "10.0.0.5", Urun: "ops@example.com", Sonuc: "x=y", Ileti: "ghs_" + strings.Repeat("a", 36)}
	m := s.Metin()
	for _, yasak := range []string{"10.0.0.5", "@", "=", "ghs_"} {
		if strings.Contains(m, yasak) {
			t.Fatalf("%q sızdı: %q", yasak, m)
		}
	}
	if err := (RotatorUyarisi{Komut: func(context.Context, string, []string, []byte) error { return nil }}).Gonder(context.Background(), "--to x", nil); err == nil {
		t.Fatal("seçenek gibi başlayan konu gönderildi")
	}
}
