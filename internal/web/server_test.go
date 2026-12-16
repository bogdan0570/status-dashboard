package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdan0570/status-dashboard/internal/configstore"
	"github.com/bogdan0570/status-dashboard/internal/store"
)

const objects = `targets:
  - name: DB
    type: postgres
    address: postgres://admin:secret@127.0.0.1:5432/app
    timeout: 2s
  - name: Cache
    type: redis
    address: 127.0.0.1:6379
    timeout: 2s
    maxLatency: 100ms
`

type env struct {
	handler http.Handler
	cfg     *configstore.Store
	results *store.Store
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	op := filepath.Join(dir, "objects.yaml")
	if err := os.WriteFile(op, []byte(objects), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := configstore.Load(op, filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	results := store.New()
	return &env{handler: New(cfg, results).Handler(), cfg: cfg, results: results}
}

// do sends a request as the browser on localhost would.
func (e *env) do(method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "localhost:8080"
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func (e *env) status(t *testing.T) statusJSON {
	t.Helper()
	rec := e.do("GET", "/api/status", "")
	if rec.Code != 200 {
		t.Fatalf("status: HTTP %d", rec.Code)
	}
	var out statusJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRejectsOtherHosts(t *testing.T) {
	e := newEnv(t)
	for _, host := range []string{"evil.example", "192.168.1.10:8080"} {
		req := httptest.NewRequest("GET", "/api/status", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("Host %s: HTTP %d, want 403", host, rec.Code)
		}
	}
	for _, host := range []string{"localhost:8080", "127.0.0.1:8080", "[::1]:8080"} {
		req := httptest.NewRequest("GET", "/api/status", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Errorf("Host %s: HTTP %d, want 200", host, rec.Code)
		}
	}
}

func TestServesDashboard(t *testing.T) {
	rec := newEnv(t).do("GET", "/", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Status Dashboard") {
		t.Errorf("GET /: HTTP %d, page found: %v", rec.Code, strings.Contains(rec.Body.String(), "Status Dashboard"))
	}
}

func TestRequiresJSON(t *testing.T) {
	e := newEnv(t)
	req := httptest.NewRequest("POST", "/api/targets", strings.NewReader("name=x"))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded") // what a cross-site form sends
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("form post: HTTP %d, want 415", rec.Code)
	}
}

func TestAddTarget(t *testing.T) {
	e := newEnv(t)
	tests := []struct {
		name, body string
		code       int
		errHas     string
	}{
		{"valid", `{"name":"Web","type":"http","address":"http://h/","timeout":"1s","expectStatus":"2xx","expectText":"ok"}`, 201, ""},
		{"duplicate", `{"name":"Web","type":"http","address":"http://h/","timeout":"1s"}`, 409, "already exists"},
		{"bad timeout", `{"name":"X","type":"http","address":"http://h/","timeout":"soon"}`, 400, "timeout"},
		{"bad maxLatency", `{"name":"X","type":"http","address":"http://h/","timeout":"1s","maxLatency":"fast"}`, 400, "maxLatency"},
		{"unknown field", `{"name":"X","type":"http","address":"http://h/","timeout":"1s","color":"red"}`, 400, "invalid JSON"},
		{"validation", `{"name":"X","type":"redis","address":"nohost","timeout":"1s"}`, 400, "host:port"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := e.do("POST", "/api/targets", tt.body)
			if rec.Code != tt.code {
				t.Fatalf("HTTP %d, want %d (%s)", rec.Code, tt.code, rec.Body)
			}
			if tt.errHas != "" && !strings.Contains(rec.Body.String(), tt.errHas) {
				t.Errorf("body %s does not mention %q", rec.Body, tt.errHas)
			}
		})
	}
	if n := len(e.cfg.Targets()); n != 3 {
		t.Errorf("%d targets after the tests, want 3 (only the valid one added)", n)
	}
}

func TestStatusStatesAndRedaction(t *testing.T) {
	e := newEnv(t)
	now := time.Now()
	e.results.Record("DB", store.Entry{Up: false, Err: "refused", Checked: now})
	e.results.Record("Cache", store.Entry{Up: true, Latency: 150 * time.Millisecond, Checked: now}) // over the 100ms limit

	got := map[string]statusTargetJSON{}
	for _, t := range e.status(t).Targets {
		got[t.Name] = t
	}
	if got["DB"].State != "down" || got["Cache"].State != "slow" {
		t.Errorf("states: DB=%s Cache=%s, want down and slow", got["DB"].State, got["Cache"].State)
	}
	if strings.Contains(got["DB"].Address, "secret") {
		t.Errorf("status shows the password: %s", got["DB"].Address)
	}
	if got["Cache"].MaxLatencyMs != 100 {
		t.Errorf("maxLatencyMs = %v, want 100", got["Cache"].MaxLatencyMs)
	}

	// /api/targets (used by the edit form) keeps the full address.
	if body := e.do("GET", "/api/targets", "").Body.String(); !strings.Contains(body, "secret") {
		t.Error("/api/targets should return the full address for editing")
	}
}

func TestRenameKeepsHistoryAndDelete(t *testing.T) {
	e := newEnv(t)
	e.results.Record("Cache", store.Entry{Up: true, Checked: time.Now()})

	rec := e.do("PUT", "/api/targets/Cache", `{"name":"Redis","type":"redis","address":"127.0.0.1:6379","timeout":"2s"}`)
	if rec.Code != 200 {
		t.Fatalf("rename: HTTP %d (%s)", rec.Code, rec.Body)
	}
	if len(e.results.History("Redis")) != 1 {
		t.Error("history did not follow the rename")
	}

	if rec := e.do("DELETE", "/api/targets/Redis", ""); rec.Code != 204 {
		t.Errorf("delete: HTTP %d, want 204", rec.Code)
	}
	if rec := e.do("DELETE", "/api/targets/Redis", ""); rec.Code != 404 {
		t.Errorf("second delete: HTTP %d, want 404", rec.Code)
	}
	if len(e.results.History("Redis")) != 0 {
		t.Error("history left behind after delete")
	}
}

func TestSettings(t *testing.T) {
	e := newEnv(t)
	if rec := e.do("PUT", "/api/settings", `{"interval":"100ms"}`); rec.Code != 400 {
		t.Errorf("100ms interval: HTTP %d, want 400", rec.Code)
	}
	if rec := e.do("PUT", "/api/settings", `{"interval":"often"}`); rec.Code != 400 {
		t.Errorf("bad duration: HTTP %d, want 400", rec.Code)
	}
	if rec := e.do("PUT", "/api/settings", `{"interval":"45s"}`); rec.Code != 200 {
		t.Fatalf("45s interval: HTTP %d", rec.Code)
	}
	if got := e.status(t).Interval; got != "45s" {
		t.Errorf("interval = %s, want 45s", got)
	}
}
