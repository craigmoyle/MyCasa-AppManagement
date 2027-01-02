package config

import (
	"os"
	"path/filepath"
	"testing"
)

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func loose(t *testing.T, path string, m os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, m); err != nil {
		t.Fatal(err)
	}
}

func useTempPaths(t *testing.T) (apps, env string) {
	t.Helper()
	root := t.TempDir()
	apps, env = filepath.Join(root, "apps"), filepath.Join(root, "env")
	oldApps, oldEnv, oldGlobal := AppInfo.AppsPath, AppManagementGlobalEnvFilePath, Global
	AppInfo.AppsPath, AppManagementGlobalEnvFilePath, Global = apps, env, map[string]string{"KEY": "v"}
	t.Cleanup(func() { AppInfo.AppsPath, AppManagementGlobalEnvFilePath, Global = oldApps, oldEnv, oldGlobal })
	return apps, env
}

func TestTightenPermissions(t *testing.T) {
	apps, env := useTempPaths(t)
	outside := t.TempDir()
	app, data := filepath.Join(apps, "a"), filepath.Join(apps, "a", "data")
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(env, []byte("KEY=v\n"), 0o600)
	os.Symlink(outside, filepath.Join(apps, "link"))
	for _, p := range []string{apps, app, data, outside} {
		loose(t, p, 0o777)
	}
	loose(t, env, 0o644)

	TightenPermissions()

	// bind-mounted data inside an app folder and symlink targets are left alone
	for path, want := range map[string]os.FileMode{apps: 0o755, app: 0o755, env: 0o600, data: 0o777, outside: 0o777} {
		if got := mode(t, path); got != want {
			t.Errorf("%s: %o, want %o", path, got, want)
		}
	}
}

func TestSaveGlobalIsPrivate(t *testing.T) {
	_, env := useTempPaths(t)

	for range 2 { // new file, then one left at 0644 by an older version
		if err := SaveGlobal(); err != nil {
			t.Fatal(err)
		}
		if got := mode(t, env); got != 0o600 {
			t.Fatalf("%o", got)
		}
		loose(t, env, 0o644)
	}
	if content, _ := os.ReadFile(env); string(content) != "KEY=v\n" {
		t.Fatalf("%q", content)
	}
}

// the file holds the update webhook URL, which is a secret
func TestTightenPermissionsConfigFile(t *testing.T) {
	useTempPaths(t)
	old := ConfigFilePath
	ConfigFilePath = filepath.Join(t.TempDir(), "app-management.conf")
	t.Cleanup(func() { ConfigFilePath = old })
	os.WriteFile(ConfigFilePath, []byte("[app]\n"), 0o644)
	loose(t, ConfigFilePath, 0o644)

	TightenPermissions()

	if got := mode(t, ConfigFilePath); got != 0o600 {
		t.Fatalf("%o", got)
	}
}
