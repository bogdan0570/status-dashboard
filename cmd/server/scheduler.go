package main

import (
	"context"
	"fmt"
	"time"

	"github.com/bogdan0570/status-dashboard/internal/alerts"
	"github.com/bogdan0570/status-dashboard/internal/configstore"
	"github.com/bogdan0570/status-dashboard/internal/schemas"
	"github.com/bogdan0570/status-dashboard/internal/store"
)

// Scheduler runs one goroutine per target. Each target is checked on its own
// timer, so a slow or hanging target never delays the others.
type Scheduler struct {
	cfg      *configstore.Store
	results  *store.Store
	alerter  *alerts.Alerter
	messager *Messager // nil when Discord alerts are off

	workers map[string]*worker // by target name; only used by Run's goroutine
}

// worker is the goroutine that checks one target.
type worker struct {
	target     schemas.Target
	cancel     context.CancelFunc
	done       chan struct{} // closed when the goroutine has exited
	runNow     chan struct{} // check right away
	reschedule chan struct{} // the interval changed: recompute the wait
}

func NewScheduler(cfg *configstore.Store, results *store.Store, alerter *alerts.Alerter, messager *Messager) *Scheduler {
	return &Scheduler{cfg: cfg, results: results, alerter: alerter, messager: messager,
		workers: map[string]*worker{}}
}

// Run starts a worker for every target and keeps the workers in step with
// the config until ctx is cancelled.
func (s *Scheduler) Run(ctx context.Context) {
	s.sync(ctx)
	for {
		select {
		case <-ctx.Done():
			for _, w := range s.workers {
				w.stop()
			}
			return
		case <-s.cfg.Changed():
			s.sync(ctx)
		case <-s.cfg.Wake(): // "Run now" in the dashboard
			for _, w := range s.workers {
				poke(w.runNow)
			}
		}
	}
}

// sync starts workers for new targets, stops workers of deleted targets and
// restarts workers whose target was edited.
func (s *Scheduler) sync(ctx context.Context) {
	targets := s.cfg.Targets()
	want := make(map[string]schemas.Target, len(targets))
	names := make([]string, 0, len(targets))
	for _, t := range targets {
		want[t.Name] = t
		names = append(names, t.Name)
	}

	for name, w := range s.workers {
		t, ok := want[name]
		switch {
		case !ok: // deleted or renamed
			w.stop()
			delete(s.workers, name)
			s.alerter.Forget(name)
		case t != w.target: // edited: restart so it is checked with the new settings
			w.stop()
			delete(s.workers, name)
		default: // unchanged, but the interval may have changed
			poke(w.reschedule)
		}
	}
	for _, t := range targets {
		if _, ok := s.workers[t.Name]; !ok {
			s.workers[t.Name] = s.start(ctx, t)
		}
	}
	s.results.Keep(names)
}

func (s *Scheduler) start(parent context.Context, t schemas.Target) *worker {
	ctx, cancel := context.WithCancel(parent)
	w := &worker{
		target:     t,
		cancel:     cancel,
		done:       make(chan struct{}),
		runNow:     make(chan struct{}, 1),
		reschedule: make(chan struct{}, 1),
	}
	go s.loop(ctx, w)
	return w
}

// stop cancels the worker (and its check in progress) and waits for it to exit.
func (w *worker) stop() {
	w.cancel()
	<-w.done
}

// loop checks the target, waits for the interval, and repeats.
func (s *Scheduler) loop(ctx context.Context, w *worker) {
	defer close(w.done)
	for {
		started := time.Now()
		s.check(ctx, w.target)

	wait:
		for {
			// The interval counts from the start of the check, so checks keep
			// a steady rhythm; read it each time in case it was changed.
			next := started.Add(s.cfg.Interval())
			s.results.SetNext(w.target.Name, next)
			timer := time.NewTimer(time.Until(next))
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-w.reschedule:
				timer.Stop() // recompute next with the new interval
			case <-w.runNow:
				timer.Stop()
				break wait
			case <-timer.C:
				break wait
			}
		}
	}
}

// check runs one check and records the result and any alerts.
func (s *Scheduler) check(ctx context.Context, t schemas.Target) {
	r := makeCheck(ctx, t)
	if ctx.Err() != nil {
		// The worker was stopped mid-check (target edited or deleted, or
		// shutdown): the result is meaningless, so drop it.
		return
	}

	events := s.alerter.Observe(t.Name, alerts.Result{
		Up:         r.Err == nil,
		Err:        errString(r.Err),
		Latency:    r.Latency,
		MaxLatency: t.MaxLatency,
		At:         r.Checked,
	})
	if s.messager != nil {
		for _, ev := range events {
			s.messager.Notify(ev)
		}
	}

	switch {
	case r.Err != nil:
		fmt.Printf("%s %-10s DOWN  %v\n", r.Checked.Format("15:04:05"), t.Name, r.Err)
	case r.Status != 0: // only HTTP checks have a status code
		fmt.Printf("%s %-10s UP    %d  %v\n", r.Checked.Format("15:04:05"), t.Name, r.Status, r.Latency)
	case t.Type == "ping":
		fmt.Printf("%s %-10s UP    rtt %v  loss %.0f%%\n", r.Checked.Format("15:04:05"), t.Name, r.Latency, r.Loss)
	default:
		fmt.Printf("%s %-10s UP    %v\n", r.Checked.Format("15:04:05"), t.Name, r.Latency)
	}

	s.results.Record(t.Name, store.Entry{
		Up:      r.Err == nil,
		Status:  r.Status,
		Latency: r.Latency,
		Loss:    r.Loss,
		Err:     errString(r.Err),
		Checked: r.Checked,
	})
}

// poke sends on a 1-buffered channel without blocking; one pending signal is enough.
func poke(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}
