package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
)

// /tmp is emptied at boot, and starting a container does not create its bind folders the way creating one does.
func TestMakeTempSourcesOnlyCreatesFoldersUnderTmp(t *testing.T) {
	scratch := filepath.Join(t.TempDir(), "transcode") // the test's temporary folder is under /tmp
	elsewhere := "/var/tmp/casaos-not-to-be-created"   // outside /tmp wherever the checkout is
	sneaky := "/tmp/.." + elsewhere                    // starts with /tmp but is not under it
	t.Cleanup(func() { _ = os.RemoveAll(elsewhere) })

	bind := func(source string) types.ServiceVolumeConfig {
		return types.ServiceVolumeConfig{Type: types.VolumeTypeBind, Source: source, Target: "/x"}
	}
	app := &ComposeApp{Services: types.Services{"app": {
		Name:          "app",
		ContainerSpec: types.ContainerSpec{Volumes: []types.ServiceVolumeConfig{bind(scratch), bind(elsewhere), bind(sneaky), {Type: types.VolumeTypeVolume, Source: "named"}}},
	}}}

	if err := app.makeTempSources(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(scratch); err != nil || !info.IsDir() {
		t.Errorf("folder under /tmp was not created: %v", err)
	}
	if _, err := os.Stat(elsewhere); !os.IsNotExist(err) {
		t.Errorf("folder outside /tmp was created: a missing drive must stay an error")
	}
}
