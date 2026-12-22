package route

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
)

// Regression: Echo >= 4.16 RealIP() ignores X-Forwarded-For unless e.IPExtractor is set, which would make every
// request proxied by the Gateway (peer 127.0.0.1) look like loopback and skip JWT.
//
// The probed paths do not exist, so a request that passes the JWT skipper ends in a 404/400 from the router or
// request validator (never 401), while a request that does not is rejected with 401 before any handler runs.
func TestLoopbackJWTSkipperHonoursForwardedFor(t *testing.T) {
	routers := map[string]struct {
		handler http.Handler
		path    string
	}{
		"v1": {InitV1Router(), "/v1/no-such-route"},
		"v2": {InitV2Router(), V2APIPath + "/no-such-route"},
	}

	tests := []struct {
		name       string
		remoteAddr string
		xff        string
		xRealIP    string
		allowed    bool
	}{
		{"loopback peer, no XFF (local service)", "127.0.0.1:1234", "", "", true},
		{"loopback peer, XFF loopback (local service via gateway)", "127.0.0.1:1234", "127.0.0.1", "", true},
		{"ipv6 loopback peer, XFF ::1", "[::1]:1234", "::1", "", true},
		{"loopback peer, XFF LAN (proxied LAN request)", "127.0.0.1:1234", "192.168.1.50", "", false},
		{"loopback peer, XFF loopback then LAN", "127.0.0.1:1234", "127.0.0.1, 192.168.1.50", "", false},
		{"loopback peer, XFF LAN then loopback", "127.0.0.1:1234", "192.168.1.50, 127.0.0.1", "", false},
		{"loopback peer, X-Real-IP loopback, XFF LAN", "127.0.0.1:1234", "192.168.1.50", "127.0.0.1", false},
		{"LAN peer, XFF loopback (bypass attempt)", "192.168.1.50:1234", "127.0.0.1", "", false},
		{"LAN peer, XFF ::1 (bypass attempt)", "192.168.1.50:1234", "::1", "", false},
		{"LAN peer, X-Real-IP loopback (bypass attempt)", "192.168.1.50:1234", "", "127.0.0.1", false},
		{"LAN peer, no XFF", "192.168.1.50:1234", "", "", false},
	}

	for name, r := range routers {
		for _, tc := range tests {
			t.Run(name+" "+tc.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, r.path, nil)
				req.RemoteAddr = tc.remoteAddr
				if tc.xff != "" {
					req.Header.Set(echo.HeaderXForwardedFor, tc.xff)
				}
				if tc.xRealIP != "" {
					req.Header.Set(echo.HeaderXRealIP, tc.xRealIP)
				}

				w := httptest.NewRecorder()
				r.handler.ServeHTTP(w, req)

				if got := w.Code == http.StatusUnauthorized; got == tc.allowed {
					t.Fatalf("status %d, want JWT skipped=%v", w.Code, tc.allowed)
				}
			})
		}
	}
}
