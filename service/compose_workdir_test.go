package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/config"
	"gotest.tools/v3/assert"
)

func TestPrepareWorkingDirectoryMode(t *testing.T) {
	old := config.AppInfo.AppsPath
	config.AppInfo.AppsPath = filepath.Join(t.TempDir(), "apps")
	defer func() { config.AppInfo.AppsPath = old }()

	dir, err := (&ComposeService{}).PrepareWorkingDirectory("a")
	assert.NilError(t, err)

	for _, path := range []string{config.AppInfo.AppsPath, dir} {
		info, err := os.Stat(path)
		assert.NilError(t, err)
		assert.Equal(t, info.Mode().Perm(), os.FileMode(0o755), path)
	}
}
