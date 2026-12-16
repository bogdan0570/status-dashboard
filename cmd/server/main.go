package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/bogdan0570/status-dashboard/internal/alerts"
	"github.com/bogdan0570/status-dashboard/internal/configstore"
	"github.com/bogdan0570/status-dashboard/internal/schemas"
	"github.com/bogdan0570/status-dashboard/internal/store"
	"github.com/bogdan0570/status-dashboard/internal/web"
	"github.com/jackc/pgx/v5"
	probing "github.com/prometheus-community/pro-bing"
)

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

	var messager *Messager
	if url := os.Getenv("DISCORD_WEBHOOK_URL"); url != "" {
		messager = NewMessager(url)
		go messager.Run(ctx)
	} else {
		log.Printf("DISCORD_WEBHOOK_URL nu e setat, alertele pe Discord sunt oprite")
	}
	alerter := alerts.New(3)

	// Continue from the last save, then keep saving while running.
	loadState(cfg, results, alerter)
	go runSaver(ctx, results, alerter)

	NewScheduler(cfg, results, alerter, messager).Run(ctx)

	// The checks have stopped, so this save holds the final state.
	if err := saveState(results, alerter); err != nil {
		log.Printf("saving state on exit: %v", err)
	} else {
		log.Printf("state saved to %s", statePath)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.Shutdown(shutdownCtx)
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func makeCheck(ctx context.Context, t schemas.Target) Result {
	ctx, cancel := context.WithTimeout(ctx, t.Timeout)
	defer cancel()

	start := time.Now()
	r := Result{Target: t, Checked: start}

	switch t.Type {
	case "http":
		r.Status, r.Err = checkHTTP(ctx, t)
	case "redis":
		r.Err = checkRedis(ctx, t.Adress)
	case "postgres":
		r.Err = checkPostgres(ctx, t.Adress)
	case "ping":
		var rtt time.Duration
		rtt, r.Loss, r.Err = checkPing(ctx, t.Adress)
		r.Latency = rtt
		return r // ping latency is the round-trip time, not how long the check took
	default:
		r.Err = fmt.Errorf("unknown target type %q", t.Type)
	}

	r.Latency = time.Since(start)
	return r
}

// 1 Client comun
var httpClient = &http.Client{}

// maxBody caps how much of a response is read, so a huge page can't use up memory.
const maxBody = 1 << 20 // 1 MiB

// checkHTTP sends a GET and checks the status code against t.ExpectStatus
func checkHTTP(ctx context.Context, t schemas.Target) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.Adress, nil)
	if err != nil {
		return 0, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return resp.StatusCode, fmt.Errorf("reading response: %w", err)
	}

	ok, err := configstore.MatchStatus(t.ExpectStatus, resp.StatusCode)
	if err != nil {
		return resp.StatusCode, err
	}
	if !ok {
		expected := t.ExpectStatus
		if expected == "" {
			expected = configstore.DefaultExpectStatus
		}
		return resp.StatusCode, fmt.Errorf("unexpected status %s (expected %s)", resp.Status, expected)
	}
	if t.ExpectText != "" && !bytes.Contains(body, []byte(t.ExpectText)) {
		return resp.StatusCode, fmt.Errorf("response does not contain %q", t.ExpectText)
	}
	return resp.StatusCode, nil
}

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

func checkPostgres(ctx context.Context, dsn string) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background()) // ctx may already be expired here
	return conn.Ping(ctx)
}

// checkPing trimite 3 ICMP echo requests.DOWN -> no reply
func checkPing(ctx context.Context, host string) (time.Duration, float64, error) {
	p, err := probing.NewPinger(host)
	if err != nil {
		return 0, 100, err
	}
	p.Count = 3
	p.Interval = 200 * time.Millisecond
	// Dupa 1 sec nu mai astept packetul
	p.Timeout = time.Duration(p.Count-1)*p.Interval + time.Second
	p.SetPrivileged(false)
	if err := p.RunWithContext(ctx); err != nil && ctx.Err() == nil {
		return 0, 100, err
	}
	st := p.Statistics()
	if st.PacketsRecv == 0 {
		return 0, 100, fmt.Errorf("no response from %s (%d sent)", host, st.PacketsSent)
	}
	return st.AvgRtt, st.PacketLoss, nil
}

type Result struct {
	Target  schemas.Target
	Status  int
	Latency time.Duration
	Loss    float64 //procent pachete pierdute
	Err     error
	Checked time.Time
}
