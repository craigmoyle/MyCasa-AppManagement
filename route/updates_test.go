package route

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/imageupdate"
	"github.com/IceWhaleTech/CasaOS-AppManagement/service"
	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"github.com/labstack/echo/v4"
)

func withUpdateService(t *testing.T, enabled bool) *imageupdate.Service {
	t.Helper()
	logger.LogInitConsoleOnly()

	state, err := os.ReadFile("testdata/image-updates-state.json")
	if err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(t.TempDir(), "image-updates.json")
	if err := os.WriteFile(statePath, state, 0o600); err != nil {
		t.Fatal(err)
	}

	svc := imageupdate.New(imageupdate.Config{Enabled: enabled, Interval: 12 * time.Hour, StatePath: statePath},
		func(context.Context) ([]imageupdate.AppInput, error) { return nil, nil }, imageupdate.NewRegistry(), nil)
	service.ImageUpdates = svc
	t.Cleanup(func() { service.ImageUpdates = nil })
	return svc
}

func do(h http.Handler, method, path, remote, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.RemoteAddr = remote
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestComposeUpdatesGolden(t *testing.T) {
	withUpdateService(t, true)
	h := InitV2Router()

	w := do(h, http.MethodGet, V2APIPath+"/compose/updates", "127.0.0.1:1234", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}

	var got bytes.Buffer
	if err := json.Indent(&got, bytes.TrimSpace(w.Body.Bytes()), "", "  "); err != nil {
		t.Fatal(err)
	}

	const golden = "testdata/compose-updates.golden.json"
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(golden, append(got.Bytes(), '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if string(bytes.TrimSpace(want)) != got.String() {
		t.Fatalf("response differs from %s:\n%s", golden, got.String())
	}
}

func TestComposeUpdatesWithoutStateIsEmptyNotNull(t *testing.T) {
	service.ImageUpdates = nil
	w := do(InitV2Router(), http.MethodGet, V2APIPath+"/compose/updates", "127.0.0.1:1234", "", nil)
	var m struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil || w.Code != 200 {
		t.Fatalf("%d %s %v", w.Code, w.Body, err)
	}
	if m.Data["apps"] == nil || m.Data["last_run_at"] != nil || m.Data["next_run_at"] != nil || m.Data["update_count"].(float64) != 0 {
		t.Fatalf("%v", m.Data)
	}
}

func TestCheckComposeUpdatesAccepted(t *testing.T) {
	withUpdateService(t, true)
	h := InitV2Router()

	for _, body := range []string{"", `{}`, `{"app_id":"syncthing"}`} {
		w := do(h, http.MethodPost, V2APIPath+"/compose/updates/check", "127.0.0.1:1234", body, nil)
		if w.Code != http.StatusAccepted || w.Body.String() != "{\"message\":\"check started\"}\n" {
			t.Fatalf("body %q: %d %q", body, w.Code, w.Body)
		}
	}

	if w := do(h, http.MethodPost, V2APIPath+"/compose/updates/check", "127.0.0.1:1234", `{not json`, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("bad body: %d", w.Code)
	}
}

func TestCheckComposeUpdatesDisabled(t *testing.T) {
	withUpdateService(t, false)
	w := do(InitV2Router(), http.MethodPost, V2APIPath+"/compose/updates/check", "127.0.0.1:1234", "", nil)
	if w.Code != http.StatusAccepted || w.Body.String() != "{\"message\":\"update check is disabled\"}\n" {
		t.Fatalf("%d %q", w.Code, w.Body)
	}
}

// The new routes sit behind the same global JWT middleware as everything else: no token, no data.
func TestUpdateRoutesRequireToken(t *testing.T) {
	withUpdateService(t, true)
	h := InitV2Router()

	routes := []struct{ method, path, body string }{
		{http.MethodGet, "/compose/updates", ""},
		{http.MethodPost, "/compose/updates/check", ""},
		{http.MethodPost, "/compose/updates/check", `{"app_id":"x"}`},
	}
	peers := []struct {
		name, remote string
		hdr          map[string]string
	}{
		{"lan peer", "192.168.1.50:1234", nil},
		{"lan peer spoofing loopback XFF", "192.168.1.50:1234", map[string]string{echo.HeaderXForwardedFor: "127.0.0.1"}},
		{"gateway proxying a lan client", "127.0.0.1:1234", map[string]string{echo.HeaderXForwardedFor: "192.168.1.50"}},
		{"lan peer, garbage token", "192.168.1.50:1234", map[string]string{echo.HeaderAuthorization: "Bearer garbage"}},
		{"gateway proxying a lan client, garbage token", "127.0.0.1:1234", map[string]string{echo.HeaderXForwardedFor: "192.168.1.50", echo.HeaderAuthorization: "garbage"}},
	}

	for _, r := range routes {
		for _, p := range peers {
			if w := do(h, r.method, V2APIPath+r.path, p.remote, r.body, p.hdr); w.Code != http.StatusUnauthorized {
				t.Errorf("%s %s (%s): got %d, want 401", r.method, r.path, p.name, w.Code)
			}
		}
	}
}
