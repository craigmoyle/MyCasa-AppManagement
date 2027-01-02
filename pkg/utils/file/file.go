// Package file holds the few file helpers this service used from CasaOS-Common, with the same behaviour. Theirs pulls
// in the archived mholt/archiver.
package file

import (
	"io"
	"io/fs"
	"os"
)

// CheckNotExist reports whether nothing is at path.
func CheckNotExist(path string) bool {
	_, err := os.Stat(path)
	return os.IsNotExist(err)
}

// Exists reports whether path can be stat'ed.
func Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// MkDir creates path and its parents, and leaves path 0777: containers with any user write to it.
func MkDir(path string) error {
	if err := os.MkdirAll(path, os.ModePerm); err != nil {
		return err
	}
	return os.Chmod(path, 0o777)
}

// IsNotExistMkDir is MkDir for a path that does not exist; an existing one is left as it is.
func IsNotExistMkDir(path string) error {
	if CheckNotExist(path) {
		return MkDir(path)
	}
	return nil
}

// RMDir removes path and everything below it.
func RMDir(path string) error {
	return os.RemoveAll(path)
}

// CopySingleFile replaces dst with a copy of src, mode included.
func CopySingleFile(src, dst string) error {
	if Exists(dst) {
		_ = os.Remove(dst)
	}

	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()

	if _, err := io.Copy(out, in); err != nil {
		return err
	}

	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	return os.Chmod(dst, info.Mode())
}

// ReadFullFile is the content of path, empty if it cannot be read.
func ReadFullFile(path string) []byte {
	content, err := os.ReadFile(path)
	if err != nil {
		return []byte("")
	}
	return content
}

// WriteToFullPath replaces the content of path. An existing file keeps its mode; a new one is created first (0666 less
// the umask), so perm does not apply to it, as before.
func WriteToFullPath(data []byte, path string, perm fs.FileMode) error {
	if CheckNotExist(path) {
		created, err := os.Create(path)
		if err != nil {
			return err
		}
		if err := created.Close(); err != nil {
			return err
		}
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC|os.O_CREATE, perm)
	if err != nil {
		return err
	}
	defer f.Close()

	_, err = f.Write(data)
	return err
}

// CreateFileAndWriteContent writes content at the start of path, creating it if needed. It does not truncate.
func CreateFileAndWriteContent(path string, content string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o666)
	if err != nil {
		return err
	}
	defer f.Close()

	_, err = f.WriteString(content)
	return err
}
