// nas-agent exposes a Synology or TerraMaster NAS's system, storage, disk, network and container data over a read-only
// HTTP API compatible with the Unraid Management Agent's /api/v1.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/F3NN3X/nas-agent/internal/api"
	"github.com/F3NN3X/nas-agent/internal/collect"
	"github.com/F3NN3X/nas-agent/internal/host"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func seconds(key string, def time.Duration) time.Duration {
	v := env(key, "")
	if v == "" {
		return def
	}
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return d
	}
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return def
}

func boolEnv(key string, def bool) bool {
	switch strings.ToLower(env(key, "")) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return def
}

func listenAddr() string {
	addr := env("LISTEN", "")
	if addr == "" {
		addr = ":" + env("PORT", "8043")
	}
	return addr
}

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "healthcheck":
			os.Exit(healthcheck())
		case "version", "--version", "-v":
			fmt.Println(version)
			return
		}
	}

	var handler slog.Handler
	level := slog.LevelInfo
	switch strings.ToLower(env("LOG_LEVEL", "info")) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	opts := &slog.HandlerOptions{Level: level}
	if strings.ToLower(env("LOG_FORMAT", "json")) == "text" {
		handler = slog.NewTextHandler(os.Stdout, opts)
	} else {
		handler = slog.NewJSONHandler(os.Stdout, opts)
	}
	log := slog.New(handler)
	slog.SetDefault(log)

	paths := host.Default()
	paths.Proc = env("HOST_PROC", paths.Proc)
	paths.Sys = env("HOST_SYS", paths.Sys)
	paths.Dev = env("HOST_DEV", paths.Dev)
	paths.Root = env("HOST_ROOT", paths.Root)

	smartctl := env("SMARTCTL", "smartctl")
	smartOn := boolEnv("SMART", true)
	if smartOn {
		if _, err := exec.LookPath(smartctl); err != nil {
			log.Warn("smartctl not found; SMART is off", "smartctl", smartctl)
			smartOn = false
		}
	}
	sock := env("DOCKER_SOCKET", "/var/run/docker.sock")
	if !boolEnv("DOCKER", true) {
		sock = ""
	} else if _, err := os.Stat(sock); err != nil {
		log.Warn("docker socket not mounted; containers are off", "socket", sock)
		sock = ""
	}

	cfg := collect.Config{
		Paths:            paths,
		Interval:         seconds("COLLECT_INTERVAL", 5*time.Second),
		DockerInterval:   seconds("DOCKER_INTERVAL", 10*time.Second),
		SmartInterval:    seconds("SMART_INTERVAL", 5*time.Minute),
		PlatformInterval: time.Hour,
		DockerSocket:     sock,
		Smart:            collect.SmartRunner{Path: smartctl, DeviceType: env("SMART_DEVICE_TYPE", ""), Timeout: 30 * time.Second},
		SmartEnabled:     smartOn,
		Overrides:        collect.Overrides{Platform: env("NAS_PLATFORM", ""), Model: env("NAS_MODEL", ""), OSVersion: env("NAS_OS_VERSION", "")},
		PoolLevels:       poolLevels(env("POOL_LEVELS", "")),
		Version:          version,
		Logger:           log,
	}
	col := collect.New(cfg)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	col.Prime()
	if s := col.Snapshot(); s != nil {
		log.Info("starting", "version", version, "listen", listenAddr(), "platform", s.Platform.Platform, "model", s.Platform.Model,
			"os", s.Platform.Display, "proc", paths.Proc, "sys", paths.Sys, "docker", sock != "", "smart", smartOn,
			"auth", os.Getenv("API_TOKEN") != "", "md_arrays", len(s.RAID), "disks", len(s.Disks), "volumes", len(s.Volumes))
	}
	go col.Run(ctx)

	srv := &http.Server{
		Addr:              listenAddr(),
		Handler:           api.New(col, os.Getenv("API_TOKEN"), version, log),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	select {
	case err := <-errc:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("listen failed", "error", err.Error())
			os.Exit(1)
		}
	case <-ctx.Done():
		log.Info("stopping")
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}
}

// healthcheck asks the running agent for /api/v1/health, for the image's HEALTHCHECK.
func healthcheck() int {
	addr := listenAddr()
	h, port, err := net.SplitHostPort(addr)
	if err != nil {
		return 1
	}
	if h == "" || h == "0.0.0.0" || h == "::" {
		h = "127.0.0.1"
	}
	c := http.Client{Timeout: 3 * time.Second}
	res, err := c.Get("http://" + net.JoinHostPort(h, port) + "/api/v1/health")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

// poolLevels parses POOL_LEVELS, e.g. "vg1=shr,vg2=raid1".
func poolLevels(v string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(v, ",") {
		k, l, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && strings.TrimSpace(k) != "" && strings.TrimSpace(l) != "" {
			out[strings.TrimSpace(k)] = strings.ToLower(strings.TrimSpace(l))
		}
	}
	return out
}
