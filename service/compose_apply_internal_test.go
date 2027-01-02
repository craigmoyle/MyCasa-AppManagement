package service

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/docker/compose/v5/pkg/api"
	"github.com/moby/moby/client"
	"gotest.tools/v3/assert"
)

type fakeCompose struct {
	api.Compose
	ups   []string // image of the first service at each Up
	upErr []error
}

func (f *fakeCompose) Up(_ context.Context, p *types.Project, _ api.UpOptions) error {
	f.ups = append(f.ups, p.Services["t"].Image)
	if len(f.ups) <= len(f.upErr) {
		return f.upErr[len(f.ups)-1]
	}
	return nil
}

func applyYAML(tag string) []byte {
	return []byte("name: t\nservices:\n  t:\n    image: r/app:" + tag + "\nx-casaos:\n  main: t\n  title:\n    en_us: t\n")
}

func TestPullAndApply(t *testing.T) {
	logger.LogInitConsoleOnly()

	pullFails := func(context.Context, string, func(io.ReadCloser)) error { return errors.New("registry unreachable") }
	// the daemon reports many failures (rate limit, network) inside the progress stream
	streamFails := func(_ context.Context, _ string, out func(io.ReadCloser)) error {
		out(io.NopCloser(strings.NewReader(`{"errorDetail":{"message":"toomanyrequests"},"error":"toomanyrequests"}`)))
		return nil
	}
	pullOK := func(context.Context, string, func(io.ReadCloser)) error { return nil }
	upFails := errors.New("up failed")

	tests := []struct {
		name     string
		mustPull bool
		pull     func(context.Context, string, func(io.ReadCloser)) error
		local    bool
		upErr    []error
		wantErr  string
		wantTag  string   // left in the compose file
		wantUps  []string // containers touched
	}{
		{"update, pull fails: nothing changes", true, pullFails, true, nil, "registry unreachable", "1", nil},
		{"update, error in the pull stream: nothing changes", true, streamFails, true, nil, "toomanyrequests", "1", nil},
		{"update succeeds", true, pullOK, true, nil, "", "2", []string{"r/app:2"}},
		{"update, up fails: old file and containers back", true, pullOK, true, []error{upFails}, "up failed", "1", []string{"r/app:2", "r/app:1"}},
		{"settings, pull fails, image is local: applied", false, pullFails, true, nil, "", "2", []string{"r/app:2"}},
		{"settings, pull fails, no local image: fails", false, pullFails, false, nil, "registry unreachable", "1", nil},
		{"settings, up fails: old file and containers back", false, pullOK, true, []error{upFails}, "up failed", "1", []string{"r/app:2", "r/app:1"}},
		{"restore fails too: the first error is reported", false, pullOK, true, []error{upFails, errors.New("again")}, "up failed", "1", []string{"r/app:2", "r/app:1"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "docker-compose.yml")
			assert.NilError(t, os.WriteFile(file, applyYAML("1"), 0o600))
			app, err := LoadComposeAppFromConfigFile("t", file)
			assert.NilError(t, err)
			s := app.Services["t"]
			s.Image = "r/app:2" // Update() changes the loaded app before applying
			app.Services["t"] = s

			fake := &fakeCompose{upErr: tt.upErr}
			defer func(a func() (api.Compose, client.APIClient, error), p func(context.Context, string, func(io.ReadCloser)) error, e func(context.Context, string) bool) {
				newAPIService, pullImage, imageExists = a, p, e
			}(newAPIService, pullImage, imageExists)
			newAPIService = func() (api.Compose, client.APIClient, error) {
				return fake, oldHost(), nil // docker side: one running container, see compose_rollback_test.go
			}
			pullImage = tt.pull
			imageExists = func(context.Context, string) bool { return tt.local }

			err = app.PullAndApply(context.Background(), applyYAML("2"), tt.mustPull)
			if tt.wantErr == "" {
				assert.NilError(t, err)
			} else {
				assert.ErrorContains(t, err, tt.wantErr)
			}

			written, err := os.ReadFile(file)
			assert.NilError(t, err)
			assert.Equal(t, string(written), string(applyYAML(tt.wantTag)))
			assert.DeepEqual(t, fake.ups, tt.wantUps)
		})
	}
}
