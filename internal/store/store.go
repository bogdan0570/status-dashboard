// Package store keeps the recent check results for each target in memory.
package store

import (
	"sync"
	"time"
)

const HistorySize = 60

type Entry struct {
	Up      bool          `json:"up"`
	Status  int           `json:"status,omitempty"` // HTTP status code, 0 for non-HTTP checks
	Latency time.Duration `json:"latency"`          // nanoseconds in JSON
	Loss    float64       `json:"loss,omitempty"`   // ping only: percent of packets lost
	Err     string        `json:"err,omitempty"`
	Checked time.Time     `json:"checked"`
}

type Store struct {
	mu      sync.RWMutex
	history map[string][]Entry
	next    map[string]time.Time
}

func New() *Store {
	return &Store{history: make(map[string][]Entry), next: make(map[string]time.Time)}
}

func (s *Store) SetNext(name string, t time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next[name] = t
}

func (s *Store) Next(name string) time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.next[name]
}

func (s *Store) Record(name string, e Entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := append(s.history[name], e)
	if len(h) > HistorySize {
		h = h[len(h)-HistorySize:]
	}
	s.history[name] = h
}

func (s *Store) History(name string) []Entry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]Entry(nil), s.history[name]...)
}

func (s *Store) Rename(oldName, newName string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h, ok := s.history[oldName]; ok {
		delete(s.history, oldName)
		s.history[newName] = h
	}
	delete(s.next, oldName)
}

func (s *Store) Delete(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.history, name)
	delete(s.next, name)
}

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
	for n := range s.next {
		if !keep[n] {
			delete(s.next, n)
		}
	}
}

// Snapshot returns a copy of every target's history, for saving to disk.
func (s *Store) Snapshot() map[string][]Entry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string][]Entry, len(s.history))
	for name, h := range s.history {
		out[name] = append([]Entry(nil), h...)
	}
	return out
}

func (s *Store) Restore(history map[string][]Entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.history = make(map[string][]Entry, len(history))
	for name, h := range history {
		if len(h) > HistorySize {
			h = h[len(h)-HistorySize:]
		}
		s.history[name] = append([]Entry(nil), h...)
	}
}
