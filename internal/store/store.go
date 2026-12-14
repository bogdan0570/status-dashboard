// Package store keeps the recent check results for each target in memory.
package store

import (
	"sync"
	"time"
)

// HistorySize is how many results are kept per target.
const HistorySize = 60

// Entry is one check result.
type Entry struct {
	Up          bool
	Status      int // HTTP status code, 0 for non-HTTP checks
	Latency     time.Duration
	Err         string
	Checked     time.Time
	MessageSent bool
}

// Store is safe for concurrent use.
type Store struct {
	mu        sync.RWMutex
	history   map[string][]Entry // oldest first
	lastRound time.Time
	nextRound time.Time
}

// SetRounds records when the last check round finished and when the next one is due.
func (s *Store) SetRounds(last, next time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastRound, s.nextRound = last, next
}

// Rounds returns the times set by SetRounds.
func (s *Store) Rounds() (last, next time.Time) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastRound, s.nextRound
}

func New() *Store {
	return &Store{history: make(map[string][]Entry)}
}

// Record appends a result for the named target, dropping the oldest past HistorySize.
func (s *Store) Record(name string, e Entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := append(s.history[name], e)
	if len(h) > HistorySize {
		h = h[len(h)-HistorySize:]
	}
	s.history[name] = h
}

// History returns a copy of the named target's results, oldest first.
func (s *Store) History(name string) []Entry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]Entry(nil), s.history[name]...)
}

// Rename moves a target's history to a new name.
func (s *Store) Rename(oldName, newName string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h, ok := s.history[oldName]; ok {
		delete(s.history, oldName)
		s.history[newName] = h
	}
}

// Delete forgets a target's history.
func (s *Store) Delete(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.history, name)
}

// Keep drops the history of every target not in names. It cleans up after a
// check round that finished for a target deleted while it was running.
func (s *Store) Keep(names []string) {
	keep := make(map[string]bool, len(names))
	for _, n := range names {
		keep[n] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for n := range s.history {
		if !keep[n] {
			delete(s.history, n)
		}
	}
}
