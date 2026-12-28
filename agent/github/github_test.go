package github

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/internal/sahtegithub"
)

var (
	anahtarBir sync.Once
	anahtar    *rsa.PrivateKey
)

// denemeAnahtari test başına bir kez üretilir; depoya özel anahtar konmaz (CI-5 gitleaks).
func denemeAnahtari(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	anahtarBir.Do(func() {
		var err error
		anahtar, err = rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
	})
	return anahtar
}

func TestKimlikAyristir(t *testing.T) {
	a := denemeAnahtari(t)
	pkcs1 := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(a)}))
	p8, _ := x509.MarshalPKCS8PrivateKey(a)
	pkcs8 := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: p8}))
	for _, pemMetni := range []string{pkcs1, pkcs8} {
		ham, _ := json.Marshal(map[string]string{"app_id": "1", "client_id": "Iv23deneme", "slug": "skylab-deployer", "private_key": pemMetni, "installation_id": "55"})
		k, err := KimlikAyristir(ham)
		if err != nil {
			t.Fatal(err)
		}
		if k.ClientID != "Iv23deneme" || k.KurulumID != 55 || k.anahtar.N.Cmp(a.N) != 0 {
			t.Fatalf("kimlik %v", k)
		}
		for _, s := range []string{k.String(), fmt.Sprintf("%v", k), fmt.Sprintf("%+v", k), fmt.Sprintf("%#v", k)} {
			if strings.Contains(s, "PRIVATE") || strings.Contains(s, a.N.String()[:20]) {
				t.Fatalf("kimlik metni anahtar taşıyor: %q", s)
			}
		}
	}
	for ad, veri := range map[string]string{
		"JSON değil":      "x",
		"client_id yok":   `{"installation_id":"1","private_key":"x"}`,
		"kurulum yok":     `{"client_id":"a","private_key":"x"}`,
		"PEM değil":       `{"client_id":"a","installation_id":"1","private_key":"gizli-deger-123"}`,
		"PEM türü yanlış": `{"client_id":"a","installation_id":"1","private_key":"-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"}`,
	} {
		_, err := KimlikAyristir([]byte(veri))
		if err == nil {
			t.Fatalf("%s: hata bekleniyordu", ad)
		}
		if strings.Contains(err.Error(), "gizli-deger") {
			t.Fatalf("%s: hata değeri taşıyor: %v", ad, err)
		}
	}
}

func TestJWT(t *testing.T) {
	a := denemeAnahtari(t)
	simdi := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	u := &Uygulama{Kimlik: YeniKimlik("Iv23deneme", 55, a), Saat: func() time.Time { return simdi }}
	j, err := u.JWT()
	if err != nil {
		t.Fatal(err)
	}
	p := strings.Split(j, ".")
	if len(p) != 3 {
		t.Fatalf("JWT üç parça değil")
	}
	var bas map[string]string
	gov := map[string]any{}
	b1, _ := base64.RawURLEncoding.DecodeString(p[0])
	b2, _ := base64.RawURLEncoding.DecodeString(p[1])
	_ = json.Unmarshal(b1, &bas)
	_ = json.Unmarshal(b2, &gov)
	if bas["alg"] != "RS256" || gov["iss"] != "Iv23deneme" {
		t.Fatalf("başlık %v gövde %v", bas, gov)
	}
	if int64(gov["iat"].(float64)) != simdi.Unix()-60 || int64(gov["exp"].(float64)) != simdi.Unix()+540 {
		t.Fatalf("zamanlar %v", gov)
	}
	imza, _ := base64.RawURLEncoding.DecodeString(p[2])
	h := sha256.Sum256([]byte(p[0] + "." + p[1]))
	if err := rsa.VerifyPKCS1v15(&a.PublicKey, crypto.SHA256, h[:], imza); err != nil {
		t.Fatalf("imza doğrulanmadı: %v", err)
	}
}

func TestKurulumTokeni(t *testing.T) {
	a := denemeAnahtari(t)
	gh := sahtegithub.Yeni(t)
	simdi := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	sayac := 0
	izinler := GolgeIzinleri()
	gh.TokenYaniti = func(g map[string]any) (int, any) {
		sayac++
		return http.StatusCreated, map[string]any{
			"token": fmt.Sprintf("ghs_deneme%d", sayac), "expires_at": simdi.Add(time.Hour).Format(time.RFC3339),
			"permissions": g["permissions"], "repositories": []any{map[string]any{"name": "skylab-infra"}},
		}
	}
	u := &Uygulama{Taban: gh.URL, Kimlik: YeniKimlik("Iv23deneme", 55, a), Depolar: []string{"skylab-infra"}, Izinler: izinler, Saat: func() time.Time { return simdi }}
	j, err := u.Jeton(context.Background())
	if err != nil || j != "ghs_deneme1" {
		t.Fatalf("jeton %q %v", j, err)
	}
	// İstek token'ı depo ve izinle daraltıyor; gölge izinleri yalnız okur.
	g := gh.TokenIstekleri[0]
	if fmt.Sprint(g["repositories"]) != "[skylab-infra]" {
		t.Fatalf("depolar %v", g["repositories"])
	}
	for ad, d := range g["permissions"].(map[string]any) {
		if d != "read" {
			t.Fatalf("gölge izni %s=%v", ad, d)
		}
	}
	// Önbellek: bitişe 5 dakikadan çok varken yeniden üretilmez; az kalınca yenilenir.
	simdi = simdi.Add(50 * time.Minute)
	if j, _ := u.Jeton(context.Background()); j != "ghs_deneme1" {
		t.Fatalf("önbellekten gelmedi: %q", j)
	}
	simdi = simdi.Add(6 * time.Minute)
	if j, _ := u.Jeton(context.Background()); j != "ghs_deneme2" {
		t.Fatalf("yenilenmedi: %q", j)
	}
	if gh.YazimSayisi() != 0 {
		t.Fatalf("token üretimi dışında yazım: %v", gh.Yazimlar)
	}
	u.Unut()
	if u.jeton != nil {
		t.Fatal("Unut token'ı bırakmadı")
	}
}

func TestKurulumTokeniFazlaIzin(t *testing.T) {
	a := denemeAnahtari(t)
	for ad, yanit := range map[string]map[string]any{
		"fazla izin": {"token": "ghs_gizli", "expires_at": "2026-12-08T13:00:00Z",
			"permissions":  map[string]any{"actions": "read", "contents": "write", "deployments": "read", "metadata": "read"},
			"repositories": []any{map[string]any{"name": "skylab-infra"}}},
		"fazla depo": {"token": "ghs_gizli", "expires_at": "2026-12-08T13:00:00Z",
			"permissions":  map[string]any{"actions": "read", "contents": "read", "deployments": "read", "metadata": "read"},
			"repositories": []any{map[string]any{"name": "skylab-infra"}, map[string]any{"name": "core-backend"}}},
	} {
		gh := sahtegithub.Yeni(t)
		gh.TokenYaniti = func(map[string]any) (int, any) { return http.StatusCreated, yanit }
		u := &Uygulama{Taban: gh.URL, Kimlik: YeniKimlik("Iv23deneme", 55, a), Depolar: []string{"skylab-infra"}, Izinler: GolgeIzinleri()}
		j, err := u.Jeton(context.Background())
		if err == nil || j != "" {
			t.Fatalf("%s: token kabul edildi", ad)
		}
		if strings.Contains(err.Error(), "ghs_gizli") {
			t.Fatalf("%s: hata token taşıyor", ad)
		}
	}
	// Daraltılmamış token istenmez.
	u := &Uygulama{Kimlik: YeniKimlik("Iv23deneme", 55, a)}
	if _, err := u.Jeton(context.Background()); err == nil {
		t.Fatal("daraltılmamış token istendi")
	}
}

func TestIlkEbeveynde(t *testing.T) {
	gh := sahtegithub.Yeni(t)
	// 250 commit'lik doğrusal zincir (üç sayfa) + bir birleştirmenin ikinci ebeveyni.
	var c []any
	yan := sahtegithub.SHA(9999)
	for n := 250; n >= 1; n-- {
		ebeveyn := sahtegithub.SHA(n - 1)
		if n == 1 {
			c = append(c, sahtegithub.Commit(sahtegithub.SHA(n)))
			continue
		}
		if n == 200 {
			c = append(c, sahtegithub.Commit(sahtegithub.SHA(n), ebeveyn, yan))
			continue
		}
		c = append(c, sahtegithub.Commit(sahtegithub.SHA(n), ebeveyn))
	}
	c = append(c[:60], append([]any{sahtegithub.Commit(yan, sahtegithub.SHA(150))}, c[60:]...)...)
	gh.Commitler = c
	i := &Istemci{Taban: gh.URL, Sahip: "skylab-kulubu", Depo: "skylab-infra"}
	ctx := context.Background()
	for _, d := range []struct {
		sha   string
		sinir int
		bek   bool
	}{
		{sahtegithub.SHA(250), 1000, true},
		{sahtegithub.SHA(5), 1000, true},
		{yan, 1000, false},
		{sahtegithub.SHA(5), 100, false},
		{sahtegithub.SHA(7777), 1000, false},
	} {
		got, err := i.IlkEbeveynde(ctx, "main", d.sha, d.sinir)
		if err != nil || got != d.bek {
			t.Errorf("%s sınır %d: %v %v", d.sha[36:], d.sinir, got, err)
		}
	}
}

func TestSonDegisim(t *testing.T) {
	yanit, sorgu := "", ""
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sorgu = r.URL.Path + "?" + r.URL.Query().Encode()
		if yanit == "" {
			w.WriteHeader(http.StatusBadGateway)
		}
		_, _ = io.WriteString(w, yanit)
	}))
	defer s.Close()
	i := &Istemci{Taban: s.URL, Sahip: "skylab-kulubu", Depo: "skylab-infra"}
	for y, bek := range map[string]string{`[{"sha":"abc"}]`: "abc", `[]`: "", "": ""} {
		yanit = y
		got, err := i.SonDegisim(t.Context(), "def", "rabbitmq/users.json")
		if got != bek || (err != nil) != (y == "") {
			t.Errorf("%q: %q %v", y, got, err)
		}
	}
	if sorgu != "/repos/skylab-kulubu/skylab-infra/commits?path=rabbitmq%2Fusers.json&per_page=1&sha=def" {
		t.Errorf("sorgu %s", sorgu)
	}
}

func TestDalBasi(t *testing.T) {
	gh := sahtegithub.Yeni(t)
	i := &Istemci{Taban: gh.URL, Sahip: "o", Depo: "r"}
	if s, err := i.DalBasi(t.Context(), "main"); err == nil {
		t.Errorf("boş dal %q", s)
	}
	gh.Commitler = []any{sahtegithub.Commit("abc"), sahtegithub.Commit("def")}
	if s, err := i.DalBasi(t.Context(), "main"); err != nil || s != "abc" {
		t.Errorf("%q %v", s, err)
	}
}

func TestYapitDosyasi(t *testing.T) {
	gh := sahtegithub.Yeni(t)
	gh.Jeton = "j"
	gh.Zip[1] = sahtegithub.Zip(t, []string{"plan.json"}, map[string][]byte{"plan.json": []byte(`{"a":1}`)})
	gh.Zip[2] = sahtegithub.Zip(t, []string{"plan.json", "x"}, map[string][]byte{"plan.json": []byte(`{}`), "x": nil})
	gh.Zip[3] = []byte("zip değil")
	gh.Zip[4] = sahtegithub.Zip(t, []string{"plan.json"}, map[string][]byte{"plan.json": []byte(strings.Repeat("a", 5000))})
	i := &Istemci{Taban: gh.URL, Jeton: SabitJeton("j"), Sahip: "skylab-kulubu", Depo: "skylab-infra"}
	ctx := context.Background()
	b, err := i.YapitDosyasi(ctx, 1, "plan.json", 1<<20)
	if err != nil || string(b) != `{"a":1}` {
		t.Fatalf("%q %v", b, err)
	}
	for id := int64(2); id <= 4; id++ {
		if _, err := i.YapitDosyasi(ctx, id, "plan.json", 1000); !errors.Is(err, ErrYapitBicimi) {
			t.Errorf("yapıt %d: biçim hatası bekleniyordu, gelen %v", id, err)
		}
	}
	if _, err := i.YapitDosyasi(ctx, 9, "plan.json", 1000); err == nil || errors.Is(err, ErrYapitBicimi) {
		t.Errorf("olmayan arşiv geçici/HTTP hatası olmalı: %v", err)
	}
	if gh.IndirmeKimlikli != 0 {
		t.Fatalf("imzalı adrese Authorization gönderildi (%d)", gh.IndirmeKimlikli)
	}
}

func TestArsiv(t *testing.T) {
	gh := sahtegithub.Yeni(t)
	gh.Jeton = "j"
	sha := strings.Repeat("ab", 20)
	gh.Arsiv[sha] = []byte("tar.gz baytları")
	i := &Istemci{Taban: gh.URL, Jeton: SabitJeton("j"), Sahip: "skylab-kulubu", Depo: "skylab-infra"}
	ctx := context.Background()
	b, err := i.Arsiv(ctx, sha, 1<<20)
	if err != nil || string(b) != "tar.gz baytları" {
		t.Fatalf("%q %v", b, err)
	}
	if _, err := i.Arsiv(ctx, sha, 5); !errors.Is(err, ErrYapitBicimi) {
		t.Fatalf("sınır aşımı: %v", err)
	}
	if _, err := i.Arsiv(ctx, "main", 1<<20); err == nil {
		t.Fatal("dal adıyla arşiv istendi")
	}
	if _, err := i.Arsiv(ctx, strings.Repeat("cd", 20), 1<<20); err == nil {
		t.Fatal("olmayan arşiv")
	}
	if gh.IndirmeKimlikli != 0 || gh.YazimSayisi() != 0 {
		t.Fatalf("kimlikli indirme %d, yazım %d", gh.IndirmeKimlikli, gh.YazimSayisi())
	}
}

func TestYapitYonlendirmesiBaskaKokenHttp(t *testing.T) {
	baska := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("başka kökene gidildi") }))
	defer baska.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", baska.URL+"/x")
		w.WriteHeader(http.StatusFound)
	}))
	defer api.Close()
	i := &Istemci{Taban: api.URL, Sahip: "o", Depo: "r"}
	if _, err := i.YapitDosyasi(context.Background(), 1, "plan.json", 1000); !errors.Is(err, ErrYapitBicimi) {
		t.Fatalf("http başka köken kabul edildi: %v", err)
	}
}

func TestHataIletisiSorguVeGovdeTasimaz(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"gizli-govde"}`))
	}))
	defer s.Close()
	i := &Istemci{Taban: s.URL, Jeton: SabitJeton("ghs_gizli"), Sahip: "o", Depo: "r"}
	_, err := i.Dagitimlar(context.Background(), "production")
	if err == nil || strings.Contains(err.Error(), "gizli") || strings.Contains(err.Error(), "environment=") {
		t.Fatalf("hata: %v", err)
	}
	if YokMu(err) {
		t.Fatal("403 yok sayıldı")
	}
}

func TestUygulamaBasilincaTokenGorunmez(t *testing.T) {
	a := denemeAnahtari(t)
	gh := sahtegithub.Yeni(t)
	gh.TokenYaniti = func(g map[string]any) (int, any) {
		return http.StatusCreated, map[string]any{"token": "ghs_cokgizlideger", "expires_at": "2026-12-08T13:00:00Z",
			"permissions": g["permissions"], "repositories": []any{map[string]any{"name": "skylab-infra"}}}
	}
	simdi := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	u := &Uygulama{Taban: gh.URL, Kimlik: YeniKimlik("Iv23deneme", 55, a), Depolar: []string{"skylab-infra"}, Izinler: GolgeIzinleri(), Saat: func() time.Time { return simdi }}
	if _, err := u.Jeton(context.Background()); err != nil {
		t.Fatal(err)
	}
	type kapsayan struct {
		U *Uygulama
		D Uygulama
	}
	k := &kapsayan{U: u}
	k.D.Kimlik, k.D.jeton, k.D.bitis = u.Kimlik, u.jeton, u.bitis
	for _, s := range []string{fmt.Sprintf("%v", u), fmt.Sprintf("%+v", u), fmt.Sprintf("%#v", u), fmt.Sprintf("%s", u),
		fmt.Sprintf("%v", u.jeton), fmt.Sprintf("%+v", k), fmt.Sprintf("%#v", k)} {
		if strings.Contains(s, "cokgizli") || strings.Contains(s, "PRIVATE") {
			t.Fatalf("basılan metin token ya da anahtar taşıyor: %q", s)
		}
	}
}

func TestHataSinifi(t *testing.T) {
	durumlar := map[string]error{
		"github-sinir":  &HTTPHatasi{Kod: 429},
		"github-yetki":  &HTTPHatasi{Kod: 403},
		"github-yok":    &HTTPHatasi{Kod: 410},
		"github-sunucu": &HTTPHatasi{Kod: 502},
		"github-istek":  &HTTPHatasi{Kod: 422},
		"zaman-asimi":   context.DeadlineExceeded,
		"yapit-bicimi":  fmt.Errorf("%w: x", ErrYapitBicimi),
		"diger":         errors.New("x"),
	}
	for bek, err := range durumlar {
		if got := HataSinifi(err); got != bek {
			t.Errorf("%v: %s, beklenen %s", err, got, bek)
		}
	}
	// Ağ hatası: iletisi adres ve bağlantı noktası taşır; sınıf taşımaz.
	i := &Istemci{Taban: "http://127.0.0.1:1", Sahip: "o", Depo: "r"}
	_, err := i.Kosu(context.Background(), 1)
	if err == nil || HataSinifi(err) != "ag" {
		t.Fatalf("ağ hatası sınıfı: %q %v", HataSinifi(err), err)
	}
}

func TestEnSonKosu(t *testing.T) {
	gh := sahtegithub.Yeni(t)
	gh.Yanit["/repos/o/r/actions/workflows/ayar-uygula.yml/runs"] = map[string]any{"workflow_runs": []any{map[string]any{"id": 7, "head_sha": "x"}}}
	i := &Istemci{Taban: gh.URL, Sahip: "o", Depo: "r"}
	k, err := i.EnSonKosu(context.Background(), "ayar-uygula.yml", "main", "push")
	if err != nil || k.ID != 7 {
		t.Fatalf("%v %v", k, err)
	}
	gh.Yanit["/repos/o/r/actions/workflows/ayar-uygula.yml/runs"] = map[string]any{"workflow_runs": []any{}}
	if k, err := i.EnSonKosu(context.Background(), "ayar-uygula.yml", "main", "push"); err != nil || k.ID != 0 {
		t.Fatalf("boş liste: %v %v", k, err)
	}
}

func TestImzaliAdresGitmis(t *testing.T) {
	var api *httptest.Server
	api = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/blob") {
			w.WriteHeader(http.StatusGone)
			return
		}
		w.Header().Set("Location", api.URL+"/blob?imza=gizli-imza")
		w.WriteHeader(http.StatusFound)
	}))
	defer api.Close()
	i := &Istemci{Taban: api.URL, Sahip: "o", Depo: "r"}
	_, err := i.YapitDosyasi(context.Background(), 1, "plan.json", 1000)
	if !GittiMi(err) || strings.Contains(err.Error(), "gizli-imza") {
		t.Fatalf("410 gitmiş sayılmadı ya da imza iletide: %v", err)
	}
}
