package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	dockerTypes "github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"
	"gotest.tools/v3/assert"
)

// newContainer is what the daemon shows for a container the change created.
func newContainer(state dockerTypes.ContainerState, restarts int) dockerTypes.ContainerJSON {
	return dockerTypes.ContainerJSON{
		ContainerJSONBase: &dockerTypes.ContainerJSONBase{ID: "n1", Image: "new", RestartCount: restarts, State: &state},
		Config:            &container.Config{Image: "r/app:latest"},
	}
}

func ago(d time.Duration) string { return time.Now().Add(-d).Format(time.RFC3339Nano) }

func fastWatch(t *testing.T) {
	w, s, m, k := watchWindow, watchSettle, watchStartingMax, watchTick
	t.Cleanup(func() { watchWindow, watchSettle, watchStartingMax, watchTick = w, s, m, k })
	watchWindow, watchSettle, watchStartingMax, watchTick = 30*time.Millisecond, time.Hour, 200*time.Millisecond, 5*time.Millisecond
}

var changePaths = map[string]func(*ComposeApp, []byte) error{
	"custom update": func(a *ComposeApp, _ []byte) error {
		return a.pullAndRecreate(context.Background(), []string{"t"})
	},
	"store update and settings": func(a *ComposeApp, y []byte) error {
		return a.PullAndApply(context.Background(), y, true)
	},
}

func runChange(t *testing.T, path string, f *fakeHost) (error, string) {
	f.use(t)
	fastWatch(t)
	app, dir, yaml := loadDeviceApp(t)
	file := filepath.Join(dir, "docker-compose.yml")
	app.ComposeFiles = []string{file}
	// a settings save writes a different file
	yaml = append(yaml, []byte("# changed\n")...)
	err := changePaths[path](app, yaml)
	written, readErr := os.ReadFile(file)
	assert.NilError(t, readErr)
	return err, string(written)
}

// A new container that does not stay up fails the change, and nothing is rolled back.
func TestNewContainerMustStayUp(t *testing.T) {
	running := func(since time.Duration) dockerTypes.ContainerState {
		return dockerTypes.ContainerState{Status: "running", Running: true, StartedAt: ago(since)}
	}
	exited := func(code int) dockerTypes.ContainerState {
		return dockerTypes.ContainerState{Status: "exited", ExitCode: code, StartedAt: ago(time.Second)}
	}
	health := func(status string) dockerTypes.ContainerState {
		s := running(time.Second)
		s.Health = &dockerTypes.Health{Status: status}
		return s
	}
	restarting := dockerTypes.ContainerState{Status: "restarting", Running: true, Restarting: true, ExitCode: 3, StartedAt: ago(time.Second)}

	tests := []struct {
		name     string
		states   []dockerTypes.ContainerState // one per poll, the last one stays
		restarts int
		wantErr  []string // nil = success
	}{
		{"running", []dockerTypes.ContainerState{running(time.Second)}, 0, nil},
		{"one-shot that exits 0", []dockerTypes.ContainerState{exited(0)}, 0, nil},
		{"healthcheck still starting, then healthy", []dockerTypes.ContainerState{health("starting"), health("healthy")}, 0, nil},
		{"healthcheck never leaves starting", []dockerTypes.ContainerState{health("starting")}, 0, nil},
		{"restarted once, then stayed up", []dockerTypes.ContainerState{running(2 * time.Hour)}, 1, nil},
		// Docker reports a stopped container with a healthcheck as unhealthy
		{"one-shot with a healthcheck exits 0", []dockerTypes.ContainerState{{Status: "exited", StartedAt: ago(time.Second), Health: &dockerTypes.Health{Status: "unhealthy"}}}, 0, nil},
		{"exits non-zero", []dockerTypes.ContainerState{running(time.Second), exited(2)}, 0, []string{"exit code 2"}},
		{"restart loop", []dockerTypes.ContainerState{restarting}, 4, []string{"exit code 3", "restarted 4 times"}},
		{"restarted and not settled", []dockerTypes.ContainerState{restarting, running(time.Second)}, 1, []string{"exit code 3", "restarted 1 times"}},
		{"unhealthy", []dockerTypes.ContainerState{health("starting"), health("unhealthy")}, 0, []string{"unhealthy"}},
	}

	for path := range changePaths {
		for _, tt := range tests {
			t.Run(path+"/"+tt.name, func(t *testing.T) {
				f := oldHost()
				for _, s := range tt.states {
					f.after = append(f.after, newContainer(s, tt.restarts))
				}
				err, written := runChange(t, path, f)

				if tt.wantErr == nil {
					assert.NilError(t, err)
				} else {
					for _, want := range append(tt.wantErr, "service `t`", "boom: cannot open database", "NOT rolled back", "r/app:latest (old)") {
						assert.ErrorContains(t, err, want)
					}
				}
				assert.DeepEqual(t, f.ups, []string{"new"}) // no restore
				assert.Equal(t, f.tags["r/app:latest"], "new")
				if path == "store update and settings" {
					assert.Assert(t, bytes.HasSuffix([]byte(written), []byte("# changed\n")), "the new compose file stays")
				}
			})
		}
	}
}

// compose itself can report a container that ran and failed (a dependency that exits or is unhealthy): same answer.
func TestUpErrorAfterTheNewContainerRanIsNotRolledBack(t *testing.T) {
	for path := range changePaths {
		t.Run(path, func(t *testing.T) {
			f := oldHost()
			f.upErr = []error{errors.New("dependency failed to start")}
			f.after = []dockerTypes.ContainerJSON{newContainer(dockerTypes.ContainerState{Status: "exited", ExitCode: 1, StartedAt: ago(time.Second)}, 0)}
			err, _ := runChange(t, path, f)
			assert.ErrorContains(t, err, "dependency failed to start")
			assert.ErrorContains(t, err, "NOT rolled back")
			assert.DeepEqual(t, f.ups, []string{"new"})
		})

		t.Run(path+"/never started is still rolled back", func(t *testing.T) {
			f := oldHost()
			f.upErr = []error{errors.New("exec format error")}
			f.after = []dockerTypes.ContainerJSON{newContainer(dockerTypes.ContainerState{Status: "created", ExitCode: 128, StartedAt: "0001-01-01T00:00:00Z"}, 0)}
			err, _ := runChange(t, path, f)
			assert.ErrorContains(t, err, "exec format error")
			assert.ErrorContains(t, err, "The previous version")
			assert.DeepEqual(t, f.ups, []string{"new", "old"})
		})
	}
}

// Containers the change did not create (a stopped app's old exit codes) are not judged.
func TestUntouchedContainersAreNotWatched(t *testing.T) {
	f := oldHost()
	f.running = false
	err, _ := runChange(t, "custom update", f)
	assert.NilError(t, err)
}

func TestUpDoesNotUseComposeWait(t *testing.T) {
	// compose's --wait fails a one-shot that exits 0; the watch decides instead
	f := oldHost()
	err, _ := runChange(t, "custom update", f)
	assert.NilError(t, err)
	assert.Equal(t, f.upOptions.Start.Wait, false)
}

func TestLogTailIsShortAndMasked(t *testing.T) {
	got := cleanLogTail("\x1b[31mone\x1b[0m\n\nDB_PASSWORD=hunter2 token: abc123\nAuthorization: Bearer zzz postgres://u:p4ss@db/x\n" +
		string(bytes.Repeat([]byte("y"), 1000)) + "\n")
	for _, secret := range []string{"hunter2", "abc123", "zzz", "p4ss", "\x1b"} {
		assert.Assert(t, !bytes.Contains([]byte(got), []byte(secret)), got)
	}
	assert.Assert(t, len(got) < 500, len(got))
}

func (f *fakeHost) ContainerLogs(context.Context, string, dockerTypes.ContainerLogsOptions) (io.ReadCloser, error) {
	var b bytes.Buffer
	_, err := stdcopy.NewStdWriter(&b, stdcopy.Stderr).Write([]byte("boom: cannot open database\n"))
	return io.NopCloser(&b), err
}
