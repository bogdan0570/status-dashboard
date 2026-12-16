package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/bogdan0570/status-dashboard/internal/alerts"
	"github.com/bogdan0570/status-dashboard/internal/configstore"
	"github.com/bogdan0570/status-dashboard/internal/persist"
	"github.com/bogdan0570/status-dashboard/internal/store"
)

const (
	statePath = "data/state.json"
	saveEvery = 30 * time.Second
)

// loadState restores the history and alert state from the last save. Only
// targets that are still in the config are restored.
func loadState(cfg *configstore.Store, results *store.Store, alerter *alerts.Alerter) {
	st, err := persist.Load(statePath)
	switch {
	case errors.Is(err, os.ErrNotExist):
		log.Printf("no saved state yet, starting empty")
		return
	case err != nil:
		// Keep the bad file for inspection and start empty rather than refuse to run.
		bad := fmt.Sprintf("%s.bad-%s", statePath, time.Now().Format("20060102-150405"))
		os.Rename(statePath, bad)
		log.Printf("could not load saved state (%v), moved it to %s and starting empty", err, bad)
		return
	}

	history := map[string][]store.Entry{}
	states := map[string]alerts.TargetState{}
	for _, t := range cfg.Targets() {
		if h, ok := st.History[t.Name]; ok {
			history[t.Name] = h
		}
		if a, ok := st.Alerts[t.Name]; ok {
			states[t.Name] = a
		}
	}
	results.Restore(history)
	alerter.Restore(states)
	log.Printf("restored state saved at %s (%d targets)", st.SavedAt.Format("2006-01-02 15:04:05"), len(history))
}

// saveState writes the current history and alert state to disk.
func saveState(results *store.Store, alerter *alerts.Alerter) error {
	return persist.Save(statePath, persist.State{
		SavedAt: time.Now(),
		History: results.Snapshot(),
		Alerts:  alerter.Snapshot(),
	})
}

// runSaver saves the state every saveEvery until ctx is cancelled. The last
// save happens in main, after the checks have stopped.
func runSaver(ctx context.Context, results *store.Store, alerter *alerts.Alerter) {
	ticker := time.NewTicker(saveEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := saveState(results, alerter); err != nil {
				log.Printf("saving state: %v", err)
			}
		}
	}
}
