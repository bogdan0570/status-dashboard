package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bogdan0570/status-dashboard/internal/alerts"
	"github.com/bogdan0570/status-dashboard/internal/configstore"
	"github.com/bogdan0570/status-dashboard/internal/schemas"
	"github.com/bogdan0570/status-dashboard/internal/store"
)

// startScheduler loads the YAML into a config store and runs a scheduler
// until the test ends. Every check runs every 200ms.
func startScheduler(t *testing.T, objects string) (*configstore.Store, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	op := filepath.Join(dir, "objects.yaml")
	cp := filepath.Join(dir, "config.yaml")
	os.WriteFile(op, []byte(objects), 0o644)
	os.WriteFile(cp, []byte("interval: 200ms\n"), 0o644)
	cfg, err := configstore.Load(op, cp)
	if err != nil {
		t.Fatal(err)
	}
	results := store.New()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		NewScheduler(cfg, results, alerts.New(3), nil).Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done // Run must return once its workers have stopped
	})
	return cfg, results
}

// servers returns a fast HTTP server and one that takes 1s to answer.
func servers(t *testing.T) (fast, slow string) {
	f := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(time.Second):
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(f.Close)
	t.Cleanup(s.Close)
	return f.URL, s.URL
}

func TestSlowTargetDoesNotDelayOthers(t *testing.T) {
	fast, slow := servers(t)
	_, results := startScheduler(t, `targets:
  - {name: Fast, type: http, address: "`+fast+`", timeout: 3s}
  - {name: Slow, type: http, address: "`+slow+`", timeout: 3s}
`)
	time.Sleep(1500 * time.Millisecond)

	nFast, nSlow := len(results.History("Fast")), len(results.History("Slow"))
	t.Logf("in 1.5s: Fast checked %d times, Slow %d times", nFast, nSlow)
	// One shared round would hold Fast to Slow's pace (about 2 checks in 1.5s).
	if nFast < 5 {
		t.Errorf("Fast was checked %d times in 1.5s at a 200ms interval; the slow target is holding it back", nFast)
	}
	if nSlow > 2 {
		t.Errorf("Slow was checked %d times, but each check takes 1s", nSlow)
	}
}

func TestDeletedTargetStopsAndStaysGone(t *testing.T) {
	fast, slow := servers(t)
	cfg, results := startScheduler(t, `targets:
  - {name: Fast, type: http, address: "`+fast+`", timeout: 3s}
  - {name: Slow, type: http, address: "`+slow+`", timeout: 3s}
`)
	time.Sleep(300 * time.Millisecond) // Slow is now in the middle of its first check

	if err := cfg.Delete("Slow"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond) // long enough for the cancelled check to have finished

	if n := len(results.History("Slow")); n != 0 {
		t.Errorf("deleted target has %d results; its in-flight check must be dropped", n)
	}
	if len(results.History("Fast")) == 0 {
		t.Error("the other target stopped being checked")
	}
}

func targetFor(name, url string) schemas.Target {
	return schemas.Target{Name: name, Type: "http", Adress: url, Timeout: 3 * time.Second}
}

func TestAddedTargetIsCheckedRightAway(t *testing.T) {
	fast, _ := servers(t)
	cfg, results := startScheduler(t, "targets: []\n")

	if err := cfg.SetInterval(time.Hour); err != nil { // only the immediate first check can happen
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if err := cfg.Add(targetFor("New", fast)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(results.History("New")) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("a new target was not checked within 2s")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
