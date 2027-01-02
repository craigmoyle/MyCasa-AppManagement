package file

import (
	"os"
	"path/filepath"
	"testing"

	"gotest.tools/v3/assert"
)

func TestHelpers(t *testing.T) {
	dir := t.TempDir()

	folder := filepath.Join(dir, "a", "b")
	assert.NilError(t, IsNotExistMkDir(folder))
	info, err := os.Stat(folder)
	assert.NilError(t, err)
	assert.Equal(t, info.Mode().Perm(), os.FileMode(0o777))

	source, backup := filepath.Join(folder, "compose.yml"), filepath.Join(folder, "compose.yml.bak")
	assert.NilError(t, os.WriteFile(source, []byte("old content"), 0o600))
	assert.NilError(t, CopySingleFile(source, backup))
	assert.NilError(t, WriteToFullPath([]byte("new"), source, 0o644))
	assert.Equal(t, string(ReadFullFile(source)), "new")

	// an update that fails copies the backup back, mode included
	assert.NilError(t, CopySingleFile(backup, source))
	assert.Equal(t, string(ReadFullFile(source)), "old content")
	info, err = os.Stat(source)
	assert.NilError(t, err)
	assert.Equal(t, info.Mode().Perm(), os.FileMode(0o600))

	assert.NilError(t, RMDir(filepath.Join(dir, "a")))
	assert.Assert(t, !Exists(folder))
	assert.NilError(t, RMDir(folder))
	assert.Equal(t, string(ReadFullFile(source)), "")
}
