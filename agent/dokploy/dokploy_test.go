package dokploy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const hedef = "sky-lab-production-skymail-frontend-iarzm2"

// Dokploy 0.30.7 project.all içinde görünen adı verir. İki projenin ortam adı da production olabilir.
const liste = `[
	{"projectId":"sb","name":"SKY LAB Sandbox","environments":[{"name":"production","environmentId":"es","isDefault":true,"applications":[{"applicationId":"sandbox","name":"posta"}]}]},
	{"projectId":"pr","name":"SKY LAB Production","environments":[
		{"name":"production","environmentId":"test","isDefault":false,"applications":[{"applicationId":"diger","name":"posta"}]},
		{"name":"production","environmentId":"ep","isDefault":true,"applications":[
			{"applicationId":"a1","name":"posta","applicationStatus":"done"},
			{"applicationId":"a2","name":"skymail-frontend","applicationStatus":"done"}]}]}]`

const posta = `{"applicationId":"a1","name":"posta","environmentId":"ep","serverId":null,"appName":"` + hedef + `","env":"GIZLI_DEGER"}`
const baska = `{"applicationId":"a2","name":"skymail-frontend","environmentId":"ep","serverId":null,"appName":"baska"}`

func sahteDokploy(t *testing.T, proje, ilk, ikinci string) *Istemci {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("yalnız GET: %s", r.Method)
		}
		switch r.URL.RequestURI() {
		case "/api/project.all":
			fmt.Fprint(w, proje)
		case "/api/application.one?applicationId=a1":
			fmt.Fprint(w, ilk)
		case "/api/application.one?applicationId=a2":
			if ikinci == "" {
				http.Error(w, "GIZLI_DEGER", http.StatusNotFound)
				return
			}
			fmt.Fprint(w, ikinci)
		default:
			t.Errorf("kapsam dışı istek: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return &Istemci{Taban: s.URL, Anahtar: func(context.Context, bool) (string, error) { return "deneme", nil }}
}

func TestUygulamaKimligi(t *testing.T) {
	i := sahteDokploy(t, liste, posta, baska)
	if id, err := i.UygulamaKimligi(t.Context(), hedef); err != nil || id != "a1" {
		t.Fatalf("görünen ad ile servis adı farklı: %q %v", id, err)
	}
	for ad, tc := range map[string]struct{ proje, ilk, ikinci string }{
		"başka proje":                   {strings.Replace(liste, "SKY LAB Production", "Başka", 1), posta, baska},
		"iki proje":                     {strings.Replace(liste, "SKY LAB Sandbox", "SKY LAB Production", 1), posta, baska},
		"aynı proje kimliği":            {strings.Replace(liste, `"sb"`, `"pr"`, 1), posta, baska},
		"aynı ortam kimliği":            {strings.Replace(liste, `"es"`, `"ep"`, 1), posta, baska},
		"ortam başka projede":           {strings.Replace(liste, `"ep"`, `"ep","projectId":"sb"`, 1), posta, baska},
		"uygulama iki ortamda":          {strings.Replace(liste, `"sandbox"`, `"a1"`, 1), posta, baska},
		"varsayılan yok":                {strings.ReplaceAll(liste, `"isDefault":true`, `"isDefault":false`), posta, baska},
		"iki varsayılan":                {strings.Replace(liste, "false", "true", 1), posta, baska},
		"tekrarlı kimlik":               {strings.Replace(liste, "a2", "a1", 1), posta, baska},
		"geçersiz kimlik":               {strings.Replace(liste, "a2", "a/b", 1), posta, baska},
		"yanlış kimlik":                 {liste, strings.Replace(posta, "a1", "a2", 1), baska},
		"yanlış ortam":                  {liste, strings.Replace(posta, `"ep"`, `"es"`, 1), baska},
		"görünen ad değişti":            {liste, strings.Replace(posta, "posta", "yeni", 1), baska},
		"uzak sunucu":                   {liste, strings.Replace(posta, "null", `"uzak"`, 1), baska},
		"sunucu bilinmiyor":             {liste, strings.Replace(posta, `"serverId":null,`, "", 1), baska},
		"aynı servis adı":               {liste, posta, strings.Replace(baska, "baska", hedef, 1)},
		"eşleşmeden sonra okuma hatası": {liste, posta, ""},
		"sahte liste eşleşmesi":         {strings.Replace(liste, `"a1"`, `"a1","appName":"`+hedef+`"`, 1), strings.Replace(posta, hedef, "farkli", 1), baska},
	} {
		t.Run(ad, func(t *testing.T) {
			i := sahteDokploy(t, tc.proje, tc.ilk, tc.ikinci)
			if id, err := i.UygulamaKimligi(t.Context(), hedef); err == nil || id != "" || strings.Contains(err.Error(), "GIZLI_DEGER") {
				t.Fatalf("güvenle durmadı: %q %v", id, err)
			}
		})
	}
}

func TestUygulamaKimligiYenidenKurulum(t *testing.T) {
	var tur atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/project.all" {
			fmt.Fprintf(w, `[{"projectId":"pr","name":"SKY LAB Production","environments":[{"environmentId":"ep","isDefault":true,"applications":[{"applicationId":"a%d","name":"posta"}]}]}]`, tur.Add(1))
			return
		}
		id := fmt.Sprintf("a%d", tur.Load())
		if r.URL.Query().Get("applicationId") != id {
			t.Error("eski kimlik tekrar okundu")
		}
		fmt.Fprint(w, strings.Replace(posta, "a1", id, 1))
	}))
	defer s.Close()
	i := &Istemci{Taban: s.URL, Anahtar: func(context.Context, bool) (string, error) { return "deneme", nil }}
	for _, beklenen := range []string{"a1", "a2"} {
		if id, err := i.UygulamaKimligi(t.Context(), hedef); err != nil || id != beklenen {
			t.Fatalf("beklenen %s, gelen %q %v", beklenen, id, err)
		}
	}
}

func TestDokployYonlendirmeIzlemez(t *testing.T) {
	var ikinci atomic.Int32
	hedef := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		ikinci.Add(1)
		fmt.Fprint(w, "[]")
	}))
	defer hedef.Close()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "deneme" {
			t.Error("ilk istek anahtarsız")
		}
		w.Header().Set("Location", hedef.URL+"/hedef")
		if r.URL.Path == "/api/bozuk" {
			w.Header().Set("Location", "/hedef%zz")
		}
		w.WriteHeader(http.StatusTemporaryRedirect)
		fmt.Fprint(w, "ham-govde")
	}))
	defer s.Close()
	for _, h := range []*http.Client{nil, s.Client()} {
		i := &Istemci{Taban: s.URL, HTTP: h, Anahtar: func(context.Context, bool) (string, error) { return "deneme", nil }}
		var hata *HTTPHatasi
		if err := i.Ulasilabilir(t.Context()); !errors.As(err, &hata) || hata.Kod != http.StatusTemporaryRedirect || ikinci.Load() != 0 {
			t.Errorf("yönlendirme reddedilmedi: %v, ikinci istek sayısı %d", err, ikinci.Load())
		}
		if err := i.Oku(t.Context(), "bozuk", nil, nil); err == nil || strings.Contains(err.Error(), "/hedef") || strings.Contains(err.Error(), "ham-govde") {
			t.Error("bozuk yönlendirme kabul edildi veya hata metninde yanıt bilgisi var")
		}
		if h != nil && h.CheckRedirect != nil {
			t.Error("paylaşılan istemci değiştirildi")
		}
	}
}

func TestOkuma(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("yalnız GET: %s", r.Method)
		}
		if r.Header.Get("x-api-key") != "anahtar-gizli" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/project.all":
			fmt.Fprint(w, liste)
		case "/api/application.one":
			_, _ = w.Write([]byte(`{"applicationId":"a1","appName":"x","dockerImage":"ghcr.io/o/x@sha256:1","sourceType":"docker","username":"","registryUrl":null,"registryId":"r1","env":"SIR=deger"}`))
		case "/api/deployment.all":
			_, _ = w.Write([]byte(`[{"status":"done","createdAt":"2026-12-01T00:00:00.000Z"},{"status":"running","createdAt":"2026-12-08T00:00:00.000Z"}]`))
		}
	}))
	defer s.Close()
	i := &Istemci{Taban: s.URL, Anahtar: func(context.Context, bool) (string, error) { return "anahtar-gizli", nil }}
	ctx := context.Background()
	u, err := i.Uygulama(ctx, "a1")
	if err != nil || u.Kaynak != "docker" || !u.KimlikVar {
		t.Fatalf("%+v %v", u, err)
	}
	if d, ok, err := i.SonDagitim(ctx, "a1"); err != nil || !ok || d.Durum != "running" {
		t.Fatalf("son dağıtım %+v %v %v", d, ok, err)
	}
	// Anahtar döndü: ilk istek 401, ajan anahtarı tazeleyip bir kez yeniden dener.
	tazeleme := 0
	i.Anahtar = func(_ context.Context, taze bool) (string, error) {
		if taze {
			tazeleme++
			return "anahtar-gizli", nil
		}
		return "eski-gizli", nil
	}
	if err := i.Ulasilabilir(ctx); err != nil || tazeleme != 1 {
		t.Fatalf("tazeleme: %v %d", err, tazeleme)
	}
	i.Anahtar = func(context.Context, bool) (string, error) { return "yanlis-gizli", nil }
	if err := i.Ulasilabilir(ctx); err == nil || strings.Contains(err.Error(), "gizli") {
		t.Fatalf("yanlış anahtar: %v", err)
	}
}

func TestOrtamdaMi(t *testing.T) {
	for ortam, bek := range map[string]bool{
		`"A=1\nGOC=apply\nB=2"`:         true,
		`"  export GOC = \"apply\" \r"`: true,
		`"GOC='apply'"`:                 true,
		`"GOC=off"`:                     false,
		`"GOC=apply\nGOC=off"`:          false,
		`"#GOC=apply"`:                  false,
		`"XGOC=apply\nGOC_2=apply"`:     false,
		`"GOC=${{vault.goc}}"`:          false,
		`""`:                            false,
		`null`:                          false,
	} {
		i := sahteDokploy(t, liste, `{"applicationId":"a1","env":`+ortam+`}`, baska)
		if v, err := i.OrtamdaMi(t.Context(), "a1", "GOC", "apply", false); err != nil || v != bek {
			t.Errorf("%s: %v %v", ortam, v, err)
		}
		// Yazılı değilken geçerli değeri istenen olan üründe yalnız başka bir değer yazılıysa tutmaz.
		baskasi := strings.Contains(ortam, "GOC=off") || strings.Contains(ortam, "vault")
		if v, err := i.OrtamdaMi(t.Context(), "a1", "GOC", "apply", true); err != nil || v == baskasi {
			t.Errorf("%s, yokken: %v %v", ortam, v, err)
		}
	}
	if _, err := sahteDokploy(t, liste, `{"applicationId":"baska","env":"GOC=apply"}`, baska).OrtamdaMi(t.Context(), "a1", "GOC", "apply", true); err == nil {
		t.Error("başka uygulamanın ortamı kabul edildi")
	}
}
