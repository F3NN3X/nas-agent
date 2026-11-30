package collect

import (
	"encoding/json"
	"strings"
	"testing"
)

func diskByName(t *testing.T, s *Snapshot, name string) DiskInfo {
	t.Helper()
	for _, d := range s.Disks {
		if d.Name == name {
			return d
		}
	}
	t.Fatalf("no disk %q in %v", name, diskNames(s))
	return DiskInfo{}
}

func diskNames(s *Snapshot) []string {
	var out []string
	for _, d := range s.Disks {
		out = append(out, d.Name+"="+d.Device)
	}
	return out
}

func raidByName(t *testing.T, s *Snapshot, name string) RAIDArray {
	t.Helper()
	for _, r := range s.RAID {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("no md array %q", name)
	return RAIDArray{}
}

// A DS920+ on DSM 7.4.1 (captured, redacted): RAID 5 on four SATA disks (md2, vg1, /volume1) and RAID 1 on two
// NVMe SSDs (md3, vg2, /volume2), each behind DSM's cachedev; md0 is the system, md1 swap.
func TestSynologyDS920(t *testing.T) {
	s := collectOnce(t, loadBundleFile(t, "synology-ds920.txt"), nil)

	p := s.Platform
	if p.Platform != "synology" || p.Model != "DS920+" || p.OSName != "DSM" || p.Display != "DSM 7.4.1-90080 Update 2" {
		t.Fatalf("platform = %+v", p)
	}
	if s.System.Version != "7.4.1-90080 Update 2" || s.System.ServerModel != "DS920+" || s.System.Hostname != "nas" {
		t.Errorf("system version %q model %q host %q", s.System.Version, s.System.ServerModel, s.System.Hostname)
	}
	if !strings.Contains(s.System.CPUModel, "J4125") || s.System.CPUThreads != 4 || s.System.CPUTemp == nil {
		t.Errorf("cpu %q threads %d temp %v", s.System.CPUModel, s.System.CPUThreads, s.System.CPUTemp)
	}
	if s.System.RAMTotal == 0 || s.System.Uptime == 0 {
		t.Errorf("ram %d uptime %d", s.System.RAMTotal, s.System.Uptime)
	}

	for name, role := range map[string]string{"md0": "system", "md1": "swap", "md2": "data", "md3": "data"} {
		r := raidByName(t, s, name)
		if r.Role != role || r.Degraded {
			t.Errorf("%s role %q degraded %v", name, r.Role, r.Degraded)
		}
	}
	if r := raidByName(t, s, "md2"); r.Level != "raid5" || r.Pool != "vg1" || len(r.Members) != 4 || r.Members[0].Disk != "sata3" {
		t.Errorf("md2 = %+v", r)
	}

	a := s.Array
	if a.State != "STARTED" || a.Level != "mixed" || len(a.Pools) != 2 {
		t.Fatalf("array state %q level %q pools %d", a.State, a.Level, len(a.Pools))
	}
	if a.Pools[0].Name != "vg1" || a.Pools[0].Level != "raid5" || a.Pools[0].Layout != "md+lvm" || a.Pools[1].Level != "raid1" {
		t.Errorf("pools = %+v", a.Pools)
	}
	if a.ParityValid == nil || !*a.ParityValid || a.NumParityDisks == nil || *a.NumParityDisks != 1 || a.NumDisks != 6 || a.NumDataDisks != 5 {
		t.Errorf("parity valid %v disks %d/%d/%v", a.ParityValid, a.NumDisks, a.NumDataDisks, a.NumParityDisks)
	}
	if a.ParityCheckStatus != "" || a.ParityCheckProgress != nil {
		t.Errorf("idle array reports a parity check: %q", a.ParityCheckStatus)
	}

	want := map[string]string{"disk1": "sata1", "disk2": "sata2", "disk3": "sata3", "disk4": "sata4", "disk5": "nvme0n1", "disk6": "nvme1n1"}
	for name, dev := range want {
		d := diskByName(t, s, name)
		if d.Device != dev || d.Role != "data" || d.Status != "DISK_OK" {
			t.Errorf("%s = %s role %q status %q", name, d.Device, d.Role, d.Status)
		}
		if d.ReadBytes == 0 || d.Size == 0 {
			t.Errorf("%s has no counters or size", name)
		}
	}
	if d := diskByName(t, s, "disk1"); d.Transport != "sata" || d.Pool != "vg1" || d.Rotational == nil || !*d.Rotational {
		t.Errorf("disk1 transport %q pool %q rotational %v", d.Transport, d.Pool, d.Rotational)
	}
	if len(s.Disks) != 6 {
		t.Errorf("disks = %v (synoboot, iscsi, zram and loop are not disks)", diskNames(s))
	}

	var vol1 *Volume
	for i, v := range s.Volumes {
		if v.MountPoint == "/volume1" {
			vol1 = &s.Volumes[i]
		}
		if strings.HasPrefix(v.Source, "/dev/loop") {
			t.Errorf("loop mount listed: %s", v.MountPoint)
		}
	}
	if vol1 == nil || vol1.Source != "/dev/mapper/cachedev_1" || vol1.LVMGroup != "vg1" || vol1.Filesystem != "btrfs" || strings.Join(vol1.Arrays, ",") != "md2" {
		t.Errorf("/volume1 = %+v", vol1)
	}

	kinds := map[string]string{}
	speed := map[string]int{}
	for _, n := range s.Network {
		kinds[n.Name] = n.Kind
		speed[n.Name] = n.Speed
		if strings.HasPrefix(n.Name, "docker") && n.Name != "docker0" {
			t.Errorf("container veth %s listed", n.Name)
		}
	}
	if kinds["eth0"] != "physical" || kinds["ovs_eth0"] != "bridge" || kinds["lo"] != "loopback" {
		t.Errorf("nic kinds = %v", kinds)
	}
	if speed["eth0"] != 1000 || speed["ovs_eth0"] != 1000 || speed["eth1"] != 0 {
		t.Errorf("speeds = %v (ovs_eth0 takes eth0's; eth1 is down and reads 65535)", speed)
	}
}

// An F4-424 Pro on TOS 7 (captured, redacted): RAID 5 on four SATA disks (md0, vg0, /Volume1); md9 (system) and
// md8 (swap) live on the internal SSD, sdza.
func TestTerraMasterF4424(t *testing.T) {
	s := collectOnce(t, loadBundleFile(t, "terramaster-f4-424.txt"), nil)
	p := s.Platform
	if p.Platform != "terramaster" || p.Vendor != "TerraMaster" || p.Model != "F4-424 Pro" || p.OSName != "TOS" || p.OSVersion != "7.0.1341" {
		t.Fatalf("platform = %+v", p)
	}
	if s.System.Version != "7.0.1341" || s.System.OSDisplay != "TOS 7.0.1341" {
		t.Errorf("version %q display %q", s.System.Version, s.System.OSDisplay)
	}
	if raidByName(t, s, "md9").Role != "system" || raidByName(t, s, "md8").Role != "swap" || raidByName(t, s, "md0").Role != "data" {
		t.Error("md roles wrong")
	}
	a := s.Array
	if a.State != "STARTED" || a.Level != "raid5" || a.NumDisks != 4 || a.NumDataDisks != 3 || *a.NumParityDisks != 1 || !*a.ParityValid {
		t.Errorf("array = %+v", a)
	}
	for i, dev := range []string{"sda", "sdb", "sdc", "sdd"} {
		d := diskByName(t, s, "disk"+string(rune('1'+i)))
		if d.Device != dev || d.Model == "" {
			t.Errorf("disk%d = %s %q", i+1, d.Device, d.Model)
		}
	}
	if d := diskByName(t, s, "sdza"); d.Role != "system" || d.Transport != "nvme" {
		t.Errorf("sdza role %q transport %q (it's an NVMe drive under a SCSI-style name)", d.Role, d.Transport)
	}
	if s.System.CPUTemp == nil || len(s.Sensors.Temperatures) < 5 {
		t.Errorf("temps %v %d", s.System.CPUTemp, len(s.Sensors.Temperatures))
	}
}

// SHR on mixed disks: two md arrays (RAID 5 across four, RAID 1 across the two larger) joined by vg1.
const shrBundle = `=== f /proc/mdstat
Personalities : [raid1] [raid6] [raid5] [raid4]
md3 : active raid1 sata4p6[1] sata3p6[0]
      3906563648 blocks super 1.2 [2/2] [UU]

md2 : active raid5 sata1p5[0] sata4p5[3] sata3p5[2](F) sata2p5[1]
      5850870336 blocks super 1.2 level 5, 64k chunk, algorithm 2 [4/3] [UU_U]

md1 : active raid1 sata1p2[0] sata2p2[1] sata3p2[2] sata4p2[3]
      2097088 blocks [16/4] [UUUU____________]

md0 : active raid1 sata1p1[0] sata2p1[1] sata3p1[2] sata4p1[3]
      2490176 blocks [16/4] [UUUU____________]

unused devices: <none>
=== f /proc/swaps
Filename Type Size Used Priority
/dev/md1 partition 2097084 0 -1
=== f /proc/1/mountinfo
17 0 9:0 / / rw,noatime - ext4 /dev/md0 rw
46 17 0:41 /@syno /volume1 rw,nodev,relatime - btrfs /dev/mapper/cachedev_0 rw
=== f /proc/sys/kernel/syno_hw_version
DS918+
=== f /etc.defaults/VERSION
productversion="7.2.2"
buildnumber="72806"
smallfixnumber="0"
os_name="DSM"
=== f /sys/block/sata1/size
7814037168
=== f /sys/block/sata2/size
7814037168
=== f /sys/block/sata3/size
15628053168
=== f /sys/block/sata4/size
15628053168
=== d /sys/block/md2/holders/dm-0
=== d /sys/block/md3/holders/dm-0
=== d /sys/block/dm-0/slaves/md2
=== d /sys/block/dm-0/slaves/md3
=== f /sys/block/dm-0/dm/name
vg1-volume_1
=== f /sys/block/dm-0/dm/uuid
LVM-REDACTED1
=== d /sys/block/dm-1/slaves/dm-0
=== f /sys/block/dm-1/dm/name
cachedev_0
=== f /sys/block/dm-1/dm/uuid

=== f /sys/block/md2/md/degraded
1
=== f /sys/block/md2/md/sync_action
idle
`

func TestSHRDegraded(t *testing.T) {
	s := collectOnce(t, loadBundle(t, shrBundle), nil)
	a := s.Array
	if len(a.Pools) != 1 {
		t.Fatalf("pools = %+v", a.Pools)
	}
	pl := a.Pools[0]
	if pl.Name != "vg1" || pl.Level != "shr" || pl.LevelSource != "lvm" || strings.Join(pl.Arrays, ",") != "md2,md3" || strings.Join(pl.Levels, ",") != "raid5,raid1" {
		t.Errorf("pool = %+v", pl)
	}
	if !pl.Degraded || pl.State != "degraded" || pl.MissingDisks != 1 {
		t.Errorf("pool health = %+v", pl)
	}
	if a.State != "DEGRADED" || a.ParityValid == nil || *a.ParityValid || a.RedundancyValid == nil || *a.RedundancyValid {
		t.Errorf("array state %q parity %v redundancy %v", a.State, a.ParityValid, a.RedundancyValid)
	}
	if raidByName(t, s, "md0").Degraded || raidByName(t, s, "md1").Degraded {
		t.Error("DSM's 16-slot system arrays are not degraded")
	}
	if d := diskByName(t, s, "disk3"); d.Device != "sata3" || d.Status != "DISK_DSBL" {
		t.Errorf("disk3 = %s %s", d.Device, d.Status)
	}
	if d := diskByName(t, s, "disk5"); d.Status != "DISK_NP" || d.Pool != "vg1" {
		t.Errorf("missing slot = %+v", d)
	}
}

func TestPoolLevelOverride(t *testing.T) {
	p := loadBundleFile(t, "synology-ds920.txt")
	c := New(Config{Paths: p, Interval: 1, PlatformInterval: 1 << 62, PoolLevels: map[string]string{"vg1": "shr"}})
	c.Prime()
	pl := c.Snapshot().Array.Pools[0]
	if pl.Level != "shr" || pl.LevelSource != "POOL_LEVELS" {
		t.Errorf("pool = %s %s", pl.Level, pl.LevelSource)
	}
}

func TestDiskTakesSMART(t *testing.T) {
	var ata SMART
	ata, err := ParseSmartctl("/dev/sata1", readFixture(t, "smartctl", "ata-passed.json"), 0)
	must(t, err)
	s := collectOnce(t, loadBundleFile(t, "synology-ds920.txt"), map[string]SMART{"sata1": ata})
	d := diskByName(t, s, "disk1")
	if d.SMARTStatus != "PASSED" || d.Temperature == nil || *d.Temperature != 28 || d.SpinState != "active" || d.PowerOnHours != 54195 {
		t.Errorf("disk1 smart = %s temp %v spin %s hours %d", d.SMARTStatus, d.Temperature, d.SpinState, d.PowerOnHours)
	}
	if d.ID != "WDC_WD30EFRX-68EUZN0_SERIAL1" || len(d.SMARTAttributes) == 0 {
		t.Errorf("id %q attrs %d", d.ID, len(d.SMARTAttributes))
	}
	if d2 := diskByName(t, s, "disk2"); d2.SMARTStatus != "UNKNOWN" || d2.Temperature != nil {
		t.Errorf("disk2 without SMART = %s %v", d2.SMARTStatus, d2.Temperature)
	}
}

// The fields the Unraid plugin's connector reads (InfoPanel's plugins/unraid/connector.js) are present with the
// types it expects.
func TestUnraidPluginFields(t *testing.T) {
	s := collectOnce(t, loadBundleFile(t, "terramaster-f4-424.txt"), nil)
	check := func(name string, v any, keys ...string) {
		b, _ := json.Marshal(v)
		var m map[string]any
		must(t, json.Unmarshal(b, &m))
		for _, k := range keys {
			if _, ok := m[k]; !ok {
				t.Errorf("%s lacks %s", name, k)
			}
		}
	}
	check("system", s.System, "hostname", "version", "cpu_usage_percent", "ram_usage_percent", "cpu_temp_celsius", "uptime_seconds")
	check("array", s.Array, "state", "used_percent", "free_bytes", "total_bytes", "parity_valid", "num_data_disks", "num_parity_disks")
	check("disk", s.Disks[0], "name", "model", "device", "role", "status", "temperature_celsius", "smart_status", "smart_errors", "spin_state", "read_bytes", "write_bytes", "timestamp", "id")
	check("network", s.Network[0], "name", "ip_address", "rx_bytes_per_sec", "tx_bytes_per_sec", "errors_received", "errors_sent")
}
