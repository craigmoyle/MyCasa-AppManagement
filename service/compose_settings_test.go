package service_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/IceWhaleTech/CasaOS-AppManagement/service"
	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"gotest.tools/v3/assert"
)

// a compose file as it lies on disk: `$$` is a literal `$`
const settingsCompose = `name: rt
services:
  rt:
    image: busybox:latest
    command: ["sh", "-c", "echo $$HOME $$$$"]
    environment:
      DOLLAR: $$VALUE
      TWO: a$$$$b
      BCRYPT: "$$2y$$05$$abc"
      EQUALS: a=b=c
      B64: YWI=
      QUOTES: 'say "hi"'
      NUM: 42
      BOOL: true
      HASH: "abc # def"
      SPACES: "  two  words  "
      UNICODE: "héllo ☃ 日本"
      EMPTY: ""
      HEX: "0x52908400098527886E0F7030069857D2E4169EE7"
      NOVALUE_NOT_IN_HOST_ENV:
    labels:
      l: "u:$$apr1$$x"
    healthcheck:
      test: ["CMD-SHELL", "test -n $$HOME"]
x-casaos:
  main: rt
  index: /?q=$$a
  title:
    en_us: rt
`

func load(t *testing.T, yaml []byte) (*service.ComposeApp, string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "docker-compose.yml")
	assert.NilError(t, os.WriteFile(file, yaml, 0o600))
	app, err := service.LoadComposeAppFromConfigFile("rt", file)
	assert.NilError(t, err)
	return app, string(yaml)
}

// what the app is after loading: the values the containers get
func effective(app *service.ComposeApp) map[string]interface{} {
	s := app.Services["rt"]
	return map[string]interface{}{
		"env": s.Environment, "command": s.Command, "labels": s.Labels["l"],
		"health": s.HealthCheck.Test, "index": app.Extensions["x-casaos"].(map[string]interface{})["index"],
	}
}

// Settings: GET the YAML, send it back unchanged, write it.
func settingsSave(t *testing.T, app *service.ComposeApp) []byte {
	t.Helper()
	got, err := service.GenerateYAMLFromComposeApp(*app)
	assert.NilError(t, err)
	sent, err := service.NewComposeAppFromYAML(got, true, true)
	assert.NilError(t, err)
	written, err := service.GenerateYAMLFromSettings(*sent)
	assert.NilError(t, err)
	return written
}

func TestSettingsRoundTripKeepsValues(t *testing.T) {
	logger.LogInitConsoleOnly()

	first, _ := load(t, []byte(settingsCompose))
	want := effective(first)
	assert.Equal(t, *first.Services["rt"].Environment["DOLLAR"], "$VALUE")
	assert.Equal(t, *first.Services["rt"].Environment["TWO"], "a$$b")

	one, file1 := load(t, settingsSave(t, first))
	assert.DeepEqual(t, effective(one), want)
	two, file2 := load(t, settingsSave(t, one))
	assert.DeepEqual(t, effective(two), want)
	assert.Equal(t, file2, file1) // no growth
}

// yaml.v3 leaves big hex numbers unquoted; the browser would read them as numbers and lose digits
func TestSettingsYAMLQuotesNumberLikeStrings(t *testing.T) {
	logger.LogInitConsoleOnly()
	app, _ := load(t, []byte(settingsCompose))
	got, err := service.GenerateYAMLFromComposeApp(*app)
	assert.NilError(t, err)
	assert.Assert(t, strings.Contains(string(got), `HEX: "0x52908400098527886E0F7030069857D2E4169EE7"`), string(got))
}

// A value typed in the form with a single `$` is literal; a CasaOS variable in a path still interpolates.
func TestSettingsLoneDollarAndStoreVariables(t *testing.T) {
	logger.LogInitConsoleOnly()
	sent, err := service.NewComposeAppFromYAML([]byte(`name: rt
services:
  rt:
    image: busybox:latest
    command: ["echo", "pa$word", "$TZ_NOT_OURS"]
    environment:
      TYPED: pa$word
      TYPED_VAR: $PUID
    volumes:
      - type: bind
        source: /DATA/AppData/$AppID/config
        target: /config
`), true, true)
	assert.NilError(t, err)
	written, err := service.GenerateYAMLFromSettings(*sent)
	assert.NilError(t, err)
	app, _ := load(t, written)
	s := app.Services["rt"]
	assert.Equal(t, *s.Environment["TYPED"], "pa$word")
	assert.Equal(t, *s.Environment["TYPED_VAR"], "$PUID") // env was always literal on save
	assert.DeepEqual(t, []string(s.Command), []string{"echo", "pa$word", "$TZ_NOT_OURS"})
	assert.Equal(t, s.Volumes[0].Source, "/DATA/AppData/rt/config")
}

// Store-style files keep interpolating $PUID/$PGID/$TZ/$AppID.
func TestStoreVariablesStillInterpolate(t *testing.T) {
	logger.LogInitConsoleOnly()
	app, _ := load(t, []byte(`name: rt
services:
  rt:
    image: busybox:latest
    environment: ["PUID=$PUID", "PGID=$PGID", "TZ=$TZ", "ID=$AppID"]
    volumes: ["/DATA/AppData/$AppID:/config"]
`))
	env := app.Services["rt"].Environment
	assert.Equal(t, *env["PUID"], "1000")
	assert.Equal(t, *env["PGID"], "1000")
	assert.Assert(t, !strings.Contains(*env["TZ"], "$"))
	assert.Equal(t, *env["ID"], "rt")
	assert.Equal(t, app.Services["rt"].Volumes[0].Source, "/DATA/AppData/rt")

	saved, _ := load(t, settingsSave(t, app))
	assert.DeepEqual(t, saved.Services["rt"].Environment, env)
}
