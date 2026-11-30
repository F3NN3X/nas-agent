package collect

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mdFixture(t *testing.T, name string) []MDArray {
	t.Helper()
	return ParseMDStat(string(readFixture(t, "mdstat", name)))
}

func byMD(arrays []MDArray, name string) *MDArray {
	for i := range arrays {
		if arrays[i].Name == name {
			return &arrays[i]
		}
	}
	return nil
}

func TestMDStatSHRLayers(t *testing.T) {
	a := mdFixture(t, "shr-mixed.txt")
	if len(a) != 4 {
		t.Fatalf("arrays = %d", len(a))
	}
	md2 := byMD(a, "md2")
	if md2.Level != "raid5" || md2.RaidDisks != 4 || md2.ActiveDisks != 4 || md2.Degraded || md2.ChunkKB != 64 || md2.SizeBytes != 5850870336*1024 {
		t.Errorf("md2 = %+v", md2)
	}
	if md2.Members[0].Device != "sata1p5" || md2.Members[0].Disk != "sata1" || md2.Members[3].Disk != "sata4" {
		t.Errorf("md2 members = %+v", md2.Members)
	}
	md0 := byMD(a, "md0")
	if md0.MissingDisks != 12 || !md0.Degraded {
		t.Errorf("md0 [16/4] parses as 12 missing slots: %+v", md0) // classify() clears this for system arrays
	}
	if l := byMD(a, "md3").Level; l != "raid1" {
		t.Errorf("md3 level %q", l)
	}
}

func TestMDStatDegradedRecovery(t *testing.T) {
	a := mdFixture(t, "raid5-degraded-recovery.txt")
	md0 := byMD(a, "md0")
	if !md0.Degraded || md0.MissingDisks != 1 || md0.StatusMap != "UUU_" {
		t.Errorf("md0 health = %+v", md0)
	}
	if md0.SyncAction != "recovery" || md0.SyncProgress == nil || *md0.SyncProgress != 12.6 || *md0.SyncFinishMin != 1440.5 || *md0.SyncSpeedKBs != 197312 {
		t.Errorf("md0 sync = %s %v", md0.SyncAction, md0.SyncProgress)
	}
	states := map[string]string{}
	for _, m := range md0.Members {
		states[m.Device] = m.State
	}
	if states["sdc4"] != "faulty" || states["sde4"] != "rebuilding" || states["sda4"] != "in_sync" {
		t.Errorf("member states = %v", states)
	}
	if md9 := byMD(a, "md9"); md9.Degraded || md9.Members[0].Disk != "sdza" {
		t.Errorf("md9 = %+v", md9)
	}
}

func TestMDStatRaid6Resync(t *testing.T) {
	md := mdFixture(t, "raid6-resync.txt")[0]
	if md.Level != "raid6" || md.SyncAction != "resync" || *md.SyncProgress != 38.2 || md.Degraded {
		t.Errorf("md127 = %+v", md)
	}
	if ParityDisks(md.Level) != 2 || ParityDisks("raid1") != -1 || ParityDisks("raid5") != 1 {
		t.Error("parity disks")
	}
}

func TestMDStatOddities(t *testing.T) {
	a := mdFixture(t, "raid1-degraded-delayed.txt")
	md5 := byMD(a, "md5")
	if !md5.ReadOnly || md5.Level != "raid1" || md5.SyncPending != "DELAYED" || md5.SyncAction != "resync" || !md5.Degraded || !md5.Members[0].Spare {
		t.Errorf("md5 = %+v", md5)
	}
	if md6 := byMD(a, "md6"); md6.Level != "raid0" || md6.Degraded || md6.ChunkKB != 512 {
		t.Errorf("md6 = %+v", md6)
	}
	if md7 := byMD(a, "md7"); md7.State != "inactive" || !md7.Degraded || md7.Level != "" || len(md7.Members) != 1 {
		t.Errorf("md7 = %+v", md7)
	}
	if md8 := byMD(a, "md8"); md8.Level != "linear" || len(md8.Members) != 2 {
		t.Errorf("md8 = %+v", md8)
	}
}

func TestMDSysfsProgress(t *testing.T) {
	p := loadBundle(t, "=== f /sys/block/md2/md/sync_action\ncheck\n=== f /sys/block/md2/md/sync_completed\n250 / 1000\n=== f /sys/block/md2/md/mismatch_cnt\n8\n=== f /sys/block/md2/md/array_state\nclean\n")
	a := MDArray{Name: "md2", State: "active", Level: "raid5"}
	EnrichFromSysfs(&a, p.Sys)
	if a.SyncAction != "check" || a.SyncProgress == nil || *a.SyncProgress != 25 || *a.MismatchCount != 8 || a.ArrayState != "clean" {
		t.Errorf("enriched = %+v", a)
	}
}

func TestDiskOf(t *testing.T) {
	for in, want := range map[string]string{"sata1p5": "sata1", "sda5": "sda", "sdza2": "sdza", "nvme0n1p1": "nvme0n1", "mmcblk0p2": "mmcblk0", "sdb": "sdb", "md2": "md2"} {
		if got := DiskOf(in); got != want {
			t.Errorf("DiskOf(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestDiskstats(t *testing.T) {
	// 14 fields (kernel 4.4, DSM) and 20 fields (kernel 5.5+, with discard and flush counters).
	text := "   8       0 sata1 1000 5 20000 300 400 6 8000 900 0 1200 1500\n" +
		" 259       0 nvme0n1 2000 0 40000 100 500 0 16000 50 2 700 150 10 0 80 1 5 1\n"
	s := ParseDiskstats(text)
	if s["sata1"].ReadSectors != 20000 || s["sata1"].WriteSectors != 8000 || s["sata1"].IOTicksMs != 1200 || s["sata1"].ReadOps != 1000 {
		t.Errorf("sata1 = %+v", s["sata1"])
	}
	if s["nvme0n1"].WriteOps != 500 || s["nvme0n1"].InFlight != 2 || s["nvme0n1"].IOTicksMs != 700 {
		t.Errorf("nvme0n1 = %+v", s["nvme0n1"])
	}
}

func TestStatAndMemory(t *testing.T) {
	a, cores := ParseStat("cpu  100 0 100 700 100 0 0 0 0 0\ncpu0 50 0 50 350 50 0 0 0 0 0\n")
	b, _ := ParseStat("cpu  200 0 200 1300 300 0 0 0 0 0\n")
	if len(cores) != 1 {
		t.Error("cores")
	}
	if u, ok := Usage(a, b); !ok || u != 20 {
		t.Errorf("usage = %v", u)
	}
	m := MemoryFrom(ParseMeminfo("MemTotal: 8000 kB\nMemFree: 1000 kB\nMemAvailable: 6000 kB\nBuffers: 500 kB\nCached: 2000 kB\nSReclaimable: 100 kB\nSwapTotal: 2000 kB\nSwapFree: 1500 kB\n"))
	if m.Used != 2000*1024 || m.UsedPercent != 25 || m.SwapUsed != 500*1024 || m.Cached != 2100*1024 {
		t.Errorf("memory = %+v", m)
	}
	old := MemoryFrom(ParseMeminfo("MemTotal: 8000 kB\nMemFree: 1000 kB\nBuffers: 500 kB\nCached: 2500 kB\n")) // no MemAvailable (kernel < 3.14)
	if old.Used != 4000*1024 {
		t.Errorf("old kernel used = %d", old.Used)
	}
}

func TestNetDevAndFib(t *testing.T) {
	d := ParseNetDev("Inter-|   Receive                                                |  Transmit\n face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n  eth0: 1000 10 1 2 0 0 0 0 2000 20 3 4 0 0 0 0\n")
	if e := d["eth0"]; e.RxBytes != 1000 || e.TxBytes != 2000 || e.RxErrs != 1 || e.TxDrop != 4 {
		t.Errorf("eth0 = %+v", e)
	}
	trie := "Main:\n  +-- 0.0.0.0/0 3 0 5\n     |-- 192.0.2.0\n        /24 link UNICAST\n     |-- 192.0.2.10\n        /32 host LOCAL\n     |-- 127.0.0.1\n        /32 host LOCAL\n"
	route := "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
		"ovs_eth0\t00000000\t010200C0\t0003\t0\t0\t0\t00000000\t0\t0\t0\n" +
		"ovs_eth0\t000200C0\t00000000\t0001\t0\t0\t0\t00FFFFFF\t0\t0\t0\n"
	ips := IPsFromFib(trie, route)
	if ips["ovs_eth0"] != "192.0.2.10" || ips["lo"] != "127.0.0.1" {
		t.Errorf("ips = %v", ips)
	}
}

func TestCPUInfoARM(t *testing.T) {
	c := ParseCPUInfo("processor\t: 0\nBogoMIPS\t: 48.00\nprocessor\t: 1\nprocessor\t: 2\nprocessor\t: 3\nHardware\t: Realtek RTD1296\n")
	if c.Threads != 4 || c.Cores != 4 || c.Model != "Realtek RTD1296" {
		t.Errorf("arm = %+v", c)
	}
}

func TestMountinfoAndLVM(t *testing.T) {
	m := ParseMountinfo("46 17 0:41 /@syno /volume1 rw,nodev - btrfs /dev/mapper/cachedev_1 rw\n50 17 8:1 / /mnt/my\\040disk rw - ext4 /dev/sdb1 rw\n")
	if len(m) != 2 || m[0].MountPoint != "/volume1" || m[0].Source != "/dev/mapper/cachedev_1" || m[1].MountPoint != "/mnt/my disk" {
		t.Errorf("mounts = %+v", m)
	}
	for in, want := range map[string]string{"vg1-volume_1": "vg1", "vg1000-lv": "vg1000", "my--vg-lv": "my-vg", "cachedev_0": ""} {
		if got := LVMGroupOf(in); got != want {
			t.Errorf("LVMGroupOf(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestSensorsOldKernelLayout(t *testing.T) {
	// Kernels before 4.x (and some drivers) keep hwmon attributes under device/.
	p := loadBundle(t, "=== f /sys/class/hwmon/hwmon0/device/name\nnct6775\n=== f /sys/class/hwmon/hwmon0/device/temp1_input\n36000\n=== f /sys/class/hwmon/hwmon0/device/temp1_label\nSYSTIN\n"+
		"=== f /sys/class/hwmon/hwmon0/device/temp2_input\n-128000\n=== f /sys/class/hwmon/hwmon0/device/fan1_input\n1180\n=== f /sys/class/hwmon/hwmon0/device/in0_input\n1032\n=== f /sys/class/hwmon/hwmon0/device/in0_label\nVcore\n"+
		"=== f /sys/class/hwmon/hwmon1/name\ncoretemp\n=== f /sys/class/hwmon/hwmon1/temp1_input\n52000\n=== f /sys/class/hwmon/hwmon1/temp1_label\nPackage id 0\n=== f /sys/class/hwmon/hwmon1/temp2_input\n55000\n=== f /sys/class/hwmon/hwmon1/temp2_label\nCore 0\n=== f /sys/class/hwmon/hwmon1/temp1_crit\n105000\n"+
		"=== f /sys/class/thermal/thermal_zone0/type\nx86_pkg_temp\n=== f /sys/class/thermal/thermal_zone0/temp\n52000\n")
	s := ReadSensors(p.Sys)
	if len(s.Fans) != 1 || s.Fans[0].RPM != 1180 || len(s.Voltages) != 1 || s.Voltages[0].Volts != 1.03 || s.Voltages[0].Label != "Vcore" {
		t.Errorf("fans %+v volts %+v", s.Fans, s.Voltages)
	}
	if len(s.Temperatures) != 4 { // SYSTIN, package, core 0, thermal zone; the -128 °C unconnected input is dropped
		t.Errorf("temps = %+v", s.Temperatures)
	}
	if cpu := CPUTemp(s.Temperatures); cpu == nil || *cpu != 52 {
		t.Errorf("cpu temp = %v", cpu)
	}
	if v := CPUTemp([]Temperature{{SensorType: "cpu", Label: "Core 0", Value: 60}, {SensorType: "cpu", Label: "Physical id 0", Value: 41}}); v == nil || *v != 41 {
		t.Errorf("kernel 4.4 package sensor = %v", v)
	}
	if b := BoardTemp(s.Temperatures); b == nil || *b != 36 {
		t.Errorf("board temp = %v", b)
	}
}

func TestSmartctlFixtures(t *testing.T) {
	ata, err := ParseSmartctl("/dev/sda", readFixture(t, "smartctl", "ata-passed.json"), 0)
	must(t, err)
	if ata.Status != "PASSED" || *ata.Temperature != 28 || ata.PowerOnHours != 54195 || ata.Attributes["5"].Name != "Reallocated_Sector_Ct" || ata.Protocol != "ATA" || *ata.RotationRPM != 5400 {
		t.Errorf("ata = %+v", ata)
	}
	nv, err := ParseSmartctl("/dev/nvme0n1", readFixture(t, "smartctl", "nvme-passed.json"), 0)
	must(t, err)
	if nv.Status != "PASSED" || *nv.Temperature != 38 || nv.NVMe["percentage_used"].(float64) != 7 || nv.ErrorCount != 0 || nv.Attributes != nil {
		t.Errorf("nvme = %+v", nv)
	}
	bad, err := ParseSmartctl("/dev/sdb", readFixture(t, "smartctl", "ata-failing.json"), 72)
	must(t, err)
	if bad.Status != "FAILED" || bad.ErrorCount != 12 || bad.Attributes["5"].WhenFailed != "now" || bad.ExitStatus != 72 {
		t.Errorf("failing = %+v", bad)
	}
	sb, err := ParseSmartctl("/dev/sata2", readFixture(t, "smartctl", "ata-standby.json"), 2)
	must(t, err)
	if !sb.Standby || sb.Status != "STANDBY" || sb.Temperature != nil {
		t.Errorf("standby = %+v", sb)
	}
}

// A fake smartctl: exits as the real one does for a sleeping disk, so Run's standby handling is exercised end to end.
func TestSmartRunnerStandby(t *testing.T) {
	dir := t.TempDir()
	fixture, _ := filepath.Abs(filepath.Join("..", "..", "testdata", "smartctl", "ata-standby.json"))
	script := filepath.Join(dir, "smartctl")
	must(t, os.WriteFile(script, []byte("#!/bin/sh\ncat '"+fixture+"'\nexit 2\n"), 0o755))
	s, err := SmartRunner{Path: script, Timeout: 5 * time.Second}.Run(t.Context(), "/dev/sata2", "")
	if err != nil || !s.Standby || s.Status != "STANDBY" {
		t.Errorf("run = %+v, %v", s, err)
	}
	must(t, os.WriteFile(script, []byte("#!/bin/sh\necho '{\"smartctl\":{\"exit_status\":2,\"messages\":[{\"string\":\"Smartctl open device: /dev/sdx failed: Permission denied\"}]}}'\nexit 2\n"), 0o755))
	if _, err := (SmartRunner{Path: script, Timeout: 5 * time.Second}).Run(t.Context(), "/dev/sdx", ""); err == nil || !strings.Contains(err.Error(), "Permission denied") {
		t.Errorf("open failure = %v", err)
	}
}

func TestDockerShapes(t *testing.T) {
	var list []APIList
	must(t, json.Unmarshal(readFixture(t, "docker", "list.json"), &list))
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	c := FromList(list[0], now)
	if c.ID != "3f1c0a9b8e7d" || c.Name != "media-server" || c.Version != "10.10.3-ls1" || c.Health != "healthy" || c.Uptime != "2 days" || c.IPAddress != "172.17.0.2" {
		t.Errorf("container = %+v", c)
	}
	if len(c.Ports) != 1 || c.PortMappings[0] != "8096:8096/tcp" || len(c.VolumeMappings) != 2 || c.VolumeMappings[1].Mode != "ro" || c.VolumeMappings[0].Mode != "rw" {
		t.Errorf("ports %v volumes %v", c.PortMappings, c.VolumeMappings)
	}
	var ins APIInspect
	must(t, json.Unmarshal(readFixture(t, "docker", "inspect-running.json"), &ins))
	ApplyInspect(&c, ins, now)
	if c.RestartPolicy != "unless-stopped" || c.RestartCount != 2 {
		t.Errorf("inspect = %s %d", c.RestartPolicy, c.RestartCount)
	}
	var v1, v2 APIStats
	must(t, json.Unmarshal(readFixture(t, "docker", "stats-cgroup1.json"), &v1))
	must(t, json.Unmarshal(readFixture(t, "docker", "stats-cgroup2.json"), &v2))
	ApplyStats(&c, v1)
	if c.CPUPercent != 50 || c.MemoryUsage != 524288000 || c.MemoryLimit != 8192000000 || c.NetworkRX != 1048576 || c.BlockRead != 4096000 || c.BlockWrite != 8192000 {
		t.Errorf("cgroup v1 stats = cpu %v mem %d rx %d blk %d/%d", c.CPUPercent, c.MemoryUsage, c.NetworkRX, c.BlockRead, c.BlockWrite)
	}
	if c.MemoryDisplay != "500.00 MiB / 7.63 GiB" {
		t.Errorf("display %q", c.MemoryDisplay)
	}
	c2 := FromList(list[0], now)
	ApplyStats(&c2, v2)
	if c2.CPUPercent != 10 || c2.MemoryUsage != 419430400 || c2.NetworkRX != 400 || c2.NetworkTX != 600 || c2.BlockWrite != 2000 {
		t.Errorf("cgroup v2 stats = cpu %v mem %d", c2.CPUPercent, c2.MemoryUsage)
	}
	ex := FromList(list[1], now)
	if ex.State != "exited" || ex.Uptime != "" || ex.Version != "3.22" || ex.NetworkMode != "host" {
		t.Errorf("exited = %+v", ex)
	}
}

func TestPlatformLinuxAndOverride(t *testing.T) {
	p := loadBundle(t, "=== f /etc/os-release\nNAME=\"Debian GNU/Linux\"\nVERSION_ID=\"12\"\n=== f /sys/class/dmi/id/product_name\nTo Be Filled By O.E.M.\n=== f /sys/class/dmi/id/board_name\nX570\n")
	pl := DetectPlatform(p, Overrides{})
	if pl.Platform != "linux" || pl.Display != "Debian GNU/Linux 12" || pl.Model != "X570" {
		t.Errorf("linux = %+v", pl)
	}
	pl = DetectPlatform(p, Overrides{Platform: "TerraMaster", Model: "F2-212", OSVersion: "5.1"})
	if pl.Platform != "terramaster" || pl.Model != "F2-212" || pl.Display != "TOS 5.1" || len(pl.Overrides) != 3 {
		t.Errorf("override = %+v", pl)
	}
	if tosModel("000-F4424Pro-EU325-2000") != "F4-424 Pro" || tosModel("F2-221") != "F2-221" {
		t.Errorf("tosModel = %q", tosModel("000-F4424Pro-EU325-2000"))
	}
}
