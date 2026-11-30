package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/F3NN3X/nas-agent/internal/collect"
)

// testdata/responses holds real answers from a DS920+ (DSM 7.4.1) and an F4-424 Pro (TOS 7), redacted with
// scripts/redact.py. They must still decode into the response types, and carry what the Unraid plugin reads.
func TestRecordedResponses(t *testing.T) {
	for _, dev := range []string{"synology-ds920", "terramaster-f4-424"} {
		t.Run(dev, func(t *testing.T) {
			dir := filepath.Join("..", "..", "testdata", "responses", dev)
			read := func(name string, v any) map[string]any {
				b, err := os.ReadFile(filepath.Join(dir, name+".json"))
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(b, v); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				var raw any
				_ = json.Unmarshal(b, &raw)
				if m, ok := raw.(map[string]any); ok {
					return m
				}
				if l, ok := raw.([]any); ok && len(l) > 0 {
					m, _ := l[0].(map[string]any)
					return m
				}
				return nil
			}
			var sys collect.SystemInfo
			m := read("system", &sys)
			for _, k := range []string{"hostname", "version", "cpu_usage_percent", "ram_usage_percent", "cpu_temp_celsius", "uptime_seconds"} {
				if _, ok := m[k]; !ok {
					t.Errorf("system lacks %s", k)
				}
			}
			var arr collect.ArrayStatus
			read("array", &arr)
			if arr.State != "STARTED" || arr.TotalBytes == 0 || arr.ParityValid == nil || !*arr.ParityValid || len(arr.Pools) == 0 {
				t.Errorf("array = %+v", arr)
			}
			var disks []collect.DiskInfo
			read("disks", &disks)
			passed := 0
			for _, d := range disks {
				if d.SMARTStatus == "PASSED" && d.Temperature != nil {
					passed++
				}
				if d.Timestamp.IsZero() || d.Name == "" {
					t.Errorf("disk %+v", d)
				}
			}
			if passed != len(disks) {
				t.Errorf("SMART read %d of %d disks", passed, len(disks))
			}
			var nics []collect.NetworkInfo
			read("network", &nics)
			var docker []collect.Container
			read("docker", &docker)
			var raid []collect.RAIDArray
			read("nas_raid", &raid)
			var plat collect.Platform
			read("nas_platform", &plat)
			if plat.Platform == "linux" || plat.Model == "" || plat.Display == "" {
				t.Errorf("platform = %+v", plat)
			}
			var smart []collect.SMART
			read("nas_smart", &smart)
			var vols []collect.Volume
			read("nas_volumes", &vols)
			var io []collect.DiskIO
			read("nas_diskio", &io)
			var cpu collect.CPUDetail
			read("nas_cpu", &cpu)
			var sensors collect.Sensors
			read("nas_sensors", &sensors)
			if len(nics) == 0 || len(docker) == 0 || len(raid) < 3 || len(smart) != len(disks) || len(vols) < 2 || len(io) == 0 || len(cpu.PerCore) == 0 || len(sensors.Temperatures) == 0 {
				t.Errorf("counts: nics %d docker %d raid %d smart %d vols %d io %d cores %d temps %d", len(nics), len(docker), len(raid), len(smart), len(vols), len(io), len(cpu.PerCore), len(sensors.Temperatures))
			}
		})
	}
}
