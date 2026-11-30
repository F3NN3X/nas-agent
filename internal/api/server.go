// Package api serves the collector's snapshot over HTTP, read-only, with the Unraid Management Agent's /api/v1 routes
// and shapes and nas-agent's own under /api/v1/nas.
package api

import (
	"crypto/subtle"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/F3NN3X/nas-agent/internal/collect"
)

// Source gives the latest snapshot.
type Source interface {
	Snapshot() *collect.Snapshot
}

// Server is the HTTP API.
type Server struct {
	src     Source
	token   string
	log     *slog.Logger
	version string
	started time.Time
	mux     *http.ServeMux
}

// Route is one documented route.
type Route struct {
	Path        string `json:"path"`
	Description string `json:"description"`
}

// Routes lists every route, for GET /api/v1/nas and the README.
var Routes = []Route{
	{"/api/v1/health", "Liveness; never needs the token"},
	{"/api/v1/system", "Host, OS version, model, uptime, CPU, memory, temperatures and fans (Unraid shape)"},
	{"/api/v1/array", "Data storage as one array: state, capacity, parity or redundancy, sync progress, pools (Unraid shape)"},
	{"/api/v1/disks", "Every disk: role, md status, SMART, temperature, spin state, I/O counters and rates (Unraid shape)"},
	{"/api/v1/disks/{id}", "One disk, by device (sata1, sda), name (disk1, cache) or id (model_serial)"},
	{"/api/v1/network", "Every interface: address, link, counters and rates (Unraid shape)"},
	{"/api/v1/docker", "Every container with CPU, memory, network and ports (Unraid shape)"},
	{"/api/v1/docker/{id}", "One container, by id or name"},
	{"/api/v1/nas", "This list, the agent's version and each data source's status"},
	{"/api/v1/nas/platform", "Which NAS this is and which files said so"},
	{"/api/v1/nas/raid", "Every md array: level, members, state, degraded, resync/rebuild progress, role and pool"},
	{"/api/v1/nas/pools", "Storage pools (SHR, TRAID, plain md): level, arrays, disks, state, capacity"},
	{"/api/v1/nas/volumes", "Mounted filesystems with size, used and free"},
	{"/api/v1/nas/smart", "smartctl's reading of each disk: health, attributes, temperature, NVMe health log"},
	{"/api/v1/nas/smart/{id}", "One disk's SMART reading"},
	{"/api/v1/nas/diskio", "Per-device I/O: bytes, operations, rates and utilisation (disks, md, dm)"},
	{"/api/v1/nas/cpu", "CPU model, per-core usage, load average and temperature"},
	{"/api/v1/nas/memory", "RAM and swap"},
	{"/api/v1/nas/network", "Physical interfaces only"},
	{"/api/v1/nas/sensors", "hwmon and thermal-zone temperatures, fans and voltages"},
}

// New builds the server. An empty token leaves every route open.
func New(src Source, token, version string, log *slog.Logger) *Server {
	s := &Server{src: src, token: token, log: log, version: version, started: time.Now(), mux: http.NewServeMux()}
	h := s.mux.HandleFunc
	h("/api/v1/health", s.health)
	h("/api/v1/system", s.snap(func(n *collect.Snapshot, _ string) (any, bool) { return n.System, true }))
	h("/api/v1/array", s.snap(func(n *collect.Snapshot, _ string) (any, bool) { return n.Array, true }))
	h("/api/v1/disks", s.snap(func(n *collect.Snapshot, _ string) (any, bool) { return n.Disks, true }))
	h("/api/v1/disks/", s.snap(func(n *collect.Snapshot, id string) (any, bool) { return findDisk(n.Disks, id) }))
	h("/api/v1/network", s.snap(func(n *collect.Snapshot, _ string) (any, bool) { return n.Network, true }))
	h("/api/v1/docker", s.snap(func(n *collect.Snapshot, _ string) (any, bool) { return n.Docker, true }))
	h("/api/v1/docker/", s.snap(func(n *collect.Snapshot, id string) (any, bool) { return findContainer(n.Docker, id) }))
	h("/api/v1/nas", s.index)
	h("/api/v1/nas/platform", s.snap(func(n *collect.Snapshot, _ string) (any, bool) { return n.Platform, true }))
	h("/api/v1/nas/raid", s.snap(func(n *collect.Snapshot, _ string) (any, bool) { return n.RAID, true }))
	h("/api/v1/nas/pools", s.snap(func(n *collect.Snapshot, _ string) (any, bool) { return n.Array.Pools, true }))
	h("/api/v1/nas/volumes", s.snap(func(n *collect.Snapshot, _ string) (any, bool) { return n.Volumes, true }))
	h("/api/v1/nas/smart", s.snap(func(n *collect.Snapshot, _ string) (any, bool) { return n.SMART, true }))
	h("/api/v1/nas/smart/", s.snap(func(n *collect.Snapshot, id string) (any, bool) { return findSmart(n, id) }))
	h("/api/v1/nas/diskio", s.snap(func(n *collect.Snapshot, _ string) (any, bool) { return n.DiskIO, true }))
	h("/api/v1/nas/cpu", s.snap(func(n *collect.Snapshot, _ string) (any, bool) { return n.CPU, true }))
	h("/api/v1/nas/memory", s.snap(func(n *collect.Snapshot, _ string) (any, bool) { return n.Memory, true }))
	h("/api/v1/nas/network", s.snap(func(n *collect.Snapshot, _ string) (any, bool) {
		out := []collect.NetworkInfo{}
		for _, ni := range n.Network {
			if ni.Physical {
				out = append(out, ni)
			}
		}
		return out, true
	}))
	h("/api/v1/nas/sensors", s.snap(func(n *collect.Snapshot, _ string) (any, bool) { return n.Sensors, true }))
	h("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/api/v1/nas", http.StatusFound)
			return
		}
		writeError(w, http.StatusNotFound, "NOT_FOUND", "No such route: "+r.URL.Path)
	})
	return s
}

// ServeHTTP applies the read-only rule, the token and logging, then routes.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &recorder{ResponseWriter: w, status: 200}
	defer func() {
		lvl := slog.LevelDebug
		if rec.status >= 400 {
			lvl = slog.LevelInfo
		}
		s.log.Log(r.Context(), lvl, "request", "method", r.Method, "path", r.URL.Path, "status", rec.status, "duration_ms", time.Since(start).Milliseconds(), "remote", r.RemoteAddr)
	}()
	rec.Header().Set("X-Content-Type-Options", "nosniff")
	rec.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodOptions {
		rec.Header().Set("Allow", "GET, HEAD, OPTIONS")
		rec.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		rec.Header().Set("Allow", "GET, HEAD, OPTIONS")
		writeError(rec, http.StatusMethodNotAllowed, "READ_ONLY", "nas-agent is read-only: only GET and HEAD are served")
		return
	}
	path := strings.TrimSuffix(r.URL.Path, "/")
	if path == "" {
		path = "/"
	}
	if s.token != "" && path != "/api/v1/health" && !s.authorized(r) {
		rec.Header().Set("WWW-Authenticate", `Bearer realm="nas-agent"`)
		writeError(rec, http.StatusUnauthorized, "UNAUTHORIZED", "Send Authorization: Bearer <API_TOKEN>")
		return
	}
	if path != r.URL.Path && !strings.HasPrefix(path, "/api/v1/disks/") && !strings.HasPrefix(path, "/api/v1/docker/") && !strings.HasPrefix(path, "/api/v1/nas/smart/") {
		r.URL.Path = path // /api/v1/system/ answers like /api/v1/system
	}
	s.mux.ServeHTTP(rec, r)
}

func (s *Server) authorized(r *http.Request) bool {
	const prefix = "bearer "
	h := r.Header.Get("Authorization")
	if len(h) <= len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return false
	}
	got := strings.TrimSpace(h[len(prefix):])
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	n := s.src.Snapshot()
	out := map[string]any{"name": "nas-agent", "version": s.version, "read_only": true, "auth_required": s.token != "", "routes": Routes,
		"uptime_seconds": int64(time.Since(s.started).Seconds())}
	if n != nil {
		out["collected_at"] = n.At
		out["sources"] = n.Sources
		out["platform"] = n.Platform.Platform
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) snap(f func(*collect.Snapshot, string) (any, bool)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		n := s.src.Snapshot()
		if n == nil {
			writeError(w, http.StatusServiceUnavailable, "NOT_READY", "The first collection is still running")
			return
		}
		id := ""
		if i := strings.LastIndex(strings.TrimSuffix(r.URL.Path, "/"), "/"); i >= 0 {
			id = strings.TrimSuffix(r.URL.Path, "/")[i+1:]
		}
		v, ok := f(n, id)
		if !ok {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "Not found: "+id)
			return
		}
		writeJSON(w, http.StatusOK, v)
	}
}

func findDisk(disks []collect.DiskInfo, id string) (any, bool) {
	for _, d := range disks {
		if id != "" && (d.Device == id || d.Name == id || d.ID == id) {
			return d, true
		}
	}
	return nil, false
}

func findContainer(cs []collect.Container, id string) (any, bool) {
	for _, c := range cs {
		if id != "" && (c.Name == id || c.ID == id || strings.HasPrefix(c.ID, id) && len(id) >= 4) {
			return c, true
		}
	}
	return nil, false
}

func findSmart(n *collect.Snapshot, id string) (any, bool) {
	dev := id
	for _, d := range n.Disks {
		if d.Name == id || d.ID == id {
			dev = d.Device
		}
	}
	for _, s := range n.SMART {
		if strings.TrimPrefix(s.Device, "/dev/") == dev || strings.HasSuffix(s.Device, "/"+dev) {
			return s, true
		}
	}
	return nil, false
}

type errorBody struct {
	Success   bool      `json:"success"`
	ErrorCode string    `json:"error_code"`
	Message   string    `json:"message"`
	Timestamp time.Time `json:"timestamp"`
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, errorBody{Success: false, ErrorCode: code, Message: msg, Timestamp: time.Now().UTC()})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}
