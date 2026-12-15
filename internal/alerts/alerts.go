package alerts

import "time"

type state struct {
	fails     int
	alertSent bool
	downSince time.Time
}

type Event struct {
	Target    string
	Down      bool
	Err       string
	DownSince time.Time
	At        time.Time
}

type Alerter struct {
	threshold int
	states    map[string]*state
}

func New(threshold int) *Alerter {
	return &Alerter{threshold: threshold, states: map[string]*state{}}
}

func (a *Alerter) Observe(name string, up bool, errMsg string, at time.Time) *Event {
	s := a.states[name]
	if s == nil {
		s = &state{}
		a.states[name] = s
	}
	if !up {
		if s.fails == 0 {
			s.downSince = at
		}
		s.fails++
		if s.fails >= a.threshold && !s.alertSent { // daca are mai multe failuri decat threshold si nu a fost trimis mesaj
			s.alertSent = true
			return &Event{Target: name, Down: true, Err: errMsg, DownSince: s.downSince, At: at}
		}
		return nil //inca nu trimitem mesaj
	}
	//up == true
	wasAlerted := s.alertSent
	since := s.downSince
	s.fails, s.alertSent = 0, false
	if wasAlerted {
		return &Event{Target: name, Down: false, DownSince: since, At: at} // trimit alerta ca deja e ok
	}
	return nil
}
