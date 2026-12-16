package persist

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdan0570/status-dashboard/internal/alerts"
	"github.com/bogdan0570/status-dashboard/internal/store"
)

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "state.json") // folder is created on save
	at := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	in := State{
		SavedAt: at,
		History: map[string][]store.Entry{
			"Redis": {{Up: false, Err: "refused", Latency: 3 * time.Millisecond, Checked: at}},
			"DNS":   {{Up: true, Loss: 33.3, Latency: 20 * time.Millisecond, Checked: at}},
		},
		Alerts: map[string]alerts.TargetState{"Redis": {Fails: 4, AlertSent: true, DownSince: at}},
	}
	if err := Save(path, in); err != nil {
		t.Fatalf("Save: %v", err)
	}
	out, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !out.SavedAt.Equal(at) {
		t.Errorf("SavedAt = %v, want %v", out.SavedAt, at)
	}
	r := out.History["Redis"][0]
	if r.Up || r.Err != "refused" || r.Latency != 3*time.Millisecond || !r.Checked.Equal(at) {
		t.Errorf("Redis entry = %+v", r)
	}
	if out.History["DNS"][0].Loss != 33.3 {
		t.Errorf("DNS loss = %v, want 33.3", out.History["DNS"][0].Loss)
	}
	if a := out.Alerts["Redis"]; a.Fails != 4 || !a.AlertSent || !a.DownSince.Equal(at) {
		t.Errorf("Redis alert state = %+v", a)
	}

	// No temporary files are left next to the state file.
	files, _ := os.ReadDir(filepath.Dir(path))
	if len(files) != 1 {
		t.Errorf("folder has %d files, want only state.json", len(files))
	}
}

func TestLoadMissing(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "nope.json"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("got %v, want os.ErrNotExist", err)
	}
}

func TestLoadCorruptAndWrongVersion(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.json")
	os.WriteFile(bad, []byte("{not json"), 0o644)
	if _, err := Load(bad); err == nil || !strings.Contains(err.Error(), "not valid") {
		t.Errorf("corrupt file: got %v, want 'not valid' error", err)
	}

	old := filepath.Join(dir, "old.json")
	os.WriteFile(old, []byte(`{"version": 99}`), 0o644)
	if _, err := Load(old); err == nil || !strings.Contains(err.Error(), "version") {
		t.Errorf("wrong version: got %v, want version error", err)
	}
}
