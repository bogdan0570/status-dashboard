// Package configstore holds the targets and settings in memory, lets them be
// changed while the program runs, and writes every change back to the YAML files.
package configstore

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bogdan0570/status-dashboard/internal/schemas"
	"github.com/jackc/pgx/v5"
	"go.yaml.in/yaml/v3"
)

// DefaultInterval is used when config.yaml has no interval.
const DefaultInterval = 20 * time.Second

var (
	ErrNotFound = errors.New("target not found")
	ErrExists   = errors.New("a target with that name already exists")
)

// ValidationError means the input was rejected; its message is safe to show to the user.
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return e.Msg }

func invalid(format string, a ...any) error {
	return &ValidationError{Msg: fmt.Sprintf(format, a...)}
}

// Types lists the supported target types.
var Types = []string{"http", "postgres", "redis", "ping"}

// Store is safe for concurrent use.
type Store struct {
	mu           sync.RWMutex
	targets      []schemas.Target
	settings     schemas.Settings
	targetsPath  string
	settingsPath string

	// wake is signalled when the check loop should run a round right away.
	wake chan struct{}
}

// Load reads the targets file and the settings file.
func Load(targetsPath, settingsPath string) (*Store, error) {
	var cfg schemas.Config
	if err := readYAML(targetsPath, &cfg); err != nil {
		return nil, err
	}
	var settings schemas.Settings
	if err := readYAML(settingsPath, &settings); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if settings.Interval <= 0 {
		settings.Interval = DefaultInterval
	}
	return &Store{
		targets:      cfg.Targets,
		settings:     settings,
		targetsPath:  targetsPath,
		settingsPath: settingsPath,
		wake:         make(chan struct{}, 1),
	}, nil
}

// Targets returns a copy of the current targets.
func (s *Store) Targets() []schemas.Target {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.targets)
}

// Interval returns how long the check loop waits between rounds.
func (s *Store) Interval() time.Duration {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings.Interval
}

// Wake returns a channel that receives when a check round should start now.
func (s *Store) Wake() <-chan struct{} { return s.wake }

// RunNow asks the check loop to start a round right away.
func (s *Store) RunNow() {
	select {
	case s.wake <- struct{}{}:
	default: // a wake-up is already pending
	}
}

// Add appends a new target.
func (s *Store) Add(t schemas.Target) error {
	t = normalize(t)
	if err := Validate(t); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.indexOf(t.Name) >= 0 {
		return ErrExists
	}
	if err := s.saveTargets(append(slices.Clone(s.targets), t)); err != nil {
		return err
	}
	s.RunNow()
	return nil
}

// Update replaces the target called name. t.Name may differ to rename it.
func (s *Store) Update(name string, t schemas.Target) error {
	t = normalize(t)
	if err := Validate(t); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexOf(name)
	if i < 0 {
		return ErrNotFound
	}
	if t.Name != name && s.indexOf(t.Name) >= 0 {
		return ErrExists
	}
	next := slices.Clone(s.targets)
	next[i] = t
	if err := s.saveTargets(next); err != nil {
		return err
	}
	s.RunNow()
	return nil
}

// Delete removes the target called name.
func (s *Store) Delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexOf(name)
	if i < 0 {
		return ErrNotFound
	}
	return s.saveTargets(slices.Delete(slices.Clone(s.targets), i, i+1))
}

// SetInterval changes the time between check rounds.
func (s *Store) SetInterval(d time.Duration) error {
	if d < time.Second || d > 24*time.Hour {
		return invalid("interval must be between 1s and 24h")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.settings
	next.Interval = d
	if err := writeYAML(s.settingsPath, next); err != nil {
		return err
	}
	s.settings = next
	s.RunNow() // restart the wait with the new interval
	return nil
}

// saveTargets writes targets to disk and only then makes them current,
// so a failed write leaves the running config unchanged. Caller holds s.mu.
func (s *Store) saveTargets(targets []schemas.Target) error {
	if err := writeYAML(s.targetsPath, schemas.Config{Targets: targets}); err != nil {
		return err
	}
	s.targets = targets
	return nil
}

func (s *Store) indexOf(name string) int {
	return slices.IndexFunc(s.targets, func(t schemas.Target) bool { return t.Name == name })
}

func normalize(t schemas.Target) schemas.Target {
	t.Name = strings.TrimSpace(t.Name)
	t.Type = strings.TrimSpace(strings.ToLower(t.Type))
	t.Adress = strings.TrimSpace(t.Adress)
	return t
}

// Validate checks a target before it is saved.
func Validate(t schemas.Target) error {
	if t.Name == "" {
		return invalid("name is required")
	}
	if len(t.Name) > 64 {
		return invalid("name must be at most 64 characters")
	}
	if t.Timeout <= 0 || t.Timeout > time.Minute {
		return invalid("timeout must be between 1ms and 1m")
	}
	if t.MaxLatency < 0 {
		return invalid("maxLatency cannot be negative")
	}
	if t.MaxLatency > 0 && t.MaxLatency >= t.Timeout {
		// A check that slow would already have timed out, so the alert could never fire.
		return invalid("maxLatency must be smaller than the timeout")
	}
	if t.Adress == "" {
		return invalid("address is required")
	}
	switch t.Type {
	case "http":
		u, err := url.Parse(t.Adress)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return invalid("http address must be a URL like http://host:port/path")
		}
	case "postgres":
		if _, err := pgx.ParseConfig(t.Adress); err != nil {
			return invalid("postgres address must be a connection string like postgres://user:pass@host:5432/db")
		}
	case "redis":
		if _, _, err := net.SplitHostPort(t.Adress); err != nil {
			return invalid("redis address must be host:port")
		}
	case "ping":
		if strings.ContainsAny(t.Adress, " /:") && net.ParseIP(t.Adress) == nil {
			return invalid("ping address must be a hostname or IP address")
		}
	default:
		return invalid("type must be one of %s", strings.Join(Types, ", "))
	}
	return nil
}

func readYAML(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return yaml.Unmarshal(data, v)
}

// writeYAML writes to a temporary file and renames it over path, so a crash
// mid-write never leaves a half-written config behind.
func writeYAML(path string, v any) error {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(v); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	data := buf.Bytes()
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-"+filepath.Base(path))
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())              // no-op after a successful rename
	if err := tmp.Chmod(0o644); err != nil { // CreateTemp makes it 0600
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
