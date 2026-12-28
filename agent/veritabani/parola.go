package veritabani

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
)

// Parola sahip girişinin bir kerelik parolasıdır. Hangi biçimle basılırsa basılsın ya da JSON'a yazılırsa yazılsın değeri
// görünmez. Adres tutulur: gömüldüğü bir yapı basılınca da değer çıkmaz.
type Parola struct{ deger *string }

const gizliMetin = "[gizli]"

func (Parola) String() string   { return gizliMetin }
func (Parola) GoString() string { return gizliMetin }

// Ver parolanın kendisidir. Yalnız göç işinin kök kullanıcıya özel ortam dosyasına yazılır; giriş kapanınca boş döner.
func (p Parola) Ver() string {
	if p.deger == nil {
		return ""
	}
	return *p.deger
}

func (p Parola) sil() { *p.deger = "" }

// yeniParola 32 rastgele baytı onaltılık yazar: adrese kaçış gerektirmeden girer.
func yeniParola() Parola {
	var b [32]byte
	_, _ = rand.Read(b[:]) // hata dönmez; okuyamazsa süreci bitirir
	s := hex.EncodeToString(b[:])
	return Parola{&s}
}

// dogrulayici parolanın Postgres'te saklanan halidir (SCRAM-SHA-256). Burada hesaplanır ki parolanın kendisi veritabanı
// sunucusuna hiç gitmesin: sunucunun günlüğüne ya da etkinlik görünümüne düşebilecek tek şey, parolayı vermeyen bu değerdir.
func (p Parola) dogrulayici() (string, error) {
	const tur = 4096 // Postgres'in kendi değeri
	var tuz [16]byte
	_, _ = rand.Read(tuz[:])
	anahtar, err := pbkdf2.Key(sha256.New, p.Ver(), tuz[:], tur, sha256.Size)
	if err != nil {
		return "", fmt.Errorf("parola doğrulayıcısı: %w", err)
	}
	mac := func(ad string) []byte {
		h := hmac.New(sha256.New, anahtar)
		h.Write([]byte(ad))
		return h.Sum(nil)
	}
	saklanan := sha256.Sum256(mac("Client Key"))
	b64 := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", tur, b64(tuz[:]), b64(saklanan[:]), b64(mac("Server Key"))), nil
}
