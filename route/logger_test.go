package route

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/labstack/echo/v4"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// the request log must never carry a secret: `?token=` (WebSocket, Socket.IO, terminal), the terminal's
// `password`, an Authorization header, or a secret echoed back in an error message.
func TestRequestLoggerRedactsSecrets(t *testing.T) {
	const secret = "S3CR3T-VALUE"
	urls := []string{
		"/v1/sys/wsssh?username=root&password=" + secret + "&port=22",
		"/v1/file/ws?token=" + secret,
		"/socket.io/?EIO=3&transport=websocket&token=" + secret + "&x=1",
		"/v1/x?a=1&TOKEN=" + secret,
		"/v1/x?access_token=" + secret + "&refresh_token=" + secret + "&key=" + secret,
		"/v1/x?token=" + secret + "#frag",
		"/v1/x?%74oken=" + secret, // percent-encoded parameter name
		"/v1/x;token=" + secret,
		"/v1/x\"%0a{\"status\":200}?token=" + secret, // log forging through the path
	}
	for _, u := range urls {
		t.Run(u, func(t *testing.T) {
			out := &syncBuf{}
			e := echo.New()
			e.Use(requestLogger(out))
			e.Any("/*", func(c echo.Context) error {
				return echo.NewHTTPError(http.StatusBadRequest, "bad value in "+c.Request().RequestURI)
			})
			req := httptest.NewRequest(http.MethodGet, u, nil)
			req.Header.Set("Authorization", "Bearer "+secret)
			req.Header.Set("Referer", "http://x/?token="+secret)
			req.Header.Set("Cookie", "token="+secret)
			e.ServeHTTP(httptest.NewRecorder(), req)

			line := out.String()
			if strings.Contains(line, secret) {
				t.Fatalf("secret in log line: %s", line)
			}
			// one request = one valid JSON line
			if strings.Count(strings.TrimSpace(line), "\n") != 0 {
				t.Fatalf("log forged a second line: %q", line)
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				t.Fatalf("not one JSON object: %v: %q", err, line)
			}
			if m["status"] != float64(400) {
				t.Fatalf("status field lost/forged: %v", m["status"])
			}
		})
	}
}

// the line still says what was asked for.
func TestRequestLoggerKeepsPath(t *testing.T) {
	out := &syncBuf{}
	e := echo.New()
	e.Use(requestLogger(out))
	e.GET("/v1/sys/wsssh", func(c echo.Context) error { return c.NoContent(204) })
	e.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/v1/sys/wsssh?token=abc", nil))
	var m map[string]any
	if err := json.Unmarshal(out.b.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m["path"] != "/v1/sys/wsssh" || m["method"] != "GET" || m["status"] != float64(204) {
		t.Fatalf("unexpected line: %v", m)
	}
}

// the real routers use it.
func TestRouterLogsNoToken(t *testing.T) {
	routers := map[string]struct {
		init func() http.Handler
		path string
	}{
		"v1": {InitV1Router, "/v1/no-such-route"},
		"v2": {InitV2Router, V2APIPath + "/no-such-route"},
	}
	for name, r := range routers {
		t.Run(name, func(t *testing.T) {
			out := &syncBuf{}
			prev := logOutput
			logOutput = out // read when the router is built
			t.Cleanup(func() { logOutput = prev })
			req := httptest.NewRequest(http.MethodGet, r.path+"?token=ROUTER-SECRET&password=ROUTER-SECRET", nil)
			req.RemoteAddr = "127.0.0.1:1234"
			r.init().ServeHTTP(httptest.NewRecorder(), req)
			if !strings.Contains(out.String(), r.path) || strings.Contains(out.String(), "ROUTER-SECRET") {
				t.Fatalf("log: %s", out.String())
			}
		})
	}
}
