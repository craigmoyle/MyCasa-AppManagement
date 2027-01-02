package config

import (
	"os"
	"path/filepath"
)

// TightenPermissions brings an existing box to the modes new installs get: the apps directory and each app
// folder 0755 (they were 0777), the global env file with its API keys and the config file with its webhook
// secret 0600.
func TightenPermissions() {
	entries, err := os.ReadDir(AppInfo.AppsPath)
	if err == nil {
		_ = os.Chmod(AppInfo.AppsPath, 0o755)
	}
	for _, e := range entries {
		if e.IsDir() { // false for a symlink
			_ = os.Chmod(filepath.Join(AppInfo.AppsPath, e.Name()), 0o755)
		}
	}
	_ = os.Chmod(AppManagementGlobalEnvFilePath, 0o600)
	_ = os.Chmod(ConfigFilePath, 0o600)
}
