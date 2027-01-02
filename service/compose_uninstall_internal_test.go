package service

import (
	"path/filepath"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
)

// Uninstalling used to delete <prefix>/<name> for any mount that merely contained the app's name.
func TestUninstallOnlyDeletesTheAppsOwnConfigFolder(t *testing.T) {
	own := filepath.Join(appDataRoot, "movies")
	for _, c := range []struct{ source, want string }{
		{own, own},
		{own + "/config", own},
		{"/DATA/movies-library", ""},
		{"/DATA/AppData/movies-old/config", ""},
		{"/mnt/nas/movies", ""},
		{"/DATA/AppData/movies/../plex", ""},
		{"/DATA/AppData", ""},
	} {
		app := &ComposeApp{Name: "movies", Services: types.Services{"app": {ContainerSpec: types.ContainerSpec{Volumes: []types.ServiceVolumeConfig{{Type: types.VolumeTypeBind, Source: c.source, Target: "/x"}}}}}}
		if got := app.configFolder(); got != c.want {
			t.Errorf("mounting %s: would delete %q, want %q", c.source, got, c.want)
		}
	}
}

// A compose project made outside CasaOS lives in the user's own folder, which is not ours to delete.
func TestUninstallOnlyDeletesProjectFoldersCasaOSMade(t *testing.T) {
	for dir, want := range map[string]bool{
		"/var/lib/casaos/apps/plex":        true,
		"/var/lib/casaos/apps":             false,
		"/var/lib/casaos/apps/../db":       false,
		"/var/lib/casaos/apps-backup/plex": false,
		"/home/craig/project":              false,
		"":                                 false,
	} {
		if got := isInside(dir, "/var/lib/casaos/apps"); got != want {
			t.Errorf("isInside(%q) = %v, want %v", dir, got, want)
		}
	}
}
