package imageupdate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"go.uber.org/zap"
)

// state is what survives a restart: the latest results and which transitions were already notified.
type state struct {
	Version   int                  `json:"version"`
	LastRunAt time.Time            `json:"last_run_at"`
	Apps      map[string]AppResult `json:"apps"`
	Notified  map[string]string    `json:"notified"` // "<app>|<image>" -> latest digest or tag already announced
}

func loadState(path string) *state {
	st := &state{Version: 1, Apps: map[string]AppResult{}, Notified: map[string]string{}}
	if path == "" {
		return st
	}

	b, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			logger.Error("image update state unreadable, starting empty", zap.Error(err))
		}
		return st
	}

	loaded := &state{}
	if err := json.Unmarshal(b, loaded); err != nil {
		logger.Error("image update state corrupt, starting empty", zap.Error(err))
		_ = os.Rename(path, path+".bad")
		return st
	}
	if loaded.Apps != nil {
		st.Apps = loaded.Apps
	}
	if loaded.Notified != nil {
		st.Notified = loaded.Notified
	}
	st.LastRunAt = loaded.LastRunAt
	return st
}

// save writes the file atomically (temp file in the same dir, fsync, rename) with mode 0600.
func (st *state) save(path string) {
	if path == "" {
		return
	}

	b, err := json.MarshalIndent(st, "", "  ")
	if err == nil {
		err = writeAtomic(path, b)
	}
	if err != nil {
		logger.Error("failed to save image update state", zap.Error(err))
	}
}

func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".image-updates-*.tmp") // CreateTemp is 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
