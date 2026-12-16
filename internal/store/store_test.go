package store

import (
	"testing"
	"time"
)

func TestRecordKeepsLastHistorySize(t *testing.T) {
	s := New()
	for i := 0; i < HistorySize+15; i++ {
		s.Record("a", Entry{Status: i})
	}
	h := s.History("a")
	if len(h) != HistorySize {
		t.Fatalf("len = %d, want %d", len(h), HistorySize)
	}
	if h[0].Status != 15 || h[len(h)-1].Status != HistorySize+14 {
		t.Errorf("kept %d..%d, want the newest entries 15..%d", h[0].Status, h[len(h)-1].Status, HistorySize+14)
	}
}

func TestHistoryIsACopy(t *testing.T) {
	s := New()
	s.Record("a", Entry{Up: true})
	h := s.History("a")
	h[0].Up = false
	if !s.History("a")[0].Up {
		t.Error("changing the returned slice changed the store")
	}
}

func TestRenameDeleteKeep(t *testing.T) {
	s := New()
	s.Record("a", Entry{})
	s.Record("b", Entry{})
	s.Record("c", Entry{})
	s.SetNext("c", time.Now())

	s.Rename("a", "a2")
	if len(s.History("a")) != 0 || len(s.History("a2")) != 1 {
		t.Error("Rename did not move the history")
	}
	s.Delete("b")
	if len(s.History("b")) != 0 {
		t.Error("Delete left history behind")
	}
	s.Keep([]string{"a2"})
	if len(s.History("c")) != 0 || !s.Next("c").IsZero() {
		t.Error("Keep left data of a target not in the list")
	}
	if len(s.History("a2")) != 1 {
		t.Error("Keep removed a target that is in the list")
	}
}

func TestSnapshotRestore(t *testing.T) {
	s := New()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.Record("a", Entry{Up: true, Latency: 5 * time.Millisecond, Checked: at})

	snap := s.Snapshot()
	s.Record("a", Entry{}) // must not change the snapshot
	if len(snap["a"]) != 1 {
		t.Fatal("snapshot shares memory with the store")
	}

	r := New()
	long := make([]Entry, HistorySize+10)
	r.Restore(map[string][]Entry{"a": snap["a"], "long": long})
	if got := r.History("a"); len(got) != 1 || got[0].Latency != 5*time.Millisecond || !got[0].Checked.Equal(at) {
		t.Errorf("restored history = %+v", got)
	}
	if n := len(r.History("long")); n != HistorySize {
		t.Errorf("restored %d entries, want at most %d", n, HistorySize)
	}
}
