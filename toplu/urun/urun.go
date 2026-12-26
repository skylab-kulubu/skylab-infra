// Package urun toplu yayının tanıdığı ürünlerin GitHub ve sandbox tarafıdır. Ürünün production'daki yerini ajanın kataloğu
// (agent/politika) söyler, iki tabloda aynı ad aynı üründür.
package urun

import (
	"net/http"

	"github.com/skylab-kulubu/skylab-infra/agent/politika"
)

type Urun struct {
	Ad string // Deponun ve imajın adı.
	// Gate checks.yml akışında dal korumasının istediği iştir.
	Gate string
	// SandboxSaglik sandbox'ın sağlık adresidir, sağlıklıyken SandboxKod döner.
	SandboxSaglik string
	SandboxKod    int
	// SandboxSayfa sandbox'ın derlemenin commit'ini taşıyan sayfasıdır (dpl=<commit>).
	SandboxSayfa string
}

var tablo = []Urun{{
	Ad: "skymail-frontend", Gate: "checks",
	SandboxSaglik: "https://sandbox-mail.yildizskylab.com/api/health", SandboxKod: http.StatusOK,
	SandboxSayfa: "https://sandbox-mail.yildizskylab.com/login",
}}

// Bul tablodan ürünü bulur.
func Bul(ad string) (Urun, bool) {
	for _, u := range tablo {
		if u.Ad == ad {
			return u, true
		}
	}
	return Urun{}, false
}

// Depo GitHub deposunun tam adıdır.
func (u Urun) Depo() string { return politika.Sahip + "/" + u.Ad }

// Imaj ürünün etiketsiz GHCR imajıdır.
func (u Urun) Imaj() string { return "ghcr.io/" + u.Depo() }
