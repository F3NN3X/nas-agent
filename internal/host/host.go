// Package host finds the host's /proc, /sys, /dev and root inside the container, and reads small files from them.
package host

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Paths are where the host's trees are mounted inside the container.
type Paths struct {
	Proc string // the host's /proc (mounted at /host/proc), or /proc
	Sys  string // the host's /sys (mounted at /host/sys), or /sys
	Dev  string // the device nodes smartctl opens, usually /dev
	Root string // a prefix under which host paths such as /etc.defaults or /volume1 are mounted, usually /host
}

// Default picks /host/proc and /host/sys when they are mounted, the container's own otherwise.
func Default() Paths {
	p := Paths{Proc: "/proc", Sys: "/sys", Dev: "/dev", Root: "/host"}
	if exists("/host/proc/stat") {
		p.Proc = "/host/proc"
	}
	if exists("/host/sys/block") {
		p.Sys = "/host/sys"
	}
	if p.Proc == "/proc" && !exists("/host") {
		p.Root = "/" // running on the host itself (or a container without host mounts)
	}
	return p
}

// HostFile returns the first readable copy of a host path: under Root (an explicit mount), then through the host's
// init process (/proc/1/root, which works when the container may look there, as a privileged one can).
func (p Paths) HostFile(path string) (string, bool) {
	for _, c := range p.HostCandidates(path) {
		if exists(c) {
			return c, true
		}
	}
	return "", false
}

// HostCandidates lists where a host path may be found, in order.
func (p Paths) HostCandidates(path string) []string {
	var out []string
	if p.Root != "" {
		out = append(out, filepath.Join(p.Root, path))
	}
	if p.Proc != "" && p.Root != "/" {
		out = append(out, filepath.Join(p.Proc, "1", "root", path))
	}
	return out
}

// ProcNet is the host's network namespace view: /proc/1/net when the host's /proc is mounted (so the numbers are the
// host's even without host networking), /proc/net otherwise.
func (p Paths) ProcNet(name string) string {
	hostInit := filepath.Join(p.Proc, "1", "net", name)
	if p.Proc != "/proc" && exists(hostInit) {
		return hostInit
	}
	return filepath.Join(p.Proc, "net", name)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Exists reports whether a path exists.
func Exists(path string) bool { return exists(path) }

// ReadString reads a file and trims surrounding whitespace.
func ReadString(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// ReadInt reads a file holding one integer.
func ReadInt(path string) (int64, bool) {
	s, err := ReadString(path)
	if err != nil {
		return 0, false
	}
	f := strings.Fields(s)
	if len(f) == 0 {
		return 0, false
	}
	v, err := strconv.ParseInt(f[0], 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// ParseKV parses shell-style key="value" lines, as in DSM's VERSION and synoinfo.conf and os-release.
func ParseKV(text string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		out[strings.TrimSpace(k)] = v
	}
	return out
}
