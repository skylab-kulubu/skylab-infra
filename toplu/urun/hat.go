package urun

import (
	"strings"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

// Akis bir GitHub iş akışıdır.
type Akis struct{ Ad, Yol string }

// Hat ürünün iş akışlarında aranan işlerdir.
type Hat struct {
	// Test dal korumasının işini (Urun.Gate) koşan akıştır, Imaj imajı derleyen ve terfi ettiren. İkisi aynı akış olabilir.
	Test, Imaj Akis
	// Main koşusunda Kanit imajı yayımlayıp derleme kanıtını yazan iştir, Sandbox onu sandbox'a koyan. Sandbox'ı olmayan
	// üründe boştur.
	Kanit, Sandbox string
	// Production koşusunda Terfi test edilmiş imajı production etiketine taşır. Önce KanitAdimi, sonra TerfiAdimi koşar.
	Terfi, KanitAdimi, TerfiAdimi string
	// Derleme, production koşusunda atlanmış olması gereken işlerdir: koşsalardı imaj yeniden derlenmiş olurdu.
	Derleme []string
	// Matris, aynı akışta başka imajlar da derleniyorsa bütün imaj işlerinin ortak ön ekidir. Bu ürününkiler Is ile başlar.
	Matris, Is string
	// KendiDagitimi ürünün kendi akışında dağıtım isteyen iştir. Yayınlanan kaynağın main koşusunda duruyorsa plan durur:
	// production dalı ilerleyince ajandan önce ikinci bir dağıtım isterdi.
	KendiDagitimi string
	// Imzalayan derleme kanıtını imzalayan iş akışıdır (<sahip>/<depo>/<yol>).
	Imzalayan string
	// TekPlatform: GHCR etiketi imaj dizinini değil tek imajı gösterir.
	TekPlatform bool
}

var (
	checks = Akis{"Checks", ".github/workflows/checks.yml"}
	ghcr   = Akis{"GHCR", ".github/workflows/ghcr.yml"}
)

// ortakHat ortak imaj akışını (e-skylab ghcr-yayin.yml) is adlı işten çağıran üründür. Ürün birden çok imaj derliyorsa is
// matrisin bu imaja düşen koludur, örneğin "image (core-backend)".
func ortakHat(is string) Hat {
	h := Hat{
		Test: checks, Imaj: ghcr,
		Kanit: is + " / kanit", Sandbox: is + " / sandbox",
		Terfi:      is + " / terfi",
		KanitAdimi: "Test edilmiş imajın kanıtını doğrula (attestation)",
		TerfiAdimi: "Test edilmiş imajı terfi ettir (yeniden derleme yok)",
		Derleme:    []string{is + " / derle"},
		Is:         is,
		Imzalayan:  politika.Sahip + "/e-skylab/.github/workflows/ghcr-yayin.yml",
	}
	if matris, _, var_ := strings.Cut(is, "("); var_ {
		h.Matris = matris + "("
	}
	return h
}

// hesapMerkeziHatti: test, derleme ve terfi tek akıştadır, kanıtı da o akış imzalar.
var hesapMerkeziHatti = Hat{
	Test: Akis{"CI", ".github/workflows/ci.yml"}, Imaj: Akis{"CI", ".github/workflows/ci.yml"},
	Kanit:         "publish",
	Terfi:         "promote",
	KanitAdimi:    "Verify the tested image's attestation",
	TerfiAdimi:    "Promote the tested main image to production",
	Derleme:       []string{"image", "publish"},
	KendiDagitimi: "deploy",
	Imzalayan:     politika.Sahip + "/account-center/.github/workflows/ci.yml",
	TekPlatform:   true,
}
