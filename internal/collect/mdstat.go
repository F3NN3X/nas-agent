package collect

import (
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/F3NN3X/nas-agent/internal/host"
)

// MDArray is one Linux software RAID array, from /proc/mdstat with /sys/block/mdN/md where the kernel has it.
type MDArray struct {
	Name          string     `json:"name"`
	State         string     `json:"state"` // active, inactive
	ArrayState    string     `json:"array_state,omitempty"`
	ReadOnly      bool       `json:"read_only,omitempty"`
	Level         string     `json:"level"` // raid0, raid1, raid5, raid6, raid10, raidF1, linear
	Members       []MDMember `json:"members"`
	RaidDisks     int        `json:"raid_disks,omitempty"`
	ActiveDisks   int        `json:"active_disks,omitempty"`
	StatusMap     string     `json:"status_map,omitempty"` // UUU_ : U in sync, _ missing or failed
	SizeBytes     uint64     `json:"size_bytes"`
	Degraded      bool       `json:"degraded"`
	MissingDisks  int        `json:"missing_disks,omitempty"`
	SyncAction    string     `json:"sync_action,omitempty"` // resync, recovery, check, repair, reshape
	SyncProgress  *float64   `json:"sync_progress_percent,omitempty"`
	SyncFinishMin *float64   `json:"sync_finish_minutes,omitempty"`
	SyncSpeedKBs  *float64   `json:"sync_speed_kb_per_sec,omitempty"`
	SyncPending   string     `json:"sync_pending,omitempty"` // DELAYED, PENDING
	MismatchCount *int64     `json:"mismatch_count,omitempty"`
	ChunkKB       int        `json:"chunk_kb,omitempty"`
	Personalities []string   `json:"-"`
}

// MDMember is one device (usually a partition) of an array.
type MDMember struct {
	Device      string `json:"device"` // sata1p5, sda5, nvme0n1p1
	Disk        string `json:"disk"`   // the whole disk: sata1, sda, nvme0n1
	Slot        int    `json:"slot"`
	State       string `json:"state"` // in_sync, faulty, spare, rebuilding, write_mostly, replacement
	Faulty      bool   `json:"faulty,omitempty"`
	Spare       bool   `json:"spare,omitempty"`
	WriteMostly bool   `json:"write_mostly,omitempty"`
	Replacement bool   `json:"replacement,omitempty"`
}

var (
	reMDHead     = regexp.MustCompile(`^(md\w+)\s*:\s*(\S+)\s*(.*)$`)
	reMember     = regexp.MustCompile(`^([\w.\-]+)\[(\d+)\]((?:\([A-Za-z]\))*)$`)
	reCounts     = regexp.MustCompile(`\[(\d+)/(\d+)\]\s*\[([U_]+)\]`)
	reBlocks     = regexp.MustCompile(`^(\d+)\s+blocks`)
	reChunk      = regexp.MustCompile(`(\d+)k chunk`)
	reProgress   = regexp.MustCompile(`(resync|recovery|check|repair|reshape)\s*=\s*([\d.]+)%`)
	reFinish     = regexp.MustCompile(`finish=([\d.]+)min`)
	reSpeed      = regexp.MustCompile(`speed=([\d.]+)K/sec`)
	rePending    = regexp.MustCompile(`(resync|recovery|check|repair|reshape)\s*=\s*(DELAYED|PENDING)`)
	rePartition1 = regexp.MustCompile(`^((?:nvme\d+n\d+)|(?:sata\d+)|(?:mmcblk\d+)|(?:sas\d+)|(?:usb\d+)|(?:loop\d+))p\d+$`)
	rePartition2 = regexp.MustCompile(`^((?:sd|hd|vd|xvd)[a-z]+)\d+$`)
)

// DiskOf names the whole disk a partition belongs to: sata1p5 -> sata1, sda5 -> sda, nvme0n1p1 -> nvme0n1.
func DiskOf(dev string) string {
	if m := rePartition1.FindStringSubmatch(dev); m != nil {
		return m[1]
	}
	if m := rePartition2.FindStringSubmatch(dev); m != nil {
		return m[1]
	}
	return dev
}

// ParseMDStat parses /proc/mdstat.
func ParseMDStat(text string) []MDArray {
	var out []MDArray
	var personalities []string
	var cur *MDArray
	flush := func() {
		if cur != nil {
			finishArray(cur)
			out = append(out, *cur)
			cur = nil
		}
	}
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "Personalities") {
			for _, f := range strings.Fields(line) {
				if strings.HasPrefix(f, "[") {
					personalities = append(personalities, strings.Trim(f, "[]"))
				}
			}
			continue
		}
		if strings.HasPrefix(line, "unused devices") {
			flush()
			continue
		}
		if m := reMDHead.FindStringSubmatch(line); m != nil && !strings.HasPrefix(raw, " ") && !strings.HasPrefix(raw, "\t") {
			flush()
			cur = &MDArray{Name: m[1], State: m[2], Personalities: personalities}
			rest := strings.Fields(m[3])
			for len(rest) > 0 && strings.HasPrefix(rest[0], "(") {
				if strings.Contains(rest[0], "read-only") {
					cur.ReadOnly = true
				}
				rest = rest[1:]
			}
			if cur.State == "active" && len(rest) > 0 && !reMember.MatchString(rest[0]) {
				cur.Level = rest[0]
				rest = rest[1:]
			}
			for _, f := range rest {
				mm := reMember.FindStringSubmatch(f)
				if mm == nil {
					continue
				}
				slot, _ := strconv.Atoi(mm[2])
				mem := MDMember{Device: mm[1], Disk: DiskOf(mm[1]), Slot: slot, State: "in_sync"}
				flags := mm[3]
				if strings.Contains(flags, "(F)") {
					mem.Faulty, mem.State = true, "faulty"
				}
				if strings.Contains(flags, "(S)") {
					mem.Spare, mem.State = true, "spare"
				}
				if strings.Contains(flags, "(W)") {
					mem.WriteMostly = true
					if mem.State == "in_sync" {
						mem.State = "write_mostly"
					}
				}
				if strings.Contains(flags, "(R)") {
					mem.Replacement, mem.State = true, "replacement"
				}
				cur.Members = append(cur.Members, mem)
			}
			continue
		}
		if cur == nil || line == "" {
			continue
		}
		if m := reBlocks.FindStringSubmatch(line); m != nil {
			if v, err := strconv.ParseUint(m[1], 10, 64); err == nil {
				cur.SizeBytes = v * 1024
			}
		}
		if m := reCounts.FindStringSubmatch(line); m != nil {
			cur.RaidDisks, _ = strconv.Atoi(m[1])
			cur.ActiveDisks, _ = strconv.Atoi(m[2])
			cur.StatusMap = m[3]
		}
		if m := reChunk.FindStringSubmatch(line); m != nil && cur.ChunkKB == 0 {
			cur.ChunkKB, _ = strconv.Atoi(m[1])
		}
		if m := reProgress.FindStringSubmatch(line); m != nil {
			cur.SyncAction = m[1]
			if v, err := strconv.ParseFloat(m[2], 64); err == nil {
				cur.SyncProgress = &v
			}
			if f := reFinish.FindStringSubmatch(line); f != nil {
				if v, err := strconv.ParseFloat(f[1], 64); err == nil {
					cur.SyncFinishMin = &v
				}
			}
			if s := reSpeed.FindStringSubmatch(line); s != nil {
				if v, err := strconv.ParseFloat(s[1], 64); err == nil {
					cur.SyncSpeedKBs = &v
				}
			}
		}
		if m := rePending.FindStringSubmatch(line); m != nil {
			cur.SyncAction, cur.SyncPending = m[1], m[2]
		}
	}
	flush()
	return out
}

func finishArray(a *MDArray) {
	sort.Slice(a.Members, func(i, j int) bool { return a.Members[i].Slot < a.Members[j].Slot })
	if a.Level == "" && a.State == "active" {
		a.Level = "unknown"
	}
	if a.StatusMap != "" {
		a.MissingDisks = strings.Count(a.StatusMap, "_")
	} else if a.RaidDisks > a.ActiveDisks {
		a.MissingDisks = a.RaidDisks - a.ActiveDisks
	}
	// mdstat's [n] is the device's number in the superblock, not its slot: a replacement disk being rebuilt gets a
	// number at or past raid_disks and shows no flag. Mark it.
	if a.SyncAction == "recovery" && a.RaidDisks > 0 {
		for i := range a.Members {
			m := &a.Members[i]
			if m.State == "in_sync" && m.Slot >= a.RaidDisks {
				m.State = "rebuilding"
			}
		}
	}
	a.Degraded = a.State != "active" || a.MissingDisks > 0 || anyFaulty(a.Members)
}

func anyFaulty(ms []MDMember) bool {
	for _, m := range ms {
		if m.Faulty {
			return true
		}
	}
	return false
}

// EnrichFromSysfs adds what /sys/block/mdN/md knows: array_state, the current sync action and its progress (more exact
// than mdstat's), the degraded count and the mismatch count from the last check.
func EnrichFromSysfs(a *MDArray, sys string) {
	dir := filepath.Join(sys, "block", a.Name, "md")
	if !host.Exists(dir) {
		return
	}
	if s, err := host.ReadString(filepath.Join(dir, "array_state")); err == nil {
		a.ArrayState = s
		if s == "readonly" || s == "read-auto" {
			a.ReadOnly = true
		}
	}
	if s, err := host.ReadString(filepath.Join(dir, "level")); err == nil && s != "" && (a.Level == "" || a.Level == "unknown") {
		a.Level = s
	}
	if n, ok := host.ReadInt(filepath.Join(dir, "mismatch_cnt")); ok {
		a.MismatchCount = &n
	}
	if n, ok := host.ReadInt(filepath.Join(dir, "degraded")); ok && n > 0 && a.MissingDisks == 0 {
		a.MissingDisks = int(n)
		a.Degraded = true
	}
	action, _ := host.ReadString(filepath.Join(dir, "sync_action"))
	if action != "" && action != "idle" && action != "frozen" {
		if action == "recover" {
			action = "recovery"
		}
		a.SyncAction = action
		if done, err := host.ReadString(filepath.Join(dir, "sync_completed")); err == nil {
			if x, y, ok := strings.Cut(done, "/"); ok {
				n, e1 := strconv.ParseFloat(strings.TrimSpace(x), 64)
				d, e2 := strconv.ParseFloat(strings.TrimSpace(y), 64)
				if e1 == nil && e2 == nil && d > 0 {
					p := float64(int(n/d*1000+0.5)) / 10
					a.SyncProgress = &p
				}
			}
		}
		if v, ok := host.ReadInt(filepath.Join(dir, "sync_speed")); ok {
			f := float64(v)
			a.SyncSpeedKBs = &f
		}
	} else if action == "idle" && a.SyncPending == "" {
		a.SyncAction, a.SyncProgress, a.SyncFinishMin, a.SyncSpeedKBs = "", nil, nil, nil
	}
}

// ParityDisks is how many members' worth of redundancy a level spends on parity, or -1 when the level has no parity
// (mirrors, stripes, linear).
func ParityDisks(level string) int {
	switch strings.ToLower(level) {
	case "raid4", "raid5", "raidf1":
		return 1
	case "raid6":
		return 2
	}
	return -1
}
