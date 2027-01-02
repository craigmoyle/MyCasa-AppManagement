package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"github.com/compose-spec/compose-go/v2/types"
	"gopkg.in/yaml.v3"
	"gotest.tools/v3/assert"
)

func loadFile(t *testing.T, content string) *ComposeApp {
	t.Helper()
	logger.LogInitConsoleOnly()
	file := filepath.Join(t.TempDir(), "docker-compose.yml")
	assert.NilError(t, os.WriteFile(file, []byte(content), 0o600))
	app, err := LoadComposeAppFromConfigFile("t", file)
	assert.NilError(t, err)
	return app
}

// A missing folder can be a drive that is not mounted: only the short syntax (or asking for it) creates it.
func TestOnlyTheShortSyntaxCreatesHostFolders(t *testing.T) {
	dir := t.TempDir()
	compose := "name: t\nservices:\n  t:\n    image: busybox\n    volumes:\n" +
		"      - " + dir + "/short:/short\n" +
		"      - {type: bind, source: " + dir + "/long, target: /long}\n" +
		"      - {type: bind, source: " + dir + "/options, target: /options, bind: {propagation: rslave}}\n" +
		"      - {type: bind, source: " + dir + "/asked, target: /asked, bind: {create_host_path: true}}\n"
	want := map[string]bool{"/short": true, "/long": false, "/options": false, "/asked": true}

	loaded := loadFile(t, compose)
	written, err := GenerateYAMLFromComposeApp(*loaded)
	assert.NilError(t, err)
	parsed, err := NewComposeAppFromYAML([]byte(compose), true, true)
	assert.NilError(t, err)
	saved, err := GenerateYAMLFromSettings(*parsed)
	assert.NilError(t, err)

	// the file as it is, and as the app writes it back
	for _, app := range []*ComposeApp{loaded, loadFile(t, string(written)), loadFile(t, string(saved))} {
		assert.NilError(t, app.prepare())
		got := map[string]bool{}
		for _, v := range app.Services["t"].Volumes {
			got[v.Target] = v.Bind != nil && bool(v.Bind.CreateHostPath)
			assert.Assert(t, v.Bind != nil, "no bind section: compose would create %s", v.Source)
		}
		assert.DeepEqual(t, got, want)
	}
}

// v2.23.3 accepted a limit set both ways and applied the one under `deploy`; installed apps have such files.
func TestConflictingLimitsStillLoadAndDeployWins(t *testing.T) {
	compose := "name: t\nservices:\n  t:\n    image: busybox\n    mem_limit: 512m\n    mem_reservation: 64m\n    cpus: 2\n    pids_limit: 50\n" +
		"    deploy:\n      resources:\n        limits: {memory: 1G, cpus: \"1.5\"}\n        reservations: {memory: 128M}\n"

	check := func(app *ComposeApp) {
		t.Helper()
		s := app.Services["t"]
		assert.Equal(t, s.MemLimit, types.UnitBytes(1<<30))
		assert.Equal(t, s.Deploy.Resources.Limits.MemoryBytes, types.UnitBytes(1<<30))
		assert.Equal(t, s.MemReservation, types.UnitBytes(128<<20))
		assert.Equal(t, s.CPUS, float32(1.5))
		// not set under deploy: the service key applies
		assert.Equal(t, s.Deploy.Resources.Limits.Pids, int64(50))
		assert.Equal(t, s.PidsLimit, int64(50))
	}

	check(loadFile(t, compose))

	parsed, err := NewComposeAppFromYAML([]byte(compose), true, true)
	assert.NilError(t, err)
	check(parsed)
}

// Store and hand-written files can name a device with a variable; reading them without interpolation must not lose it.
func TestVariableDevicesSurviveWithoutInterpolation(t *testing.T) {
	logger.LogInitConsoleOnly()
	devices := []string{"${GPU_DEVICE:-/dev/dri}:/dev/dri", "/dev/null:/dev/null"}
	app, err := NewComposeAppFromYAML([]byte("name: t\nservices:\n  t:\n    image: busybox\n    devices:\n      - ${GPU_DEVICE:-/dev/dri}:/dev/dri\n      - /dev/null\n"), true, false, skipFileReferences)
	assert.NilError(t, err)

	served, err := yaml.Marshal(app)
	assert.NilError(t, err)
	var doc struct {
		Services map[string]struct{ Devices []string }
	}
	assert.NilError(t, yaml.Unmarshal(served, &doc))
	assert.DeepEqual(t, doc.Services["t"].Devices, devices)

}
