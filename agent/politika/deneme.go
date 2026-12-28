//go:build tumlesik

package politika

// DenemeKatalogu ürün listesini değiştirir ve eskisini geri getiren işlevi verir. Yalnız "tumlesik" etiketli test
// derlemesinde vardır; ajanın yayınlanan ikilisi etiketsiz derlenir, onda liste değişemez.
func DenemeKatalogu(l ...Urun) (geri func()) {
	eski := katalog
	katalog = l
	return func() { katalog = eski }
}
