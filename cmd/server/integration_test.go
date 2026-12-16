//go:build integration

// Integration tests: they run the real checks against the docker-compose
// services and use Toxiproxy to break them. Start the testbed first:
//
//	docker compose up -d
//	go test -tags integration ./cmd/server/   (or: scripts/test.sh integration)
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdan0570/status-dashboard/internal/alerts"
	"github.com/bogdan0570/status-dashboard/internal/configstore"
	"github.com/bogdan0570/status-dashboard/internal/schemas"
	"github.com/bogdan0570/status-dashboard/internal/store"
)

const (
	toxiAPI      = "http://localhost:8474"
	redisAddr    = "127.0.0.1:16379"
	nginxURL     = "http://127.0.0.1:18080/"
	postgresAddr = "postgres://postgres:test@127.0.0.1:15432/postgres?sslmode=disable"
)

// toxi calls the Toxiproxy API and fails the test on an error.
func toxi(t *testing.T, method, path, body string) {
	t.Helper()
	req, _ := http.NewRequest(method, toxiAPI+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Toxiproxy not reachable (run: docker compose up -d): %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		t.Fatalf("Toxiproxy %s %s: HTTP %d", method, path, resp.StatusCode)
	}
}

// healthy resets every proxy now and again when the test ends.
func healthy(t *testing.T) {
	t.Helper()
	toxi(t, "POST", "/reset", "")
	t.Cleanup(func() { toxi(t, "POST", "/reset", "") })
}

func check(typ, addr string, timeout time.Duration) Result {
	return makeCheck(context.Background(), schemas.Target{Name: typ, Type: typ, Adress: addr, Timeout: timeout})
}

func TestIntegrationAllServicesUp(t *testing.T) {
	healthy(t)
	for _, c := range []struct{ typ, addr string }{
		{"http", nginxURL}, {"redis", redisAddr}, {"postgres", postgresAddr},
	} {
		if r := check(c.typ, c.addr, 3*time.Second); r.Err != nil {
			t.Errorf("%s is down: %v", c.typ, r.Err)
		}
	}
}

func TestIntegrationProxyDown(t *testing.T) {
	healthy(t)
	for _, c := range []struct{ proxy, typ, addr string }{
		{"redis", "redis", redisAddr}, {"nginx", "http", nginxURL}, {"postgres", "postgres", postgresAddr},
	} {
		t.Run(c.proxy, func(t *testing.T) {
			toxi(t, "POST", "/proxies/"+c.proxy, `{"enabled":false}`)
			if r := check(c.typ, c.addr, 2*time.Second); r.Err == nil {
				t.Errorf("%s still up with its proxy disabled", c.proxy)
			}
			toxi(t, "POST", "/proxies/"+c.proxy, `{"enabled":true}`)
			if r := check(c.typ, c.addr, 3*time.Second); r.Err != nil {
				t.Errorf("%s not back up after enabling its proxy: %v", c.proxy, r.Err)
			}
		})
	}
}

func TestIntegrationLatencyIsMeasured(t *testing.T) {
	healthy(t)
	toxi(t, "POST", "/proxies/redis/toxics", `{"name":"lag","type":"latency","stream":"downstream","attributes":{"latency":300}}`)
	r := check("redis", redisAddr, 2*time.Second)
	if r.Err != nil {
		t.Fatalf("redis with 300ms lag: %v", r.Err)
	}
	if r.Latency < 300*time.Millisecond || r.Latency > time.Second {
		t.Errorf("latency = %v, want about 300ms", r.Latency)
	}
}

func TestIntegrationHangingServiceTimesOut(t *testing.T) {
	healthy(t)
	toxi(t, "POST", "/proxies/nginx/toxics", `{"name":"hang","type":"timeout","stream":"downstream","attributes":{"timeout":0}}`)
	start := time.Now()
	r := check("http", nginxURL, 500*time.Millisecond)
	if r.Err == nil {
		t.Fatal("hanging nginx reported up")
	}
	if took := time.Since(start); took > 1500*time.Millisecond {
		t.Errorf("check took %v; it must give up at the 500ms timeout", took)
	}
}

// TestIntegrationAlertPipeline runs the whole app path: scheduler -> checks ->
// alerter -> messager -> webhook, while Toxiproxy takes Redis down and back up.
func TestIntegrationAlertPipeline(t *testing.T) {
	healthy(t)

	messages := make(chan string, 10)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p Payload
		json.NewDecoder(r.Body).Decode(&p)
		messages <- p.Content
		w.WriteHeader(http.StatusNoContent)
	}))
	defer hook.Close()

	dir := t.TempDir()
	op, cp := filepath.Join(dir, "objects.yaml"), filepath.Join(dir, "config.yaml")
	os.WriteFile(op, []byte(fmt.Sprintf("targets:\n  - {name: Redis, type: redis, address: %q, timeout: 1s}\n", redisAddr)), 0o644)
	os.WriteFile(cp, []byte("interval: 200ms\n"), 0o644)
	cfg, err := configstore.Load(op, cp)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := NewMessager(hook.URL)
	go m.Run(ctx)
	go NewScheduler(cfg, store.New(), alerts.New(3), m).Run(ctx)

	expect := func(want string) {
		t.Helper()
		select {
		case msg := <-messages:
			if !strings.Contains(msg, want) {
				t.Fatalf("message %q, want one containing %q", msg, want)
			}
			t.Logf("webhook got: %s", strings.ReplaceAll(msg, "\n", " | "))
		case <-time.After(5 * time.Second):
			t.Fatalf("no %q message within 5s", want)
		}
	}

	time.Sleep(500 * time.Millisecond) // a few healthy checks first: no message expected
	select {
	case msg := <-messages:
		t.Fatalf("unexpected message while healthy: %q", msg)
	default:
	}

	toxi(t, "POST", "/proxies/redis", `{"enabled":false}`)
	expect("a picat")
	toxi(t, "POST", "/proxies/redis", `{"enabled":true}`)
	expect("si-a revenit")
}
