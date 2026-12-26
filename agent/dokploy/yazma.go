package dokploy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"unicode/utf8"
)

// reOzetliImaj: ajan imaj alanına yalnız kurumun GHCR imajını ve yalnız özetle yazar; etiket (":production") yazmaz.
var reOzetliImaj = regexp.MustCompile(`^ghcr\.io/skylab-kulubu/[a-z0-9][a-z0-9-]{0,99}@sha256:[0-9a-f]{64}$`)

// ImajYaz uygulamanın imaj alanını yazar (application.saveDockerProvider). Kayıt defteri kimliği boş yazılır: GHCR
// anonim çekilir. Yanıt sonucu kanıtlamaz (istek zaman aşımına uğrayıp yine de işlenmiş olabilir); çağıran alanı geri
// okur.
func (i *Istemci) ImajYaz(ctx context.Context, id, imaj string) error {
	if !reKimlik.MatchString(id) || !reOzetliImaj.MatchString(imaj) {
		return errors.New("Dokploy imaj alanı: uygulama kimliği ya da özetli imaj adı geçersiz")
	}
	return i.yaz(ctx, "application.saveDockerProvider", map[string]any{
		"applicationId": id, "dockerImage": imaj, "username": nil, "password": nil, "registryUrl": nil,
	})
}

// DagitimIste uygulamanın dağıtımını ister (application.deploy). Dokploy isteği sıraya alıp hemen yanıt verir; dağıtım
// ajanın dışında sürer ve deployment.all'da yeni bir kayıt olarak görünür.
func (i *Istemci) DagitimIste(ctx context.Context, id, baslik string) error {
	if !reKimlik.MatchString(id) || baslik == "" || utf8.RuneCountInString(baslik) > 200 {
		return errors.New("Dokploy dağıtımı: uygulama kimliği ya da başlık geçersiz")
	}
	return i.yaz(ctx, "application.deploy", map[string]any{"applicationId": id, "title": baslik})
}

func (i *Istemci) yaz(ctx context.Context, uc string, govde map[string]any) error {
	b, err := json.Marshal(govde)
	if err != nil {
		return err
	}
	return i.iste(ctx, http.MethodPost, uc, nil, b, nil)
}
