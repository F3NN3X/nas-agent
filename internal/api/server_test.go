package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/F3NN3X/nas-agent/internal/collect"
)

type fixed struct{ s *collect.Snapshot }

func (f fixed) Snapshot() *collect.Snapshot { return f.s }

func snapshot() *collect.Snapshot {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	return &collect.Snapshot{
		At:     now,
		System: collect.SystemInfo{Hostname: "nas", Version: "7.2.1-69057", Timestamp: now},
		Array:  collect.ArrayStatus{State: "STARTED", Pools: []collect.Pool{}},
		Disks: []collect.DiskInfo{
			{ID: "ST4000_SERIAL1", Device: "sata1", Name: "disk1", Status: "DISK_OK"},
			{ID: "nvme0n1", Device: "nvme0n1", Name: "cache", Status: "DISK_OK"},
		},
		Network: []collect.NetworkInfo{{Name: "eth0", Physical: true}, {Name: "docker0"}},
		Docker:  []collect.Container{{ID: "3f1c0a9b8e7d", Name: "media-server", State: "running"}},
		SMART:   []collect.SMART{{Device: "/dev/sata1", Status: "PASSED"}},
		RAID:    []collect.RAIDArray{},
		Volumes: []collect.Volume{},
		DiskIO:  []collect.DiskIO{},
		Sources: map[string]collect.SourceStatus{"cpu": {OK: true}},
	}
}

func serve(t *testing.T, token string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(New(fixed{snapshot()}, token, "test", slog.New(slog.NewTextHandler(io.Discard, nil))))
	t.Cleanup(srv.Close)
	return srv
}

func get(t *testing.T, url, token string) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, b
}

func TestEveryRouteAnswers(t *testing.T) {
	srv := serve(t, "")
	for _, r := range Routes {
		path := strings.NewReplacer("{id}", "sata1").Replace(r.Path)
		if strings.HasPrefix(r.Path, "/api/v1/docker/") {
			path = "/api/v1/docker/media-server"
		}
		res, body := get(t, srv.URL+path, "")
		if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/json" || !json.Valid(body) {
			t.Errorf("%s: %d %s", path, res.StatusCode, body)
		}
	}
}

func TestLookups(t *testing.T) {
	srv := serve(t, "")
	for path, want := range map[string]string{
		"/api/v1/disks/disk1":          `"device":"sata1"`,
		"/api/v1/disks/ST4000_SERIAL1": `"name":"disk1"`,
		"/api/v1/disks/cache":          `"device":"nvme0n1"`,
		"/api/v1/docker/3f1c":          `"name":"media-server"`,
		"/api/v1/nas/smart/disk1":      `"status":"PASSED"`,
		"/api/v1/system/":              `"hostname":"nas"`,
	} {
		res, body := get(t, srv.URL+path, "")
		if res.StatusCode != 200 || !strings.Contains(string(body), want) {
			t.Errorf("%s: %d %s", path, res.StatusCode, body)
		}
	}
	res, body := get(t, srv.URL+"/api/v1/nas/network", "")
	if res.StatusCode != 200 || strings.Contains(string(body), "docker0") {
		t.Errorf("physical NICs only: %s", body)
	}
	for _, path := range []string{"/api/v1/disks/sdq", "/api/v1/docker/nope", "/api/v1/vm", "/api/v1/nas/nope"} {
		res, body := get(t, srv.URL+path, "")
		if res.StatusCode != 404 || !strings.Contains(string(body), `"success":false`) {
			t.Errorf("%s: %d %s", path, res.StatusCode, body)
		}
	}
}

func TestReadOnly(t *testing.T) {
	srv := serve(t, "")
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		req, _ := http.NewRequest(m, srv.URL+"/api/v1/docker/media-server", strings.NewReader("{}"))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusMethodNotAllowed || res.Header.Get("Allow") != "GET, HEAD, OPTIONS" {
			t.Errorf("%s: %d", m, res.StatusCode)
		}
	}
	req, _ := http.NewRequest(http.MethodHead, srv.URL+"/api/v1/system", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 {
		t.Errorf("HEAD: %v %v", res, err)
	}
}

func TestBearerToken(t *testing.T) {
	srv := serve(t, "s3cret")
	if res, _ := get(t, srv.URL+"/api/v1/health", ""); res.StatusCode != 200 {
		t.Errorf("health needs no token: %d", res.StatusCode)
	}
	res, body := get(t, srv.URL+"/api/v1/system", "")
	if res.StatusCode != 401 || res.Header.Get("WWW-Authenticate") == "" || !strings.Contains(string(body), "UNAUTHORIZED") {
		t.Errorf("no token: %d %s", res.StatusCode, body)
	}
	if res, _ := get(t, srv.URL+"/api/v1/system", "wrong"); res.StatusCode != 401 {
		t.Errorf("wrong token: %d", res.StatusCode)
	}
	if res, _ := get(t, srv.URL+"/api/v1/system", "s3cret"); res.StatusCode != 200 {
		t.Errorf("right token: %d", res.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/array", nil)
	req.Header.Set("Authorization", "bearer s3cret") // the scheme is case-insensitive
	r2, err := http.DefaultClient.Do(req)
	if err != nil || r2.StatusCode != 200 {
		t.Errorf("lowercase scheme: %v", r2.StatusCode)
	}
	r2.Body.Close()
}

func TestNotReady(t *testing.T) {
	srv := httptest.NewServer(New(fixed{nil}, "", "test", slog.New(slog.NewTextHandler(io.Discard, nil))))
	defer srv.Close()
	if res, _ := get(t, srv.URL+"/api/v1/system", ""); res.StatusCode != 503 {
		t.Errorf("before the first collection: %d", res.StatusCode)
	}
	if res, _ := get(t, srv.URL+"/api/v1/health", ""); res.StatusCode != 200 {
		t.Errorf("health before the first collection: %d", res.StatusCode)
	}
}
