package configstore

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdan0570/status-dashboard/internal/schemas"
)

// newStore writes the given YAML files to a temp dir and loads them.
func newStore(t *testing.T, objects, config string) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	op := filepath.Join(dir, "objects.yaml")
	cp := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(op, []byte(objects), 0o644); err != nil {
		t.Fatal(err)
	}
	if config != "" {
		if err := os.WriteFile(cp, []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Load(op, cp)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return s, dir
}

const twoTargets = `targets:
  - name: Web
    type: http
    address: http://127.0.0.1:8080/
    timeout: 2s
  - name: Cache
    type: redis
    address: 127.0.0.1:6379
`

func TestLoadDefaults(t *testing.T) {
	s, _ := newStore(t, twoTargets, "") // no config.yaml
	if got := s.Interval(); got != DefaultInterval {
		t.Errorf("interval = %v, want default %v", got, DefaultInterval)
	}
	ts := s.Targets()
	if ts[0].Timeout != 2*time.Second {
		t.Errorf("Web timeout = %v, want 2s from the file", ts[0].Timeout)
	}
	if ts[1].Timeout != DefaultTimeout {
		t.Errorf("Cache has no timeout in the file: got %v, want default %v", ts[1].Timeout, DefaultTimeout)
	}
}

func TestLoadInterval(t *testing.T) {
	s, _ := newStore(t, twoTargets, "interval: 45s\n")
	if got := s.Interval(); got != 45*time.Second {
		t.Errorf("interval = %v, want 45s", got)
	}
}

func TestMatchStatus(t *testing.T) {
	tests := []struct {
		spec    string
		code    int
		want    bool
		wantErr bool
	}{
		{"", 200, true, false},
		{"", 302, true, false},
		{"", 404, false, false},
		{"", 500, false, false},
		{"200", 200, true, false},
		{"200", 201, false, false},
		{"200-299", 204, true, false},
		{"2xx", 299, true, false},
		{"2XX", 300, false, false},
		{"200, 404", 404, true, false},
		{"4xx,5xx", 503, true, false},
		{"abc", 200, false, true},
		{"200-", 200, false, true},
		{"99", 99, false, true},
		{"300-200", 250, false, true},
		{"6xx", 600, false, true},
	}
	for _, tt := range tests {
		got, err := MatchStatus(tt.spec, tt.code)
		if (err != nil) != tt.wantErr {
			t.Errorf("MatchStatus(%q, %d) error = %v, wantErr %v", tt.spec, tt.code, err, tt.wantErr)
			continue
		}
		if got != tt.want {
			t.Errorf("MatchStatus(%q, %d) = %v, want %v", tt.spec, tt.code, got, tt.want)
		}
	}
}

func TestValidate(t *testing.T) {
	valid := schemas.Target{Name: "x", Type: "http", Adress: "http://h/", Timeout: 2 * time.Second}
	tests := []struct {
		name   string
		change func(*schemas.Target)
		errHas string // "" = valid
	}{
		{"valid http", func(*schemas.Target) {}, ""},
		{"empty name", func(t *schemas.Target) { t.Name = "" }, "name"},
		{"zero timeout", func(t *schemas.Target) { t.Timeout = 0 }, "timeout"},
		{"huge timeout", func(t *schemas.Target) { t.Timeout = time.Hour }, "timeout"},
		{"bad type", func(t *schemas.Target) { t.Type = "ftp" }, "type"},
		{"http without scheme", func(t *schemas.Target) { t.Adress = "host:80" }, "URL"},
		{"redis without port", func(t *schemas.Target) { t.Type, t.Adress = "redis", "localhost" }, "host:port"},
		{"redis ok", func(t *schemas.Target) { t.Type, t.Adress = "redis", "localhost:6379" }, ""},
		{"postgres bad dsn", func(t *schemas.Target) { t.Type, t.Adress = "postgres", "not a dsn %%" }, "connection string"},
		{"ping ip", func(t *schemas.Target) { t.Type, t.Adress = "ping", "8.8.8.8" }, ""},
		{"ping url", func(t *schemas.Target) { t.Type, t.Adress = "ping", "http://x/" }, "hostname"},
		{"maxLatency over timeout", func(t *schemas.Target) { t.MaxLatency = 3 * time.Second }, "smaller than the timeout"},
		{"negative maxLatency", func(t *schemas.Target) { t.MaxLatency = -1 }, "negative"},
		{"bad expectStatus", func(t *schemas.Target) { t.ExpectStatus = "abc" }, "expectStatus"},
		{"expectText on redis", func(t *schemas.Target) {
			t.Type, t.Adress, t.ExpectText = "redis", "h:1", "x"
		}, "only apply to http"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target := valid
			tt.change(&target)
			err := Validate(target)
			if tt.errHas == "" {
				if err != nil {
					t.Errorf("want valid, got %v", err)
				}
				return
			}
			var ve *ValidationError
			if !errors.As(err, &ve) || !strings.Contains(ve.Msg, tt.errHas) {
				t.Errorf("want ValidationError containing %q, got %v", tt.errHas, err)
			}
		})
	}
}

func TestAddUpdateDeleteSaveToDisk(t *testing.T) {
	s, dir := newStore(t, twoTargets, "")
	web := schemas.Target{Name: "API", Type: "http", Adress: "http://h/", Timeout: time.Second, ExpectStatus: "2xx"}

	if err := s.Add(web); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := s.Add(web); !errors.Is(err, ErrExists) {
		t.Errorf("adding a duplicate: got %v, want ErrExists", err)
	}

	renamed := web
	renamed.Name = "API2"
	if err := s.Update("API", renamed); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if err := s.Update("API", renamed); !errors.Is(err, ErrNotFound) {
		t.Errorf("updating a missing target: got %v, want ErrNotFound", err)
	}
	if err := s.Update("API2", schemas.Target{Name: "Web", Type: "http", Adress: "http://h/", Timeout: time.Second}); !errors.Is(err, ErrExists) {
		t.Errorf("renaming onto an existing name: got %v, want ErrExists", err)
	}
	if err := s.Delete("Cache"); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	// Reload from disk: the file must hold exactly what the running store holds.
	again, err := Load(filepath.Join(dir, "objects.yaml"), filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tg := range again.Targets() {
		names = append(names, tg.Name)
	}
	if strings.Join(names, ",") != "Web,API2" {
		t.Errorf("targets on disk = %v, want [Web API2]", names)
	}
	if got := again.Targets()[1].ExpectStatus; got != "2xx" {
		t.Errorf("expectStatus on disk = %q, want 2xx", got)
	}
}

func TestSetIntervalSavesAndValidates(t *testing.T) {
	s, dir := newStore(t, twoTargets, "")
	if err := s.SetInterval(500 * time.Millisecond); err == nil {
		t.Error("interval under 1s was accepted")
	}
	if err := s.SetInterval(30 * time.Second); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if !strings.Contains(string(data), "interval: 30s") {
		t.Errorf("config.yaml = %q, want interval: 30s", data)
	}
}

func TestFailedSaveKeepsConfig(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write to read-only directories")
	}
	s, dir := newStore(t, twoTargets, "")
	if err := os.Chmod(dir, 0o555); err != nil { // the temp file can't be created
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })

	err := s.Add(schemas.Target{Name: "New", Type: "redis", Adress: "h:1", Timeout: time.Second})
	if err == nil {
		t.Fatal("Add succeeded although the file could not be written")
	}
	if n := len(s.Targets()); n != 2 {
		t.Errorf("after a failed save there are %d targets, want the original 2", n)
	}
}

func TestChangeSignals(t *testing.T) {
	s, _ := newStore(t, twoTargets, "")
	if err := s.Delete("Cache"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.Changed():
	default:
		t.Error("Delete did not signal Changed")
	}
	s.RunNow()
	select {
	case <-s.Wake():
	default:
		t.Error("RunNow did not signal Wake")
	}
	select {
	case <-s.Changed():
		t.Error("RunNow must not signal Changed")
	default:
	}
}
