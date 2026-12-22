package config

import (
	"os"
	"path/filepath"
	"testing"
)

func load(t *testing.T, content string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app-management.conf")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	// start from the compiled-in defaults
	old := *AppInfo
	t.Cleanup(func() { *AppInfo = old })
	InitSetup(path, "")
}

func TestUpdateCheckDefaultsWhenNotConfigured(t *testing.T) {
	load(t, "[app]\nLogPath = /tmp/x\n")
	if !AppInfo.UpdateCheckEnabled || AppInfo.UpdateCheckInterval != "12h" || AppInfo.UpdateNotifyWebhook != "" || AppInfo.UpdateNotifyFormat != "ntfy" {
		t.Fatalf("%+v", AppInfo)
	}
}

func TestUpdateCheckConfigured(t *testing.T) {
	load(t, "[app]\nUpdateCheckEnabled = false\nUpdateCheckInterval = 6h\nUpdateNotifyWebhook = https://ntfy.example/topic\nUpdateNotifyFormat = json\n")
	if AppInfo.UpdateCheckEnabled || AppInfo.UpdateCheckInterval != "6h" || AppInfo.UpdateNotifyWebhook != "https://ntfy.example/topic" || AppInfo.UpdateNotifyFormat != "json" {
		t.Fatalf("%+v", AppInfo)
	}
}
