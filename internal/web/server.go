package web

import (
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/bogdan0570/status-dashboard/internal/configstore"
	"github.com/bogdan0570/status-dashboard/internal/schemas"
	"github.com/bogdan0570/status-dashboard/internal/store"
)

//go:embed static
var static embed.FS

type Server struct {
	cfg     *configstore.Store
	results *store.Store
}

func New(cfg *configstore.Store, results *store.Store) *Server {
	return &Server{cfg: cfg, results: results}
}

// Handler returns the routes. It only answers requests addressed to
// localhost, because the API can edit the config and shows connection strings.
func (s *Server) Handler() http.Handler {
	page, _ := fs.Sub(static, "static")

	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(page))
	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("GET /api/targets", s.listTargets)
	mux.HandleFunc("POST /api/targets", s.addTarget)
	mux.HandleFunc("PUT /api/targets/{name}", s.updateTarget)
	mux.HandleFunc("DELETE /api/targets/{name}", s.deleteTarget)
	mux.HandleFunc("GET /api/settings", s.getSettings)
	mux.HandleFunc("PUT /api/settings", s.putSettings)
	mux.HandleFunc("POST /api/run", s.runNow)
	return localOnly(mux)
}

// localOnly rejects requests whose Host is not a loopback name. This blocks
// DNS-rebinding attacks, where a web page on another site reaches a server on
// localhost through a hostname it controls.
func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "localhost" && host != "127.0.0.1" && host != "::1" {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// --- JSON shapes ---

type targetJSON struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Address string `json:"address"`
	Timeout string `json:"timeout"`
	// MaxLatency is optional: "" means no latency alert.
	MaxLatency string `json:"maxLatency,omitempty"`
}

type checkJSON struct {
	Up        bool    `json:"up"`
	Status    int     `json:"status,omitempty"`
	LatencyMs float64 `json:"latencyMs"`
	Error     string  `json:"error,omitempty"`
	Checked   string  `json:"checked"`
}

type statusTargetJSON struct {
	Name         string      `json:"name"`
	Type         string      `json:"type"`
	Address      string      `json:"address"` // password removed
	Timeout      string      `json:"timeout"`
	MaxLatency   string      `json:"maxLatency,omitempty"`
	MaxLatencyMs float64     `json:"maxLatencyMs,omitempty"` // same limit, for the chart
	State        string      `json:"state"`                  // up, slow, down or pending
	Last         *checkJSON  `json:"last,omitempty"`
	Uptime       *float64    `json:"uptime,omitempty"` // percent over History
	History      []checkJSON `json:"history"`
}

type statusJSON struct {
	Interval  string             `json:"interval"`
	LastRound string             `json:"lastRound,omitempty"`
	NextRound string             `json:"nextRound,omitempty"`
	Targets   []statusTargetJSON `json:"targets"`
}

func toTargetJSON(t schemas.Target) targetJSON {
	return targetJSON{Name: t.Name, Type: t.Type, Address: t.Adress, Timeout: t.Timeout.String(),
		MaxLatency: durationOrEmpty(t.MaxLatency)}
}

// durationOrEmpty formats an optional duration, where 0 means "not set".
func durationOrEmpty(d time.Duration) string {
	if d == 0 {
		return ""
	}
	return d.String()
}

func toCheckJSON(e store.Entry) checkJSON {
	return checkJSON{
		Up:        e.Up,
		Status:    e.Status,
		LatencyMs: float64(e.Latency.Microseconds()) / 1000,
		Error:     e.Err,
		Checked:   e.Checked.Format(time.RFC3339),
	}
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

// redact hides the password in URLs such as postgres://user:pass@host/db.
func redact(addr string) string {
	u, err := url.Parse(addr)
	if err != nil || u.User == nil {
		return addr
	}
	if _, ok := u.User.Password(); ok {
		return u.Redacted()
	}
	return addr
}

// --- handlers ---

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	last, next := s.results.Rounds()
	out := statusJSON{
		Interval:  s.cfg.Interval().String(),
		LastRound: formatTime(last),
		NextRound: formatTime(next),
		Targets:   []statusTargetJSON{},
	}
	for _, t := range s.cfg.Targets() {
		st := statusTargetJSON{
			Name:         t.Name,
			Type:         t.Type,
			Address:      redact(t.Adress),
			Timeout:      t.Timeout.String(),
			MaxLatency:   durationOrEmpty(t.MaxLatency),
			MaxLatencyMs: float64(t.MaxLatency.Microseconds()) / 1000,
			State:        "pending",
			History:      []checkJSON{},
		}
		hist := s.results.History(t.Name)
		if len(hist) > 0 {
			up := 0
			for _, e := range hist {
				st.History = append(st.History, toCheckJSON(e))
				if e.Up {
					up++
				}
			}
			lastCheck := st.History[len(st.History)-1]
			st.Last = &lastCheck
			pct := 100 * float64(up) / float64(len(hist))
			st.Uptime = &pct
			last := hist[len(hist)-1]
			switch {
			case !last.Up:
				st.State = "down"
			case t.MaxLatency > 0 && last.Latency >= t.MaxLatency:
				st.State = "slow"
			default:
				st.State = "up"
			}
		}
		out.Targets = append(out.Targets, st)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) listTargets(w http.ResponseWriter, r *http.Request) {
	out := []targetJSON{}
	for _, t := range s.cfg.Targets() {
		out = append(out, toTargetJSON(t))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) addTarget(w http.ResponseWriter, r *http.Request) {
	t, ok := readTarget(w, r)
	if !ok {
		return
	}
	if err := s.cfg.Add(t); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toTargetJSON(t))
}

func (s *Server) updateTarget(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	t, ok := readTarget(w, r)
	if !ok {
		return
	}
	if err := s.cfg.Update(name, t); err != nil {
		writeError(w, err)
		return
	}
	if t.Name != name {
		s.results.Rename(name, t.Name)
	}
	writeJSON(w, http.StatusOK, toTargetJSON(t))
}

func (s *Server) deleteTarget(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := s.cfg.Delete(name); err != nil {
		writeError(w, err)
		return
	}
	s.results.Delete(name)
	w.WriteHeader(http.StatusNoContent)
}

type settingsJSON struct {
	Interval string `json:"interval"`
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, settingsJSON{Interval: s.cfg.Interval().String()})
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	var in settingsJSON
	if !readJSON(w, r, &in) {
		return
	}
	d, err := time.ParseDuration(in.Interval)
	if err != nil {
		writeError(w, &configstore.ValidationError{Msg: `interval must be a duration like "30s" or "5m"`})
		return
	}
	if err := s.cfg.SetInterval(d); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, settingsJSON{Interval: d.String()})
}

func (s *Server) runNow(w http.ResponseWriter, r *http.Request) {
	if !requireJSON(w, r) {
		return
	}
	s.cfg.RunNow()
	w.WriteHeader(http.StatusAccepted)
}

// --- helpers ---

func readTarget(w http.ResponseWriter, r *http.Request) (schemas.Target, bool) {
	var in targetJSON
	if !readJSON(w, r, &in) {
		return schemas.Target{}, false
	}
	d, err := time.ParseDuration(in.Timeout)
	if err != nil {
		writeError(w, &configstore.ValidationError{Msg: `timeout must be a duration like "2s" or "500ms"`})
		return schemas.Target{}, false
	}
	var maxLatency time.Duration
	if in.MaxLatency != "" {
		maxLatency, err = time.ParseDuration(in.MaxLatency)
		if err != nil {
			writeError(w, &configstore.ValidationError{Msg: `maxLatency must be a duration like "200ms", or empty`})
			return schemas.Target{}, false
		}
	}
	return schemas.Target{Name: in.Name, Type: in.Type, Adress: in.Address, Timeout: d, MaxLatency: maxLatency}, true
}

// requireJSON insists on a JSON content type. Browsers won't send that
// cross-origin without a CORS preflight, which this server never approves,
// so other websites can't make changes through the visitor's browser.
func requireJSON(w http.ResponseWriter, r *http.Request) bool {
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mt != "application/json" {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "Content-Type must be application/json"})
		return false
	}
	return true
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if !requireJSON(w, r) {
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
		return false
	}
	return true
}

func writeError(w http.ResponseWriter, err error) {
	var ve *configstore.ValidationError
	switch {
	case errors.As(err, &ve):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": ve.Msg})
	case errors.Is(err, configstore.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	case errors.Is(err, configstore.ErrExists):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	default:
		log.Printf("api: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not save the config file"})
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
