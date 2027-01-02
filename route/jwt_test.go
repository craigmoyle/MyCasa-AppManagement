package route

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/config"
	"github.com/IceWhaleTech/CasaOS-Common/external"
	"github.com/IceWhaleTech/CasaOS-Common/utils/jwt"
	"github.com/labstack/echo/v4"
)

// A refresh token is signed with the same key and lives 7 days: it must not work as an access token.
func TestOnlyAccessTokensAreAccepted(t *testing.T) {
	private, public, err := jwt.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	jwks, err := jwt.GenerateJwksJSON(public)
	if err != nil {
		t.Fatal(err)
	}
	userService := httptest.NewServer(jwt.JWKSHandler(jwks))
	defer userService.Close()

	runtimePath := t.TempDir()
	if err := os.WriteFile(filepath.Join(runtimePath, external.UserServiceAddressFilename), []byte(userService.URL), 0o600); err != nil {
		t.Fatal(err)
	}
	old := config.CommonInfo.RuntimePath
	config.CommonInfo.RuntimePath = runtimePath
	defer func() { config.CommonInfo.RuntimePath = old }()

	access, err := jwt.GetAccessToken("u", private, 1)
	if err != nil {
		t.Fatal(err)
	}
	refresh, err := jwt.GetRefreshToken("u", private, 1)
	if err != nil {
		t.Fatal(err)
	}

	// the paths do not exist: past the JWT check they end in 404/400
	for name, r := range map[string]struct {
		handler http.Handler
		path    string
	}{
		"v1": {InitV1Router(), "/v1/no-such-route"},
		"v2": {InitV2Router(), V2APIPath + "/no-such-route"},
	} {
		for kind, token := range map[string]string{"access": access, "refresh": refresh} {
			req := httptest.NewRequest(http.MethodGet, r.path, nil)
			req.RemoteAddr = "192.168.1.50:1234"
			req.Header.Set(echo.HeaderAuthorization, token)
			w := httptest.NewRecorder()
			r.handler.ServeHTTP(w, req)

			if rejected := w.Code == http.StatusUnauthorized; rejected != (kind == "refresh") {
				t.Errorf("%s %s token: status %d", name, kind, w.Code)
			}
		}
	}
}
