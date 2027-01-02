package downloadHelper

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"gotest.tools/v3/assert"
)

func storeZip(t *testing.T, modes map[string]fs.FileMode) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, mode := range modes {
		header := &zip.FileHeader{Name: name, Method: zip.Store}
		header.SetMode(mode)
		f, err := w.CreateHeader(header)
		assert.NilError(t, err)
		if !mode.IsDir() {
			_, err = f.Write([]byte("content of " + name))
			assert.NilError(t, err)
		}
	}
	assert.NilError(t, w.Close())
	return buf.Bytes()
}

func serve(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server.URL
}

func serveBytes(t *testing.T, content []byte) string {
	t.Helper()
	return serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(content) })
}

func TestDownloadStripsDangerousModes(t *testing.T) {
	url := serveBytes(t, storeZip(t, map[string]fs.FileMode{
		"store-main/Apps/":          fs.ModeDir | 0o777,
		"store-main/Apps/a/suid":    fs.ModeSetuid | 0o755,
		"store-main/Apps/a/sgid":    fs.ModeSetgid | 0o755,
		"store-main/Apps/a/sticky":  fs.ModeSticky | 0o755,
		"store-main/Apps/a/shared":  0o666,
		"store-main/Apps/a/private": 0o600,
		"store-main/Apps/a/link":    fs.ModeSymlink | 0o777,
	}))

	dst := filepath.Join(t.TempDir(), "store")
	assert.NilError(t, Download(url+"/store/main.zip", dst))

	assert.NilError(t, filepath.WalkDir(dst, func(path string, d fs.DirEntry, err error) error {
		assert.NilError(t, err)
		info, err := d.Info()
		assert.NilError(t, err)
		if m := info.Mode(); m&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky|fs.ModeSymlink) != 0 || m.Perm()&0o022 != 0 {
			t.Errorf("%s: %v", path, m)
		}
		return nil
	}))

	content, err := os.ReadFile(filepath.Join(dst, "store-main/Apps/a/suid"))
	assert.NilError(t, err)
	assert.Equal(t, string(content), "content of store-main/Apps/a/suid")

	info, err := os.Stat(filepath.Join(dst, "store-main/Apps/a/private"))
	assert.NilError(t, err)
	assert.Equal(t, info.Mode().Perm(), fs.FileMode(0o600))
}

// a directory URL would otherwise let the server name the next source, in any protocol
func TestDownloadIgnoresXTerraformGet(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret")
	assert.NilError(t, os.WriteFile(secret, []byte("secret"), 0o600))

	url := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Terraform-Get", "file://"+filepath.Dir(secret))
	})

	dst := filepath.Join(t.TempDir(), "store")
	_ = Download(url+"/store/", dst)

	_, err := os.Lstat(dst)
	assert.Assert(t, os.IsNotExist(err), "server switched the protocol: %v", err)
}

func TestDownloadOnlyHTTP(t *testing.T) {
	src := filepath.Join(t.TempDir(), "main.zip")
	assert.NilError(t, os.WriteFile(src, storeZip(t, map[string]fs.FileMode{"Apps/a/f": 0o644}), 0o600))

	for _, url := range []string{src, "file://" + src, "file::" + src, "git::https://example.invalid/x.git"} {
		err := Download(url, filepath.Join(t.TempDir(), "store"))
		assert.ErrorContains(t, err, "not supported for scheme", url)
	}
}

func TestDownloadSizeCap(t *testing.T) {
	content := storeZip(t, map[string]fs.FileMode{"Apps/a/f": 0o644})
	old := maxDownloadBytes
	maxDownloadBytes = int64(len(content) - 1)
	defer func() { maxDownloadBytes = old }()

	dst := filepath.Join(t.TempDir(), "store")
	assert.Assert(t, Download(serveBytes(t, content)+"/main.zip", dst) != nil)

	maxDownloadBytes = int64(len(content))
	assert.NilError(t, Download(serveBytes(t, content)+"/main.zip", dst))
}
