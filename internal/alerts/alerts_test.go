package alerts

import (
	"reflect"
	"testing"
	"time"
)

// step is one check result fed to the Alerter in a test.
type step struct {
	up      bool
	latency time.Duration
}

var (
	ok   = step{up: true, latency: 10 * time.Millisecond}
	slow = step{up: true, latency: 500 * time.Millisecond}
	down = step{up: false}
)

// run feeds the steps to a new Alerter (threshold 3, maxLatency 100ms) and
// returns the kinds of all events, in order.
func run(t *testing.T, a *Alerter, maxLatency time.Duration, steps ...step) []Kind {
	t.Helper()
	var kinds []Kind
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, s := range steps {
		for _, ev := range a.Observe("svc", Result{Up: s.up, Err: errFor(s), Latency: s.latency, MaxLatency: maxLatency, At: at}) {
			kinds = append(kinds, ev.Kind)
		}
		at = at.Add(20 * time.Second)
	}
	return kinds
}

func errFor(s step) string {
	if s.up {
		return ""
	}
	return "connection refused"
}

func TestObserveSequences(t *testing.T) {
	const limit = 100 * time.Millisecond
	tests := []struct {
		name       string
		maxLatency time.Duration
		steps      []step
		want       []Kind
	}{
		{"always up", 0, []step{ok, ok, ok, ok}, nil},
		{"two failures stay under the threshold", 0, []step{down, down, ok}, nil},
		{"three failures send DOWN once", 0, []step{down, down, down, down, down}, []Kind{Down}},
		{"recovery after DOWN", 0, []step{down, down, down, ok}, []Kind{Down, Recovered}},
		{"no RECOVERED without a DOWN", 0, []step{down, ok}, nil},
		{"failures must be in a row", 0, []step{down, down, ok, down, down, ok}, nil},
		{"second outage alerts again", 0, []step{down, down, down, ok, down, down, down}, []Kind{Down, Recovered, Down}},
		{"slow ignored without a limit", 0, []step{slow, slow, slow, slow}, nil},
		{"three slow checks send Slow once", limit, []step{slow, slow, slow, slow}, []Kind{Slow}},
		{"latency OK after Slow", limit, []step{slow, slow, slow, ok}, []Kind{Slow, LatencyOK}},
		{"two slow checks stay quiet", limit, []step{slow, slow, ok}, nil},
		{"DOWN replaces Slow", limit, []step{slow, slow, slow, down, down, down, ok}, []Kind{Slow, Down, Recovered}},
		{"recovered but still slow", limit, []step{down, down, down, slow, slow, slow, ok}, []Kind{Down, Recovered, Slow, LatencyOK}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := run(t, New(3), tt.maxLatency, tt.steps...)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("events = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestEventDetails(t *testing.T) {
	a := New(2)
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	a.Observe("db", Result{Up: false, Err: "refused", At: t0})
	evs := a.Observe("db", Result{Up: false, Err: "timeout", At: t0.Add(time.Minute)})
	if len(evs) != 1 || evs[0].Kind != Down {
		t.Fatalf("want one Down event, got %+v", evs)
	}
	if evs[0].Target != "db" || evs[0].Err != "timeout" || !evs[0].DownSince.Equal(t0) {
		t.Errorf("Down event = %+v, want target db, err timeout, downSince = first failure", evs[0])
	}

	evs = a.Observe("db", Result{Up: true, At: t0.Add(5 * time.Minute)})
	if len(evs) != 1 || evs[0].Kind != Recovered || !evs[0].DownSince.Equal(t0) {
		t.Errorf("Recovered event = %+v, want downSince = first failure", evs)
	}
}

func TestTargetsAreIndependent(t *testing.T) {
	a := New(2)
	at := time.Now()
	a.Observe("a", Result{Up: false, At: at})
	a.Observe("b", Result{Up: false, At: at})
	if evs := a.Observe("b", Result{Up: true, At: at}); len(evs) != 0 {
		t.Fatalf("b had one failure, want no events, got %+v", evs)
	}
	if evs := a.Observe("a", Result{Up: false, At: at}); len(evs) != 1 || evs[0].Target != "a" {
		t.Errorf("a had two failures in a row, want Down for a, got %+v", evs)
	}
}

func TestRemovingLimitClearsSlowSilently(t *testing.T) {
	a := New(1)
	run(t, a, 100*time.Millisecond, slow) // Slow sent
	if got := run(t, a, 0, ok); got != nil {
		t.Errorf("removing the limit sent %v, want nothing", got)
	}
	if got := run(t, a, 100*time.Millisecond, slow); !reflect.DeepEqual(got, []Kind{Slow}) {
		t.Errorf("after limit came back, slow check sent %v, want [Slow]", got)
	}
}

func TestForget(t *testing.T) {
	a := New(1)
	run(t, a, 0, down) // Down sent
	a.Forget("svc")
	if got := run(t, a, 0, ok); got != nil {
		t.Errorf("after Forget, recovery sent %v, want nothing", got)
	}
}

func TestSnapshotRestore(t *testing.T) {
	a := New(3)
	run(t, a, 0, down, down, down) // Down sent

	b := New(3)
	b.Restore(a.Snapshot())
	// The restored Alerter knows the alert was sent: no second Down, and a recovery is reported.
	if got := run(t, b, 0, down); got != nil {
		t.Errorf("restored alerter sent %v for a target already alerted, want nothing", got)
	}
	if got := run(t, b, 0, ok); !reflect.DeepEqual(got, []Kind{Recovered}) {
		t.Errorf("restored alerter sent %v on recovery, want [Recovered]", got)
	}
}
