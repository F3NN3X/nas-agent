package collect

import (
	"sort"
	"strings"
	"time"
)

// classify says what each md array is for and groups the data arrays into pools.
//
//   - system: under the root filesystem (DSM's md0, across every disk)
//   - swap:   listed in /proc/swaps (DSM's md1)
//   - data:   under a share volume (/volumeN), or an LVM physical volume with no volume mounted
//   - cache:  an SSD-only array in the same stack as a hard-disk data array (Synology's SSD cache)
//   - other:  anything else
//
// A pool is the md arrays one LVM volume group joins (Synology SHR, TerraMaster TRAID: one md array per disk-size
// layer), or a single md array.
func classify(arrays []MDArray, vols []Volume, swaps map[string]bool, rotational map[string]bool, tree *BlockTree, platform string) ([]RAIDArray, []Pool) {
	role := map[string]string{}
	volsOf := map[string][]string{}
	for _, v := range vols {
		for _, a := range v.Arrays {
			switch v.Role {
			case "system":
				role[a] = "system"
			case "data":
				if role[a] != "system" {
					role[a] = "data"
				}
			}
			if v.Role != "other" {
				volsOf[a] = appendUnique(volsOf[a], v.MountPoint)
			}
		}
	}
	allSSD := func(a MDArray) bool {
		if len(a.Members) == 0 {
			return false
		}
		for _, m := range a.Members {
			if r, ok := rotational[m.Disk]; !ok || r {
				if !strings.HasPrefix(m.Disk, "nvme") {
					return false
				}
			}
		}
		return true
	}
	byName := map[string]MDArray{}
	for _, a := range arrays {
		byName[a.Name] = a
	}
	// SSD cache: in a volume's stack beside hard-disk arrays.
	for _, v := range vols {
		if v.Role != "data" || len(v.Arrays) < 2 {
			continue
		}
		var ssd, hdd []string
		for _, n := range v.Arrays {
			if a, ok := byName[n]; ok {
				if allSSD(a) {
					ssd = append(ssd, n)
				} else {
					hdd = append(hdd, n)
				}
			}
		}
		if len(ssd) > 0 && len(hdd) > 0 {
			for _, n := range ssd {
				role[n] = "cache"
			}
		}
	}
	vgOf := map[string]string{}
	for _, a := range arrays {
		for _, h := range tree.Holders(a.Name) {
			if vg := tree.VGOfHolder(h); vg != "" {
				vgOf[a.Name] = vg
				break
			}
		}
		if swaps[a.Name] {
			role[a.Name] = "swap"
		}
		if role[a.Name] == "" {
			if vgOf[a.Name] != "" {
				role[a.Name] = "data"
			} else {
				role[a.Name] = "other"
			}
		}
	}
	// A cache array shares the data volume's stack but not its volume group; keep it out of the pool.
	out := make([]RAIDArray, 0, len(arrays))
	groups := map[string][]MDArray{}
	var groupOrder []string
	for _, a := range arrays {
		r := RAIDArray{MDArray: a, Role: role[a.Name], LVMGroup: vgOf[a.Name], Volumes: volsOf[a.Name]}
		if r.Volumes == nil {
			r.Volumes = []string{}
		}
		if r.Role == "system" || r.Role == "swap" {
			// DSM reserves every bay's slot in its system arrays ([16/4] on a 4-bay unit): empty slots are by design.
			r.Degraded = anyFaulty(a.Members) || a.State != "active"
		}
		if r.Role == "data" {
			key := r.Name
			if r.LVMGroup != "" {
				key = r.LVMGroup
			}
			r.Pool = key
			if _, seen := groups[key]; !seen {
				groupOrder = append(groupOrder, key)
			}
			groups[key] = append(groups[key], a)
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return naturalLess(out[i].Name, out[j].Name) })

	var pools []Pool
	for _, key := range groupOrder {
		members := groups[key]
		pl := Pool{Name: key, Layout: "md", Arrays: []string{}, Levels: []string{}, Disks: []string{}, Volumes: []string{}}
		if vgOf[members[0].Name] != "" {
			pl.Layout = "md+lvm"
		}
		hasRaid6, parity := false, -1
		var mismatch int64
		hasMismatch := false
		for _, a := range members {
			pl.Arrays = append(pl.Arrays, a.Name)
			pl.Levels = appendUnique(pl.Levels, a.Level)
			pl.SizeBytes += a.SizeBytes
			for _, m := range a.Members {
				pl.Disks = appendUnique(pl.Disks, m.Disk)
			}
			if a.MissingDisks > pl.MissingDisks {
				pl.MissingDisks = a.MissingDisks
			}
			if a.Degraded {
				pl.Degraded = true
			}
			if a.Level == "raid6" {
				hasRaid6 = true
			}
			if pd := ParityDisks(a.Level); pd > parity {
				parity = pd
			}
			if a.MismatchCount != nil {
				hasMismatch = true
				mismatch += *a.MismatchCount
			}
			if a.SyncAction != "" && (pl.SyncAction == "" || pl.SyncProgress == nil && a.SyncProgress != nil) {
				pl.SyncAction, pl.SyncProgress, pl.SyncFinishMin = a.SyncAction, a.SyncProgress, a.SyncFinishMin
			}
			if a.State != "active" {
				pl.State = "inactive"
			}
			for _, v := range volsOf[a.Name] {
				pl.Volumes = appendUnique(pl.Volumes, v)
			}
		}
		sort.Slice(pl.Disks, func(i, j int) bool { return naturalLess(pl.Disks[i], pl.Disks[j]) })
		sort.Slice(members, func(i, j int) bool { return naturalLess(members[i].Name, members[j].Name) })
		pl.Arrays, pl.Levels = pl.Arrays[:0], pl.Levels[:0]
		for _, a := range members {
			pl.Arrays = append(pl.Arrays, a.Name)
			pl.Levels = appendUnique(pl.Levels, a.Level)
		}
		if parity > 0 {
			pd := parity
			pl.ParityDisks = &pd
		}
		if hasMismatch {
			m := mismatch
			pl.MismatchCount = &m
		}
		switch {
		case len(members) > 1 && pl.Layout == "md+lvm":
			// Several md arrays in one volume group: SHR or TRAID, one array per disk-size layer.
			pl.Level, pl.LevelSource = flexibleName(platform, hasRaid6), "lvm"
		case platform == "synology" && key == "vg1000":
			// DSM 6 named a single-volume SHR pool's group vg1000.
			pl.Level, pl.LevelSource = flexibleName(platform, hasRaid6), "lvm"
		default:
			// One md array: SHR on equal disks looks exactly like plain RAID here, so the md level is what's known.
			pl.Level, pl.LevelSource = members[0].Level, "md"
		}
		if pl.State == "" {
			switch {
			case pl.SyncAction == "recovery" || pl.SyncAction == "reshape":
				pl.State = "rebuilding"
			case pl.Degraded:
				pl.State = "degraded"
			case pl.SyncAction == "resync":
				pl.State = "resyncing"
			case pl.SyncAction == "check" || pl.SyncAction == "repair":
				pl.State = "checking"
			default:
				pl.State = "normal"
			}
		}
		for _, v := range vols {
			if !contains(pl.Volumes, v.MountPoint) {
				continue
			}
			if v.TotalBytes != nil {
				pl.TotalBytes += *v.TotalBytes
				pl.UsedBytes += *v.UsedBytes
				pl.FreeBytes += *v.FreeBytes
			}
		}
		pools = append(pools, pl)
	}
	return out, pools
}

func flexibleName(platform string, raid6 bool) string {
	name := "lvm"
	switch platform {
	case "synology":
		name = "shr"
	case "terramaster":
		name = "traid"
	}
	if raid6 && name != "lvm" {
		name += "2"
	}
	return name
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// buildArray sums the pools into the one array the Unraid agent's /array describes.
func buildArray(pools []Pool, vols []Volume, platform string, now time.Time) ArrayStatus {
	a := ArrayStatus{Timestamp: now, Pools: pools, Platform: platform, Level: "none"}
	if a.Pools == nil {
		a.Pools = []Pool{}
	}
	sampled := false
	if len(pools) == 0 {
		// No md pools (a plain Linux host, say): the share volumes alone.
		for _, v := range vols {
			if v.Role == "data" && v.TotalBytes != nil {
				a.TotalBytes += *v.TotalBytes
				a.UsedBytes += *v.UsedBytes
				a.FreeBytes += *v.FreeBytes
				sampled = true
			}
		}
		if sampled {
			a.State = "STARTED"
		} else {
			a.State = "STOPPED"
		}
	} else {
		inactive, degraded := 0, false
		levels := []string{}
		parity, parityPools := 0, 0
		parityOK := true
		redundant, redundantOK := false, true
		for _, p := range pools {
			levels = appendUnique(levels, p.Level)
			a.TotalBytes += p.TotalBytes
			a.UsedBytes += p.UsedBytes
			a.FreeBytes += p.FreeBytes
			if len(p.Volumes) > 0 {
				for _, v := range vols {
					if contains(p.Volumes, v.MountPoint) && v.TotalBytes != nil {
						sampled = true
					}
				}
			}
			a.NumDisks += len(p.Disks) + p.MissingDisks
			if p.State == "inactive" {
				inactive++
			}
			if p.Degraded {
				degraded = true
			}
			if p.ParityDisks != nil {
				parityPools++
				parity += *p.ParityDisks
				if p.Degraded || (p.SyncAction == "" && p.MismatchCount != nil && *p.MismatchCount > 0) {
					parityOK = false
				}
				if p.SyncAction != "" && a.ParityCheckStatus == "" {
					a.ParityCheckStatus, a.ParityCheckProgress = p.SyncAction, p.SyncProgress
				}
			}
			if hasRedundancy(p) {
				redundant = true
				if p.Degraded {
					redundantOK = false
				}
			}
			if p.SyncAction != "" && a.SyncAction == "" {
				a.SyncAction, a.SyncProgress = p.SyncAction, p.SyncProgress
			}
		}
		switch {
		case inactive == len(pools):
			a.State = "STOPPED"
		case degraded || inactive > 0:
			a.State = "DEGRADED"
		default:
			a.State = "STARTED"
		}
		a.Degraded = degraded || inactive > 0
		if len(levels) == 1 {
			a.Level = levels[0]
		} else {
			a.Level = "mixed"
		}
		if parityPools > 0 {
			a.NumParityDisks = &parity
			a.ParityValid = &parityOK
			a.NumDataDisks = a.NumDisks - parity
		} else {
			a.NumDataDisks = a.NumDisks
		}
		if redundant {
			a.RedundancyValid = &redundantOK
		}
	}
	if total := a.UsedBytes + a.FreeBytes; total > 0 {
		a.UsedPercent = round2(float64(a.UsedBytes) / float64(total) * 100)
	}
	if sampled {
		t := now
		a.CapacitySampledAt = &t
	}
	return a
}

func hasRedundancy(p Pool) bool {
	for _, l := range p.Levels {
		switch l {
		case "raid1", "raid4", "raid5", "raid6", "raid10", "raidF1":
			return len(p.Disks) > 1 || p.MissingDisks > 0
		}
	}
	return false
}
