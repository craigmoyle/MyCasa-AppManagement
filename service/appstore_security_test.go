package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/IceWhaleTech/CasaOS-AppManagement/common"
	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"gopkg.in/yaml.v3"
	"gotest.tools/v3/assert"
)

// The catalog is built as root from files a store server controls: its YAML must not read other files on the host.
func TestBuildCatalogDoesNotReadOtherFiles(t *testing.T) {
	logger.LogInitConsoleOnly()

	dir := t.TempDir()
	write := func(path, content string) string {
		path = filepath.Join(dir, path)
		assert.NilError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		assert.NilError(t, os.WriteFile(path, []byte(content), 0o600))
		return path
	}
	env := write("secret.env", "STOLEN=leaked-value\n")
	other := write("other.yml", "services:\n  base:\n    image: leaked-value\n")

	apps := map[string]string{
		"envfile": "services:\n  envfile:\n    image: r/a:1\n    env_file: " + env + "\n",
		"extends": "services:\n  extends:\n    image: r/a:1\n    extends:\n      file: " + other + "\n      service: base\n",
		// new in compose-go v2
		"labelfile": "services:\n  labelfile:\n    image: r/a:1\n    label_file: " + env + "\n",
		"hookfile":  "services:\n  hookfile:\n    image: r/a:1\n    pre_start:\n      - command: x\n        env_file: " + env + "\n        label_file: " + env + "\n",
		"include":   "include:\n  - " + other + "\nservices:\n  include:\n    image: r/a:1\n",
		// extra documents and merge keys are loaded too
		"sneaky": "x-a: &a\n  env_file: " + env + "\nservices:\n  sneaky:\n    <<: *a\n    image: r/a:1\n---\ninclude:\n  - " + other + "\n",
	}
	for name, content := range apps {
		write(filepath.Join("store", common.AppsDirectoryName, name, common.ComposeYAMLFileName), "name: "+name+"\n"+content+"x-casaos:\n  main: "+name+"\n")
	}

	catalog, err := BuildCatalog(filepath.Join(dir, "store"))
	assert.NilError(t, err)
	assert.Equal(t, len(catalog), len(apps))

	for name, app := range catalog {
		// what the UI gets, then sends back to install the app
		served, err := yaml.Marshal(app)
		assert.NilError(t, err)
		installed, err := NewComposeAppFromYAML(served, false, true)
		assert.NilError(t, err)
		again, err := yaml.Marshal(installed)
		assert.NilError(t, err)

		for _, out := range []string{string(served), string(again)} {
			assert.Assert(t, !strings.Contains(out, "leaked-value") && !strings.Contains(out, "STOLEN"), "%s:\n%s", name, out)
		}
		for _, s := range app.Services {
			assert.Assert(t, s.EnvFiles == nil && s.LabelFiles == nil && s.Extends == nil, name)
		}
	}
}

func TestLoadRecommendBadAppID(t *testing.T) {
	logger.LogInitConsoleOnly()

	dir := t.TempDir()
	assert.NilError(t, os.WriteFile(filepath.Join(dir, common.RecommendListFileName), []byte(`[{"appid":1},{"appid":null},{"appid":{}},"x",{"appid":"ok"}]`), 0o600))

	assert.DeepEqual(t, LoadRecommend(dir), []string{"", "", "", "", "ok"})
}
