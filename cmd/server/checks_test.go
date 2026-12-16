package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bogdan0570/status-dashboard/internal/alerts"
	"github.com/bogdan0570/status-dashboard/internal/schemas"
)

func TestHTTPCheck(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "all good") })
	mux.HandleFunc("/missing", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	mux.HandleFunc("/error", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "boom", 500) })
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/ok", http.StatusFound) })
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	tests := []struct {
		name         string
		path         string
		expectStatus string
		expectText   string
		timeout      time.Duration
		wantUp       bool
		wantStatus   int
		errHas       string
	}{
		{"200 is up", "/ok", "", "", time.Second, true, 200, ""},
		{"404 is down by default", "/missing", "", "", time.Second, false, 404, "unexpected status 404"},
		{"404 up when expected", "/missing", "404", "", time.Second, true, 404, ""},
		{"500 is down", "/error", "", "", time.Second, false, 500, "unexpected status 500"},
		{"redirect is followed", "/redirect", "", "", time.Second, true, 200, ""},
		{"expected text present", "/ok", "", "good", time.Second, true, 200, ""},
		{"expected text missing", "/ok", "", "welcome", time.Second, false, 200, `does not contain "welcome"`},
		{"only 201 allowed", "/ok", "201", "", time.Second, false, 200, "expected 201"},
		{"timeout", "/slow", "", "", 150 * time.Millisecond, false, 0, "deadline exceeded"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := makeCheck(context.Background(), schemas.Target{
				Name: "web", Type: "http", Adress: srv.URL + tt.path, Timeout: tt.timeout,
				ExpectStatus: tt.expectStatus, ExpectText: tt.expectText,
			})
			if up := r.Err == nil; up != tt.wantUp {
				t.Fatalf("up = %v, want %v (err: %v)", up, tt.wantUp, r.Err)
			}
			if r.Status != tt.wantStatus {
				t.Errorf("status = %d, want %d", r.Status, tt.wantStatus)
			}
			if tt.errHas != "" && !strings.Contains(r.Err.Error(), tt.errHas) {
				t.Errorf("error %q does not contain %q", r.Err, tt.errHas)
			}
			if tt.timeout < time.Second && r.Latency > tt.timeout+500*time.Millisecond {
				t.Errorf("check took %v, it should stop at the %v timeout", r.Latency, tt.timeout)
			}
		})
	}
}

// fakeRedis accepts connections and answers each one with reply ("" = never answer).
func fakeRedis(t *testing.T, reply string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				buf := make([]byte, 64)
				conn.Read(buf) // the PING
				if reply == "" {
					time.Sleep(2 * time.Second) // hang, like Redis behind a stuck proxy
					return
				}
				io.WriteString(conn, reply)
			}()
		}
	}()
	return ln.Addr().String()
}

// closedPort returns an address where nothing listens.
func closedPort(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

func TestRedisCheck(t *testing.T) {
	tests := []struct {
		name   string
		addr   string
		errHas string // "" = up
	}{
		{"PONG is up", fakeRedis(t, "+PONG\r\n"), ""},
		{"auth required is down", fakeRedis(t, "-NOAUTH Authentication required.\r\n"), "unexpected reply"},
		{"silent server times out", fakeRedis(t, ""), "timeout"},
		{"nothing listening", closedPort(t), "refused"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := makeCheck(context.Background(), schemas.Target{Name: "r", Type: "redis", Adress: tt.addr, Timeout: 300 * time.Millisecond})
			if tt.errHas == "" {
				if r.Err != nil {
					t.Fatalf("want up, got %v", r.Err)
				}
				return
			}
			if r.Err == nil || !strings.Contains(r.Err.Error(), tt.errHas) {
				t.Errorf("error = %v, want it to contain %q", r.Err, tt.errHas)
			}
		})
	}
}

func TestPingLocalhost(t *testing.T) {
	r := makeCheck(context.Background(), schemas.Target{Name: "lo", Type: "ping", Adress: "127.0.0.1", Timeout: 3 * time.Second})
	if r.Err != nil {
		if strings.Contains(r.Err.Error(), "permitted") || strings.Contains(r.Err.Error(), "permission") {
			t.Skipf("unprivileged ping not allowed here: %v", r.Err)
		}
		t.Fatalf("ping 127.0.0.1: %v", r.Err)
	}
	if r.Loss != 0 {
		t.Errorf("loss = %v%%, want 0 on localhost", r.Loss)
	}
	// Latency is the round-trip time, not the ~400ms the 3 packets take to send.
	if r.Latency <= 0 || r.Latency > 50*time.Millisecond {
		t.Errorf("rtt = %v, want a small positive round-trip time", r.Latency)
	}
}

func TestUnknownType(t *testing.T) {
	r := makeCheck(context.Background(), schemas.Target{Name: "x", Type: "ftp", Timeout: time.Second})
	if r.Err == nil || !strings.Contains(r.Err.Error(), "unknown target type") {
		t.Errorf("err = %v, want unknown target type", r.Err)
	}
}

func TestMessagerSendsDiscordPayload(t *testing.T) {
	got := make(chan string, 1)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p Payload
		json.NewDecoder(r.Body).Decode(&p)
		got <- p.Content
		w.WriteHeader(http.StatusNoContent)
	}))
	defer hook.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := NewMessager(hook.URL)
	go m.Run(ctx)
	m.Notify(alerts.Event{Kind: alerts.Down, Target: "Redis", Err: "connection refused", DownSince: time.Now(), At: time.Now()})

	select {
	case msg := <-got:
		if !strings.Contains(msg, "Redis") || !strings.Contains(msg, "connection refused") {
			t.Errorf("message = %q, want target and error", msg)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no message reached the webhook")
	}
}

func TestMessagerReportsHTTPErrors(t *testing.T) {
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer hook.Close()
	err := NewMessager(hook.URL).send(context.Background(), alerts.Event{Kind: alerts.Recovered, Target: "x"})
	if err == nil || !strings.Contains(err.Error(), "429") {
		t.Errorf("err = %v, want it to report the 429", err)
	}
}
