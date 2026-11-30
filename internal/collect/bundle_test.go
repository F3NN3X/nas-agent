package collect

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/F3NN3X/nas-agent/internal/host"
)

// loadBundle unpacks a capture from scripts/capture-host.sh (see testdata/hosts) into a temporary tree laid out as
// the container sees the host: proc/, sys/ and root/ (for /etc files), with sysfs's block-device symlinks.
func loadBundle(t *testing.T, text string) host.Paths {
	t.Helper()
	dir := t.TempDir()
	where := func(p string) string {
		switch {
		case strings.HasPrefix(p, "/proc/"):
			return filepath.Join(dir, "proc", strings.TrimPrefix(p, "/proc/"))
		case strings.HasPrefix(p, "/sys/"):
			return filepath.Join(dir, "sys", strings.TrimPrefix(p, "/sys/"))
		}
		return filepath.Join(dir, "root", p)
	}
	type entry struct {
		kind, path, target string
		body               []string
	}
	var entries []entry
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "=== ") {
			f := strings.SplitN(line[4:], " ", 3)
			e := entry{kind: f[0], path: f[1]}
			if len(f) > 2 {
				e.target = f[2]
			}
			entries = append(entries, e)
			continue
		}
		if len(entries) > 0 {
			entries[len(entries)-1].body = append(entries[len(entries)-1].body, line)
		}
	}
	for _, kind := range []string{"l", "d", "f"} {
		for _, e := range entries {
			if e.kind != kind {
				continue
			}
			p := where(e.path)
			switch kind {
			case "l":
				target := filepath.Join(filepath.Dir(p), e.target)
				must(t, os.MkdirAll(target, 0o755))
				must(t, os.MkdirAll(filepath.Dir(p), 0o755))
				if err := os.Symlink(e.target, p); err != nil && !os.IsExist(err) {
					t.Fatal(err)
				}
			case "d":
				must(t, os.MkdirAll(p, 0o755))
			case "f":
				must(t, os.MkdirAll(filepath.Dir(p), 0o755))
				body := strings.Join(e.body, "\n")
				body = strings.TrimSuffix(body, "\n")
				must(t, os.WriteFile(p, []byte(body), 0o644))
			}
		}
	}
	return host.Paths{Proc: filepath.Join(dir, "proc"), Sys: filepath.Join(dir, "sys"), Root: filepath.Join(dir, "root"), Dev: filepath.Join(dir, "dev")}
}

func loadBundleFile(t *testing.T, name string) host.Paths {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "hosts", name))
	must(t, err)
	return loadBundle(t, string(b))
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func readFixture(t *testing.T, parts ...string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(append([]string{"..", "..", "testdata"}, parts...)...))
	must(t, err)
	return b
}

// collectOnce runs the collector over a tree, with SMART readings preset per disk.
func collectOnce(t *testing.T, p host.Paths, smart map[string]SMART) *Snapshot {
	t.Helper()
	c := New(Config{Paths: p, Interval: 1, PlatformInterval: 1 << 62, Version: "test"})
	for k, v := range smart {
		c.smart[k] = v
	}
	c.Prime()
	return c.Snapshot()
}
