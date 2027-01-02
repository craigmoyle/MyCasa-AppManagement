package service

import (
	"testing"

	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/config"
	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"gotest.tools/v3/assert"
)

// The same app in two stores must always resolve to the first store of the config (it used to be a random one per call).
func TestComposeAppFirstStoreWins(t *testing.T) {
	logger.LogInitConsoleOnly()

	urls := []string{"https://a.example/store.zip", "https://b.example/store.zip"}

	defer func(old []string) { config.ServerInfo.AppStoreList = old }(config.ServerInfo.AppStoreList)

	for i, u := range urls {
		store, err := AppStoreByURL(u)
		assert.NilError(t, err)

		app, err := NewComposeAppFromYAML([]byte("name: plex\nservices:\n  plex:\n    image: r/plex:1."+string(rune('0'+i))+"\nx-casaos:\n  main: plex\n"), true, true)
		assert.NilError(t, err)

		store.(*appStore).catalog = map[string]*ComposeApp{"plex": app}
	}

	m := &AppStoreManagement{}

	for _, order := range [][]string{urls, {urls[1], urls[0]}} {
		config.ServerInfo.AppStoreList = order

		want := "r/plex:1.0"
		if order[0] == urls[1] {
			want = "r/plex:1.1"
		}

		for i := 0; i < 50; i++ {
			app, err := m.ComposeApp("plex")
			assert.NilError(t, err)
			assert.Equal(t, app.Services["plex"].Image, want)

			catalog, err := m.Catalog()
			assert.NilError(t, err)
			assert.Equal(t, catalog["plex"].Services["plex"].Image, want)
		}
	}
}
