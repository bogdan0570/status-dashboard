// Package persist saves the app's runtime state (check history and alert
// state) to a JSON file and loads it back, so a restart continues from the
// last save instead of starting empty.
package persist

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/bogdan0570/status-dashboard/internal/alerts"
	"github.com/bogdan0570/status-dashboard/internal/store"
)

// version is bumped when the file format changes in an incompatible way.
const version = 1

// State is everything that is saved.
type State struct {
	Version int                           `json:"version"`
	SavedAt time.Time                     `json:"savedAt"`
	History map[string][]store.Entry      `json:"history"`
	Alerts  map[string]alerts.TargetState `json:"alerts"`
}

// Load reads the state file. A missing file returns an error that
// errors.Is(err, os.ErrNotExist) recognizes.
func Load(path string) (State, error) {
	var st State
	data, err := os.ReadFile(path)
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, fmt.Errorf("%s is not valid: %w", path, err)
	}
	if st.Version != version {
		return st, fmt.Errorf("%s has version %d, expected %d", path, st.Version, version)
	}
	return st, nil
}

// Save writes the state to path. It writes a temporary file first and renames
// it over path, so a crash during the save never leaves a half-written file.
func Save(path string, st State) error {
	st.Version = version
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-"+filepath.Base(path))
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
