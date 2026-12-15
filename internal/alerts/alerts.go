package alerts

import "time"

// Kind says what happened to a target.
type Kind int

const (
	Down      Kind = iota // the target stopped answering
	Recovered             // the target answers again after a Down alert
	Slow                  // the latency reached the target's maxLatency
	LatencyOK             // the latency is under maxLatency again after a Slow alert
)

type state struct {
	fails     int
	alertSent bool
	downSince time.Time

	slowCount int  // slow checks in a row
	slowSent  bool // a Slow alert was sent and not yet followed by LatencyOK
	slowSince time.Time
}

type Event struct {
	Kind      Kind
	Target    string
	Err       string
	DownSince time.Time
	At        time.Time

	Latency    time.Duration // latency of the check that triggered the event
	MaxLatency time.Duration // the target's latency limit
	SlowSince  time.Time
}

// Result is one check result, as the Alerter needs it.
type Result struct {
	Up         bool
	Err        string
	Latency    time.Duration
	MaxLatency time.Duration // 0 = no latency alert for this target
	At         time.Time
}

type Alerter struct {
	threshold int
	states    map[string]*state
}

func New(threshold int) *Alerter {
	return &Alerter{threshold: threshold, states: map[string]*state{}}
}

// Observe takes one check result and returns the events that should be sent (usually none).
func (a *Alerter) Observe(name string, r Result) []Event {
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

// observeLatency handles the maxLatency alert for a check that succeeded.
// Like Down, Slow is only sent after `threshold` slow checks in a row, so a
// single slow response does not send a message. LatencyOK is sent on the
// first check under the limit.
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
