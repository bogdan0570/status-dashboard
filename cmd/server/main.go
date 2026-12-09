package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/bogdan0570/status-dashboard/internal/configstore"
	"github.com/bogdan0570/status-dashboard/internal/schemas"
	"github.com/bogdan0570/status-dashboard/internal/store"
	"github.com/bogdan0570/status-dashboard/internal/web"
	"github.com/jackc/pgx/v5"
	probing "github.com/prometheus-community/pro-bing"
)

// The dashboard only listens on loopback: its API can edit the config.
const listenAddr = "127.0.0.1:8080"

func main() {
	cfg, err := configstore.Load("internal/config/objects.yaml", "internal/config/config.yaml")
	if err != nil {
		log.Fatal(err)
	}
	results := store.New()

	// SIGTERM is what `docker stop` and systemd send.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{
		Addr:              listenAddr,
		Handler:           web.New(cfg, results).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		log.Printf("dashboard on http://localhost:8080")
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()

	runChecks(ctx, cfg, results)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.Shutdown(shutdownCtx)
}

// runChecks checks every target, waits for the configured interval, and
// repeats until ctx is cancelled. A wake-up from the dashboard (run now, a
// changed target or interval) starts the next round right away.
func runChecks(ctx context.Context, cfg *configstore.Store, results *store.Store) {
	for {
		targets := cfg.Targets()
		for _, r := range checkAll(ctx, targets) {
			results.Record(r.Target.Name, store.Entry{
				Up:      r.Err == nil,
				Status:  r.Status,
				Latency: r.Latency,
				Err:     errString(r.Err),
				Checked: r.Checked,
			})
			switch {
			case r.Err != nil:
				fmt.Printf("%-10s DOWN  %v\n", r.Target.Name, r.Err)
			case r.Status != 0: // only HTTP checks have a status code
				fmt.Printf("%-10s UP    %d  %v\n", r.Target.Name, r.Status, r.Latency)
			default:
				fmt.Printf("%-10s UP    %v\n", r.Target.Name, r.Latency)
			}
		}
		fmt.Println()

		// A target deleted or renamed during the round must not come back.
		names := make([]string, 0, len(targets))
		for _, t := range cfg.Targets() {
			names = append(names, t.Name)
		}
		results.Keep(names)

		interval := cfg.Interval()
		now := time.Now()
		results.SetRounds(now, now.Add(interval))

		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done(): // Ctrl+C
			timer.Stop()
			return
		case <-cfg.Wake():
			timer.Stop()
		case <-timer.C:
		}
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// makeCheck runs the right check for the target's type and times it.
func makeCheck(ctx context.Context, t schemas.Target) Result {
	ctx, cancel := context.WithTimeout(ctx, t.Timeout)
	defer cancel()

	start := time.Now()
	r := Result{Target: t, Checked: start}

	switch t.Type {
	case "http":
		r.Status, r.Err = checkHTTP(ctx, t.Adress)
	case "redis":
		r.Err = checkRedis(ctx, t.Adress)
	case "postgres":
		r.Err = checkPostgres(ctx, t.Adress)
	case "ping":
		r.Err = checkPing(ctx, t.Adress)
	default:
		r.Err = fmt.Errorf("unknown target type %q", t.Type)
	}

	r.Latency = time.Since(start)
	return r
}

// One shared client: safe for concurrent use and reuses connections.
// The timeout comes from ctx, so no Client.Timeout is needed.
var httpClient = &http.Client{}

// checkHTTP sends a GET and returns the status code.
func checkHTTP(ctx context.Context, url string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body) // drain so the connection can be reused
	if resp.StatusCode >= 500 {
		return resp.StatusCode, fmt.Errorf("server error: %s", resp.Status)
	}
	return resp.StatusCode, nil
}

// checkRedis sends PING over raw TCP and expects "+PONG".
// Just opening a TCP connection is not enough: behind toxiproxy the
// port is always open, even when Redis itself is stopped.
func checkRedis(ctx context.Context, addr string) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	defer conn.Close()

	// DialContext only covers connecting; reads/writes need their own deadline.
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}

	if _, err := conn.Write([]byte("PING\r\n")); err != nil {
		return err
	}
	reply := make([]byte, len("+PONG\r\n"))
	if _, err := io.ReadFull(conn, reply); err != nil {
		return err
	}
	if string(reply) != "+PONG\r\n" {
		return fmt.Errorf("unexpected reply %q", reply)
	}
	return nil
}

// checkPostgres connects (which includes logging in) and pings the server.
func checkPostgres(ctx context.Context, dsn string) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background()) // ctx may already be expired here
	return conn.Ping(ctx)
}

func checkPing(ctx context.Context, host string) error {
	p, err := probing.NewPinger(host)
	if err != nil {
		return err
	}
	p.Count = 3
	p.Interval = 200 * time.Millisecond
	p.SetPrivileged(false)
	if err := p.RunWithContext(ctx); err != nil {
		return err
	}
	s := p.Statistics()
	if s.PacketsRecv == 0 {
		return fmt.Errorf("no response from %s (%d sent)", host, s.PacketsSent)
	}
	return nil
}

func checkAll(ctx context.Context, targets []schemas.Target) []Result {
	results := make([]Result, len(targets))
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Go(func() {
			results[i] = makeCheck(ctx, t)
		})
	}
	wg.Wait()
	return results
}

type Result struct {
	Target  schemas.Target
	Status  int
	Latency time.Duration
	Err     error
	Checked time.Time
}
