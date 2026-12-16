package alerts

import (
	"sync"
	"time"
)

type Kind int

const (
	Down Kind = iota
	Recovered
	Slow
	LatencyOK
)

type state struct {
	fails     int
	alertSent bool
	downSince time.Time

	slowCount int
	slowSent  bool
	slowSince time.Time
}

type Event struct {
	Kind      Kind
	Target    string
	Err       string
	DownSince time.Time
	At        time.Time

	Latency    time.Duration
	MaxLatency time.Duration
	SlowSince  time.Time
}

type Result struct {
	Up         bool
	Err        string
	Latency    time.Duration
	MaxLatency time.Duration // 0 = no latency alert for this target
	At         time.Time
}

type Alerter struct {
	mu        sync.Mutex // each target is checked in its own goroutine
	threshold int
	states    map[string]*state
}

func New(threshold int) *Alerter {
	return &Alerter{threshold: threshold, states: map[string]*state{}}
}

func (a *Alerter) Observe(name string, r Result) []Event {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.states[name]
	if s == nil {
		s = &state{}
		a.states[name] = s
	}
	if !r.Up {
		// Cat timp e picat, latenta nu conteaza: o luam de la zero cand revine.
		s.slowCount = 0
		if s.fails == 0 {
			s.downSince = r.At
		}
		s.fails++
		if s.fails >= a.threshold && !s.alertSent { // daca are mai multe failuri decat threshold si nu a fost trimis mesaj
			s.alertSent = true
			// DOWN e mai grav decat SLOW, asa ca alerta de latenta nu mai are sens.
			s.slowSent = false
			return []Event{{Kind: Down, Target: name, Err: r.Err, DownSince: s.downSince, At: r.At}}
		}
		return nil //inca nu trimitem mesaj
	}
	//up == true
	var events []Event
	wasAlerted := s.alertSent
	since := s.downSince
	s.fails, s.alertSent = 0, false
	if wasAlerted {
		events = append(events, Event{Kind: Recovered, Target: name, DownSince: since, At: r.At}) // trimit alerta ca deja e ok
	}
	if ev := a.observeLatency(name, s, r); ev != nil {
		events = append(events, *ev)
	}
	return events
}

func (a *Alerter) observeLatency(name string, s *state, r Result) *Event {
	if r.MaxLatency <= 0 {
		// The limit was removed (or never set): forget any slow state, no message.
		s.slowCount, s.slowSent = 0, false
		return nil
	}
	if r.Latency >= r.MaxLatency {
		if s.slowCount == 0 {
			s.slowSince = r.At
		}
		s.slowCount++
		if s.slowCount >= a.threshold && !s.slowSent {
			s.slowSent = true
			return &Event{Kind: Slow, Target: name, At: r.At, Latency: r.Latency,
				MaxLatency: r.MaxLatency, SlowSince: s.slowSince}
		}
		return nil
	}
	// latenta e ok
	wasSlow := s.slowSent
	since := s.slowSince
	s.slowCount, s.slowSent = 0, false
	if wasSlow {
		return &Event{Kind: LatencyOK, Target: name, At: r.At, Latency: r.Latency,
			MaxLatency: r.MaxLatency, SlowSince: since}
	}
	return nil
}

// Forget drops the state of a target that was deleted.
func (a *Alerter) Forget(name string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.states, name)
}

// TargetState is the saved form of one target's alert state.
type TargetState struct {
	Fails     int       `json:"fails"`
	AlertSent bool      `json:"alertSent"`
	DownSince time.Time `json:"downSince"`
	SlowCount int       `json:"slowCount"`
	SlowSent  bool      `json:"slowSent"`
	SlowSince time.Time `json:"slowSince"`
}

// Snapshot returns the alert state of every target, for saving to disk.
func (a *Alerter) Snapshot() map[string]TargetState {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make(map[string]TargetState, len(a.states))
	for name, s := range a.states {
		out[name] = TargetState{Fails: s.fails, AlertSent: s.alertSent, DownSince: s.downSince,
			SlowCount: s.slowCount, SlowSent: s.slowSent, SlowSince: s.slowSince}
	}
	return out
}

// Restore replaces the alert state with a saved one, so a target that was
// already DOWN before a restart does not get a second DOWN alert.
func (a *Alerter) Restore(states map[string]TargetState) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.states = make(map[string]*state, len(states))
	for name, t := range states {
		a.states[name] = &state{fails: t.Fails, alertSent: t.AlertSent, downSince: t.DownSince,
			slowCount: t.SlowCount, slowSent: t.SlowSent, slowSince: t.SlowSince}
	}
}
