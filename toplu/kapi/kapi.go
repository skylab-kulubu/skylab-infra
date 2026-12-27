// Package kapi, planı durduran denetimin sabit bir listedeki adını taşır.
// Günlüğe bu ad ve varsa Acik ile yazılmış neden girer. Alttaki hata yanıt,
// adres veya jeton içerebileceği için dışarı aktarılmaz.
package kapi

import "errors"

// Kapi bir sayıdır. Böylece dışarıdan gelen bir metin kapı adı olamaz.
type Kapi uint8

const (
	Kaynak Kapi = iota + 1
	Kapsam
	Etiket
	Test
	Imaj
	Imza
	Sandbox
	Goc
	Surum
)

var adlar = map[Kapi]string{
	Kaynak: "kaynak", Kapsam: "kapsam", Etiket: "etiket", Test: "test",
	Imaj: "imaj", Imza: "imza", Sandbox: "sandbox", Goc: "göç", Surum: "sürüm",
}

type hata struct {
	kapi  Kapi
	neden error
}

func (h *hata) Error() string { return h.neden.Error() }
func (h *hata) Unwrap() error { return h.neden }

// Hata nedeni bu kapıya bağlar. Hata metni değişmez, nil hata nil kalır.
func (k Kapi) Hata(neden error) error {
	if neden == nil {
		return nil
	}
	return &hata{k, neden}
}

// Bul hatanın bağlandığı kapıyı verir. Kapı yoksa sıfır döner.
func Bul(err error) Kapi {
	var h *hata
	if !errors.As(err, &h) {
		return 0
	}
	return h.kapi
}

// Adi aynı kapının adını verir. Kapısı olmayan ya da listede bulunmayan
// hatada boş döner.
func Adi(err error) string { return adlar[Bul(err)] }

// acik nedeni günlüğe yazılabilen hatadır.
type acik struct {
	metin string
	neden error
}

func (a *acik) Error() string { return a.metin }
func (a *acik) Unwrap() error { return a.neden }

// Acik ne olduğunu ve ne yapılacağını söyleyen bir hata verir. metin bu depoda
// yazılmış sabit bir cümledir, değişken olarak en çok göç sürümü ya da PR numarası taşır.
// Yanıttan veya dosyadan gelen metin buraya yazılmaz. neden varsa gizli kalır.
func Acik(metin string, neden error) error { return &acik{metin, neden} }

// AcikNeden hatanın günlüğe yazılabilen nedenidir. Yoksa boş döner.
func AcikNeden(err error) string {
	var a *acik
	if !errors.As(err, &a) {
		return ""
	}
	return a.metin
}
