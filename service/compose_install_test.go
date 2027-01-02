package service_test

import (
	"testing"

	"github.com/IceWhaleTech/CasaOS-AppManagement/service"
	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"gotest.tools/v3/assert"
)

// Install: the request is a compose file (`$$` is a literal `$`); what lands on disk must load back to the same values.
func TestInstallKeepsDollarValues(t *testing.T) {
	logger.LogInitConsoleOnly()

	request := []byte(`name: rt
services:
  rt:
    image: busybox:latest
    command: ["sh", "-c", "echo $$HOME $$$$"]
    environment:
      ONE: pa$$word
      TWO: pa$$$$word
      BCRYPT: "$$2y$$05$$abc"
      LONE: pa$word
      TRAILING: "a$$"
      USER_ID: $PUID
      ZONE: ${TZ}
      ID: $AppID
    volumes:
      - /DATA/AppData/$AppID:/config
    labels:
      l: "u:$$apr1$$x"
x-casaos:
  main: rt
  index: /?q=$$a
  title:
    en_us: rt
`)
	app, err := service.NewComposeAppFromYAML(request, false, true)
	assert.NilError(t, err)
	written, err := service.GenerateYAMLFromInstall(*app)
	assert.NilError(t, err)

	installed, _ := load(t, written)
	env := installed.Services["rt"].Environment
	for name, want := range map[string]string{
		"ONE": "pa$word", "TWO": "pa$$word", "BCRYPT": "$2y$05$abc", "LONE": "pa$word", "TRAILING": "a$",
		"ID": "rt",
	} {
		assert.Equal(t, *env[name], want, "%s in:\n%s", name, written)
	}
	// CasaOS variables are still filled in
	for _, name := range []string{"USER_ID", "ZONE"} {
		assert.Assert(t, *env[name] != "" && (*env[name])[0] != '$', "%s=%q in:\n%s", name, *env[name], written)
	}
	assert.DeepEqual(t, []string(installed.Services["rt"].Command), []string{"sh", "-c", "echo $HOME $$"})
	assert.Equal(t, installed.Services["rt"].Labels["l"], "u:$apr1$x")
	assert.Equal(t, installed.Extensions["x-casaos"].(map[string]interface{})["index"], "/?q=$a")
	assert.Equal(t, installed.Services["rt"].Volumes[0].Source, "/DATA/AppData/rt")
}
