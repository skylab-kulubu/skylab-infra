package sir

import (
	"slices"
	"strings"
	"testing"
)

// Test değerleri uydurmadır. Bilinen token önekleri parçalı yazılır ki depo taraması onları gerçek sanmasın.
func TestSinifla(t *testing.T) {
	jwt := "ey" + "JhbGciOiJub25lIn0.e30."
	for _, d := range []struct {
		ad, deger string
		want      Sinif
	}{
		// Ad.
		{"DB_PASSWORD", "duz-deger", Duz},
		{"db_password", "duz-deger", Duz},
		{"dbPassword", "duz-deger", Duz},
		{"ENCRYPTION_KEY", "duz-deger", Duz},
		{"encryption_key", "duz-deger", Duz},
		{"encryptionKey", "duz-deger", Duz},
		{"ENCRYPTIONKEY", "duz-deger", Duz},
		{"S3_ACCESS_KEY", "duz-deger", Duz},
		{"S3_ACCESS_KEY_ID", "duz-deger", Duz},
		{"S3KEY", "duz-deger", Duz},
		{"KEY", "duz-deger", Duz},
		{"DB_PWD", "duz-deger", Duz},
		{"DBPASS", "duz-deger", Duz},
		{"BACKUP_PASSPHRASE", "duz deger", Duz},
		{"HASH_SALT", "duz-deger", Duz},
		{"BASIC_AUTH", "duz-deger", Duz},
		{"NPM_TOKEN", "x", Duz},
		// Adı sır gibi olan ayarlar: ek ve biçim birlikte uyar.
		{"V1_TOKEN_AUDIENCE_MODE", "log", Ayar},
		{"SMTP_AUTH", "true", Ayar},
		{"TOKEN_URL", "https://kimlik.example.org/token", Ayar},
		{"CLIENT_SECRET_FILE", "/run/secrets/x", Ayar},
		{"ACCESS_TOKEN_TTL", "15m", Ayar},
		{"MAX_OUTPUT_TOKENS", "4096", Ayar},
		// Biri uymazsa sır sayılır.
		{"SMTP_PASSWORD", "log", Duz},
		{"SECRET_MODE", "gizli-deger", Duz},
		{"ACCESS_TOKEN_TTL", "gizli-deger", Duz},
		{"PRIVATE_KEY_FILE", "/9j4AAQgizlideger", Duz},
		{"HOOK_SECRET_URL", "https://x.example.org/gizli-deger", Duz},
		{"KC_TOKEN_URL", "https://x.example.org/?k=gizli-deger", Duz},
		{"KC_TOKEN_URL", "https://x.example.org/;Password=gizli/token", Duz},
		// Adres.
		{"DATABASE_URL", "postgres://u:gizli@db/x", Duz},
		{"DATABASE_URL", "POSTGRES://U:GIZLI@DB/X", Duz},
		{"CACHE_URL", "redis://:gizli@db", Duz},
		{"QUEUE_URL", "amqp://u:gizli/deger@db", Duz},
		{"REPO_URL", "https://gizlideger@example.org/x", Duz},
		{"REPO_URL", "HTTPS://gizlideger@example.org/x", Duz},
		{"CACHE_URL", "redis://Ab12Cd34@db", Duz},
		{"DATABASE_URL", "app:gizli@tcp(db:3306)/x", Duz},
		{"ADRES", "https://x.example.org/a?token=gizli", Duz},
		{"ADRES", "https://x.example.org/a?b=1&Access_Token=gizli", Duz},
		{"ADRES", "https://x.example.org/a#access_token=gizli", Duz},
		{"ADRES", "https://x.example.org/a?sig=gizli", Duz},
		{"ADRES", "https://x.example.org/a?X-Amz-Signature=gizli", Duz},
		{"ADRES", "https://x.example.org/a?sonra=https%3A%2F%2Fy%3Ftoken%3Dgizli", Duz},
		{"DATABASE_URL", "postgres://app@db:5432/x?sslmode=disable", Temiz},
		{"DATABASE_URL", "postgres://db/x?user=app&password=gizli", Duz},
		{"SERVIS", "http://token-servisi:8080/v1", Temiz},
		{"ILETISIM", "mailto:destek@example.org", Temiz},
		// Bağlantı metni.
		{"BAGLANTI", "Server=db;User Id=app;Password=gizli", Duz},
		{"BAGLANTI", "server=db;password=gizli;", Duz},
		{"BAGLANTI", "Server=db; Pwd = gizli", Duz},
		{"BAGLANTI", "AccountName=x;AccountKey=gizli==", Duz},
		{"BAGLANTI", "host=db user=app password='gizli deger'", Duz},
		{"BAGLANTI", "Server=db;Port=5432;Database=core", Temiz},
		// JSON ve YAML.
		{"AYAR", `{"db":{"host":"db","password":"gizli"}}`, Duz},
		{"AYAR", `{"db":{"HOST":"db","PASSWORD":"gizli"}}`, Duz},
		{"AYAR", `{\"clientSecret\":\"gizli\"}`, Duz},
		{"AYAR", `{"adres":"https://x.example.org/?token=gizli"}`, Duz},
		{"AYAR", `{"ic":"{\"apiKey\":\"gizli\"}"}`, Duz},
		{"AYAR", `{"auths":{"ghcr.io":{"auth":"gizli"}}}`, Duz},
		{"AYAR", `{"host":"db","port":5432,"password":"","token":null}`, Temiz},
		{"AYAR", "host: db\nport: 5432\npassword: gizli", Duz},
		// Bilinen sır biçimleri, addan bağımsız.
		{"DEGER", "gh" + "p_abcdefghij", Duz},
		{"DEGER", "GH" + "P_ABCDEFGHIJ", Duz},
		{"DEGER", "hv" + "s.abcdef", Duz},
		{"DEGER", jwt, Duz},
		{"BASLIK", "Authorization: Bearer abcdefghij", Duz},
		{"BASLIK", "Bearer abcdefghij", Duz},
		{"DEGER", "$2" + "b$10$abcdefghijk", Duz},
		{"DEGER", "-----BEGIN EC PRIV" + "ATE KEY-----\nabc\n-----END", Duz},
		// OpenBao başvurusu.
		{"API_TOKEN", "${{vault.kv/ornek/yol#alan}}", Basvuru},
		{"API_TOKEN", "${{ vault.kv/ornek/yol#alan }}", Basvuru},
		{"NORMAL", "${{vault.kv/ornek/yol#alan}}", Basvuru},
		{"API_KEYS", "${{vault.kv/a#x}},${{vault.kv/b#y}}", Basvuru},
		{"DATABASE_URL", "postgres://app:${{vault.kv/a#x}}@db:5432/x?sslmode=disable", Temiz},
		{"AYAR", `{"host":"db","password":"${{vault.kv/a#x}}"}`, Temiz},
		{"BAGLANTI", "Server=db;Password=${{vault.kv/a#x}}", Temiz},
		// Başvurunun yanındaki düz sır gizlenemez.
		{"API_TOKEN", "${{vault.kv/a#x}}gizli", Duz},
		{"DATABASE_URL", "postgres://u:${{vault.kv/a#x}}@db/x?password=gizli", Duz},
		{"DATABASE_URL", "postgres://u:gizli@db/${{vault.kv/a#x}}", Duz},
		{"NOT", "${{vault.kv/a#x}} x7Kp9QzR4vLm", Taninmadi},
		// Başvuru sayılmayanlar: OpenBao'dan gelmeyen ya da kapanmayan.
		{"API_TOKEN", "${{project.API_TOKEN}}", Duz},
		{"API_TOKEN", "${{vault.kv/a#x", Duz},
		{"ADRES", "${{environment.ADRES}}", Temiz},
		// Tanınan ayarlar.
		{"PORT", "8080", Temiz},
		{"BOS_TOKEN", "", Temiz},
		{"LOG_LEVEL", "INFO", Temiz},
		{"TIMEOUT", "30s", Temiz},
		{"SITE", "https://api.example.org/api/v1", Temiz},
		{"HEDEFLER", "core:8080,worker:8081", Temiz},
		{"UYGULAMA", "http://sky-lab-sandbox-core-abc141:8080", Temiz},
		{"IMAJ", "ghcr.io/ornek/uygulama:v1.2.3@sha256:" + strings.Repeat("0a", 32), Temiz},
		{"KEYCLOAK_URL", "https://kimlik.example.org/realms/ornek", Temiz},
		{"GONDEREN", "Ornek Ad <destek@example.org>", Temiz},
		// Ne sır ne ayar biçimi tanınan: temiz denmez.
		{"DEGER", "x7Kp9QzR4vLm", Taninmadi},
		{"DEGER", strings.Repeat("0a", 16), Taninmadi},
		{"DEGER", "yanlis!at#pil", Taninmadi},
		{"KANCA", "https://x.example.org/services/T0/B0/x7Kp9QzR4vLm", Taninmadi},
		{"ADRES", "https://x.example.org/?bilinmeyen=deger", Taninmadi},
		{"NOT", isaret, Taninmadi},
	} {
		if c := Sinifla(d.ad, d.deger); c != d.want {
			t.Errorf("%s=%q: sınıf %d, beklenen %d", d.ad, d.deger, c, d.want)
		}
	}
}

func TestSatirlar(t *testing.T) {
	metin := strings.Join([]string{
		"# SECRET=yorum", "", "NORMAL=1", "export NPM_TOKEN=x",
		`AYAR="host: db`, `password: gizli"`,
		`JSON='{`, `  "token": "gizli"`, `}'`,
		// Kapanmayan tırnak sonraki değişkeni yutmaz.
		`ACIK="yarim`, "DB_PASSWORD=duz",
		`KACISLI="a \" b"`, `EKLI="a"gh` + `p_abcdefghij`,
		"ANAHTAR=-----BEGIN PRIV" + "ATE KEY-----", "MIIEx7Kp9QzR", "abcQ9x+/Zk==", "-----END PRIV" + "ATE KEY-----",
		"SON=1\r",
	}, "\n")
	type k struct {
		ad string
		s  Sinif
	}
	var l []k
	for _, s := range Satirlar(metin) {
		l = append(l, k{s.Ad, s.Sinif()})
	}
	want := []k{{"NORMAL", Temiz}, {"NPM_TOKEN", Duz}, {"AYAR", Duz}, {"JSON", Duz}, {"ACIK", Temiz}, {"DB_PASSWORD", Duz},
		{"KACISLI", Taninmadi}, {"EKLI", Duz}, {"ANAHTAR", Duz}, {"", Taninmadi}, {"abcQ9x+/Zk", Taninmadi}, {"", Taninmadi}, {"SON", Temiz}}
	if !slices.Equal(l, want) {
		t.Fatalf("satırlar\n%v\nbeklenen\n%v", l, want)
	}
}

func TestAdYazilir(t *testing.T) {
	for ad, want := range map[string]bool{
		"DB_PASSWORD": true, "S3_ACCESS_KEY": true, "OAUTH2_URL": true, "TOKEN": true, "LOG_LEVEL": true,
		// Bir değerin parçası olabilecek adlar.
		"": false, "gizliTokenparcasi": false, "JBSWY3DPEHPK3PXP": false, "ABCDEFGHIJKLMNOP": false, "AB_X7K9Q2Z": false,
		"(AD)": false, "A B": false,
	} {
		if AdYazilir(ad) != want {
			t.Errorf("%q: %v, beklenen %v", ad, !want, want)
		}
	}
}
