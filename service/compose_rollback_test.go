package service

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/config"
	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"github.com/compose-spec/compose-go/types"
	"github.com/docker/compose/v2/pkg/api"
	dockerTypes "github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"gotest.tools/v3/assert"
)

// fakeHost is a Docker host with one container of service `t`: image names that a pull moves, and compose create/up.
type fakeHost struct {
	client.APIClient

	tags     map[string]string // image name -> image ID
	ran      string            // image ID of the container before the change, "" = no container
	running  bool
	tagErr   error
	upErr    []error
	ups      []string // image ID each up would create from
	creates  []string
	services []types.ServiceConfig // as last handed to up/create

	after     []dockerTypes.ContainerJSON // the container the up creates: one state per poll
	upOptions api.UpOptions
}

// fakeService is the compose side of fakeHost (compose's and docker's interfaces both have Events, so they cannot be one type).
type fakeService struct {
	api.Service
	f *fakeHost
}

func (s fakeService) Up(ctx context.Context, p *types.Project, o api.UpOptions) error {
	s.f.upOptions = o
	return s.f.up(p)
}

func (s fakeService) Create(ctx context.Context, p *types.Project, o api.CreateOptions) error {
	return s.f.create(p)
}

func (s fakeService) Stop(context.Context, string, api.StopOptions) error { return nil }

func (f *fakeHost) Close() error { return nil }

func (f *fakeHost) ContainerList(context.Context, dockerTypes.ContainerListOptions) ([]dockerTypes.Container, error) {
	labels := map[string]string{api.ServiceLabel: "t"}
	if len(f.ups) > 0 && len(f.after) > 0 {
		return []dockerTypes.Container{{ID: "n1", Labels: labels}}, nil
	}
	if f.ran == "" {
		return nil, nil
	}
	return []dockerTypes.Container{{ID: "c1", Labels: labels}}, nil
}

func (f *fakeHost) ContainerInspect(_ context.Context, id string) (dockerTypes.ContainerJSON, error) {
	if id == "n1" {
		c := f.after[0]
		if len(f.after) > 1 {
			f.after = f.after[1:]
		}
		return c, nil
	}
	return dockerTypes.ContainerJSON{
		ContainerJSONBase: &dockerTypes.ContainerJSONBase{Image: f.ran, State: &dockerTypes.ContainerState{Running: f.running}},
		Config:            &container.Config{Image: "r/app:latest"},
	}, nil
}

func (f *fakeHost) ImageInspectWithRaw(_ context.Context, ref string) (dockerTypes.ImageInspect, []byte, error) {
	return dockerTypes.ImageInspect{ID: f.tags[ref]}, nil, nil
}

func (f *fakeHost) ImageTag(_ context.Context, id, ref string) error {
	if f.tagErr != nil {
		return f.tagErr
	}
	f.tags[ref] = id
	return nil
}

func (f *fakeHost) up(p *types.Project) error {
	f.ups = append(f.ups, f.tags[p.Services[0].Image])
	f.services = append([]types.ServiceConfig{}, p.Services...)
	if len(f.ups) <= len(f.upErr) {
		return f.upErr[len(f.ups)-1]
	}
	return nil
}

func (f *fakeHost) create(p *types.Project) error {
	f.creates = append(f.creates, f.tags[p.Services[0].Image])
	f.services = append([]types.ServiceConfig{}, p.Services...)
	return nil
}

// use installs the fake; the pull moves r/app:latest to "new".
func (f *fakeHost) use(t *testing.T) {
	logger.LogInitConsoleOnly()
	a, p, e := newAPIService, pullImage, imageExists
	t.Cleanup(func() { newAPIService, pullImage, imageExists = a, p, e })
	newAPIService = func() (api.Service, client.APIClient, error) { return fakeService{f: f}, f, nil }
	pullImage = func(_ context.Context, ref string, _ func(io.ReadCloser)) error {
		f.tags[ref] = "new"
		return nil
	}
	imageExists = func(context.Context, string) bool { return true }
}

func oldHost() *fakeHost {
	return &fakeHost{tags: map[string]string{"r/app:latest": "old"}, ran: "old", running: true}
}

// like the store's Jellyfin: host devices that only some machines have
func deviceYAML(dir string) []byte {
	return []byte(`name: t
services:
  t:
    image: r/app:latest
    devices:
      - /nonexistent/vcsm:/dev/vcsm
      - ` + dir + `:/dev/here
    volumes:
      - ` + dir + `/config:/config
      - /anonymous
    tmpfs:
      - /run
x-casaos:
  main: t
  title:
    en_us: t
`)
}

func loadDeviceApp(t *testing.T) (*ComposeApp, string, []byte) {
	dir := t.TempDir()
	file := filepath.Join(dir, "docker-compose.yml")
	assert.NilError(t, os.WriteFile(file, deviceYAML(dir), 0o600))
	app, err := LoadComposeAppFromConfigFile("t", file)
	assert.NilError(t, err)
	return app, dir, deviceYAML(dir)
}

func assertPrepared(t *testing.T, f *fakeHost, dir, file string, yaml []byte) {
	t.Helper()
	assert.DeepEqual(t, f.services[0].Devices, []string{dir + ":/dev/here"})
	_, err := os.Stat(filepath.Join(dir, "config"))
	assert.NilError(t, err)
	written, err := os.ReadFile(file)
	assert.NilError(t, err)
	assert.Equal(t, string(written), string(yaml), "the compose file must not be rewritten")
}

// Every path that creates containers prepares the project the same way.
func TestEveryPathPreparesTheProject(t *testing.T) {
	config.Global["CASAOS_TEST_KEY"] = "v"
	defer delete(config.Global, "CASAOS_TEST_KEY")

	paths := map[string]func(*ComposeApp, *fakeHost, []byte) error{
		"custom update": func(a *ComposeApp, _ *fakeHost, _ []byte) error {
			return a.pullAndRecreate(context.Background(), []string{"t"})
		},
		"store update and settings": func(a *ComposeApp, _ *fakeHost, y []byte) error {
			return a.PullAndApply(context.Background(), y, false)
		},
		"global settings": func(a *ComposeApp, f *fakeHost, _ []byte) error {
			return a.UpWithCheckRequire(context.Background(), fakeService{f: f})
		},
		"install": func(a *ComposeApp, f *fakeHost, _ []byte) error {
			return a.Create(context.Background(), api.CreateOptions{}, fakeService{f: f})
		},
	}

	for name, run := range paths {
		t.Run(name, func(t *testing.T) {
			f := oldHost()
			f.use(t)
			app, dir, yaml := loadDeviceApp(t)
			app.ComposeFiles = []string{filepath.Join(dir, "docker-compose.yml")}

			assert.NilError(t, run(app, f, yaml))
			assertPrepared(t, f, dir, app.ComposeFiles[0], yaml)
			assert.Equal(t, *f.services[0].Environment["CASAOS_TEST_KEY"], "v")
		})
	}
}

// A failed recreate brings the previous container back on the previous image, or says that it could not.
func TestFailedChangeRestoresPrevious(t *testing.T) {
	boom := errors.New("no such file or directory")

	paths := map[string]func(*ComposeApp, []byte) error{
		"custom update": func(a *ComposeApp, _ []byte) error {
			return a.pullAndRecreate(context.Background(), []string{"t"})
		},
		"store update and settings": func(a *ComposeApp, y []byte) error {
			return a.PullAndApply(context.Background(), y, true)
		},
	}

	tests := []struct {
		name    string
		host    func() *fakeHost
		wantErr string
		ups     []string // image ID of each up
		creates []string
		tag     string // where the image name points afterwards
	}{
		{
			"restored",
			func() *fakeHost { f := oldHost(); f.upErr = []error{boom}; return f },
			"The previous version was restored", []string{"new", "old"}, nil, "old",
		},
		{
			"was stopped: restored, not started",
			func() *fakeHost { f := oldHost(); f.running = false; f.upErr = []error{boom}; return f },
			"The previous version was restored (stopped, as before)", []string{"new"}, []string{"old"}, "old",
		},
		{
			"restore fails too",
			func() *fakeHost { f := oldHost(); f.upErr = []error{boom, errors.New("again")}; return f },
			"could NOT be restored: again", []string{"new", "old"}, nil, "old",
		},
		{
			"old image is gone",
			func() *fakeHost {
				f := oldHost()
				f.upErr = []error{boom}
				f.tagErr = errors.New("no such image")
				return f
			},
			"but NOT the previous image", []string{"new", "new"}, nil, "new",
		},
		{
			"no container before",
			func() *fakeHost { f := oldHost(); f.ran = ""; f.upErr = []error{boom}; return f },
			"there was no previous container to restore", []string{"new"}, nil, "new",
		},
	}

	for path, run := range paths {
		for _, tt := range tests {
			t.Run(path+"/"+tt.name, func(t *testing.T) {
				f := tt.host()
				f.use(t)
				app, dir, yaml := loadDeviceApp(t)
				app.ComposeFiles = []string{filepath.Join(dir, "docker-compose.yml")}

				err := run(app, yaml)
				assert.ErrorContains(t, err, boom.Error())
				assert.ErrorContains(t, err, tt.wantErr)
				assert.DeepEqual(t, f.ups, tt.ups)
				assert.DeepEqual(t, f.creates, tt.creates)
				assert.Equal(t, f.tags["r/app:latest"], tt.tag)
			})
		}
	}
}
