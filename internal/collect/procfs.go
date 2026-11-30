package collect

import (
	"strconv"
	"strings"
)

// DiskStat is one line of /proc/diskstats. Sectors are always 512 bytes there, whatever the disk's sector size.
type DiskStat struct {
	Name         string
	ReadOps      uint64
	ReadSectors  uint64
	WriteOps     uint64
	WriteSectors uint64
	IOTicksMs    uint64
	InFlight     uint64
}

// ParseDiskstats parses /proc/diskstats (14 fields on old kernels, 18 or 20 on newer ones).
func ParseDiskstats(text string) map[string]DiskStat {
	out := map[string]DiskStat{}
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) < 14 {
			continue
		}
		n := func(i int) uint64 { v, _ := strconv.ParseUint(f[i], 10, 64); return v }
		out[f[2]] = DiskStat{Name: f[2], ReadOps: n(3), ReadSectors: n(5), WriteOps: n(7), WriteSectors: n(9), InFlight: n(11), IOTicksMs: n(12)}
	}
	return out
}

// CPUTimes is one cpu line of /proc/stat, in clock ticks.
type CPUTimes struct {
	Busy, Total uint64
}

// ParseStat parses the cpu lines of /proc/stat: "cpu" (all) and "cpuN".
func ParseStat(text string) (all CPUTimes, cores map[string]CPUTimes) {
	cores = map[string]CPUTimes{}
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || !strings.HasPrefix(f[0], "cpu") {
			continue
		}
		var total, idle uint64
		for i, s := range f[1:] {
			v, _ := strconv.ParseUint(s, 10, 64)
			// guest and guest_nice (fields 9 and 10) are already counted in user and nice.
			if i >= 8 {
				break
			}
			total += v
			if i == 3 || i == 4 { // idle, iowait
				idle += v
			}
		}
		t := CPUTimes{Busy: total - idle, Total: total}
		if f[0] == "cpu" {
			all = t
		} else {
			cores[f[0]] = t
		}
	}
	return all, cores
}

// Usage is the busy share between two readings, in percent.
func Usage(prev, cur CPUTimes) (float64, bool) {
	if cur.Total <= prev.Total || cur.Busy < prev.Busy {
		return 0, false
	}
	return round1(float64(cur.Busy-prev.Busy) / float64(cur.Total-prev.Total) * 100), true
}

// ParseMeminfo parses /proc/meminfo into bytes.
func ParseMeminfo(text string) map[string]uint64 {
	out := map[string]uint64{}
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		f := strings.Fields(v)
		if len(f) == 0 {
			continue
		}
		n, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil {
			continue
		}
		if len(f) > 1 && f[1] == "kB" {
			n *= 1024
		}
		out[strings.TrimSpace(k)] = n
	}
	return out
}

// Memory is the RAM and swap picture, worked out the way free(1) does.
type Memory struct {
	Total, Used, Free, Available, Buffers, Cached uint64
	UsedPercent                                   float64
	SwapTotal, SwapUsed, SwapFree                 uint64
	SwapPercent                                   float64
}

// MemoryFrom works out used memory as total minus available (kernels before 3.14 lack MemAvailable: then total minus
// free, buffers and page cache).
func MemoryFrom(m map[string]uint64) Memory {
	r := Memory{Total: m["MemTotal"], Free: m["MemFree"], Buffers: m["Buffers"], Cached: m["Cached"] + m["SReclaimable"]}
	if avail, ok := m["MemAvailable"]; ok {
		r.Available = avail
	} else {
		r.Available = r.Free + r.Buffers + r.Cached
	}
	if r.Total >= r.Available {
		r.Used = r.Total - r.Available
	}
	if r.Total > 0 {
		r.UsedPercent = round1(float64(r.Used) / float64(r.Total) * 100)
	}
	r.SwapTotal, r.SwapFree = m["SwapTotal"], m["SwapFree"]
	if r.SwapTotal >= r.SwapFree {
		r.SwapUsed = r.SwapTotal - r.SwapFree
	}
	if r.SwapTotal > 0 {
		r.SwapPercent = round1(float64(r.SwapUsed) / float64(r.SwapTotal) * 100)
	}
	return r
}

// ParseLoadavg parses /proc/loadavg.
func ParseLoadavg(text string) (l1, l5, l15 float64, ok bool) {
	f := strings.Fields(text)
	if len(f) < 3 {
		return 0, 0, 0, false
	}
	var e1, e2, e3 error
	l1, e1 = strconv.ParseFloat(f[0], 64)
	l5, e2 = strconv.ParseFloat(f[1], 64)
	l15, e3 = strconv.ParseFloat(f[2], 64)
	return l1, l5, l15, e1 == nil && e2 == nil && e3 == nil
}

// ParseUptime parses /proc/uptime into whole seconds.
func ParseUptime(text string) (int64, bool) {
	f := strings.Fields(text)
	if len(f) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(f[0], 64)
	return int64(v), err == nil
}

// NetDev is one interface's counters from /proc/net/dev.
type NetDev struct {
	Name                               string
	RxBytes, RxPackets, RxErrs, RxDrop uint64
	TxBytes, TxPackets, TxErrs, TxDrop uint64
}

// ParseNetDev parses /proc/net/dev.
func ParseNetDev(text string) map[string]NetDev {
	out := map[string]NetDev{}
	for _, line := range strings.Split(text, "\n") {
		name, rest, ok := strings.Cut(line, ":")
		if !ok || strings.Contains(name, "|") {
			continue
		}
		f := strings.Fields(rest)
		if len(f) < 16 {
			continue
		}
		n := func(i int) uint64 { v, _ := strconv.ParseUint(f[i], 10, 64); return v }
		name = strings.TrimSpace(name)
		out[name] = NetDev{Name: name, RxBytes: n(0), RxPackets: n(1), RxErrs: n(2), RxDrop: n(3), TxBytes: n(8), TxPackets: n(9), TxErrs: n(10), TxDrop: n(11)}
	}
	return out
}

// CPUInfo is what /proc/cpuinfo says about the processor.
type CPUInfo struct {
	Model   string
	Cores   int
	Threads int
	MHz     float64
}

// ParseCPUInfo parses /proc/cpuinfo, on x86 (model name, physical id, core id) and on ARM (Hardware, CPU part, or
// just the processor count).
func ParseCPUInfo(text string) CPUInfo {
	var r CPUInfo
	cores := map[string]bool{}
	var mhzSum float64
	var mhzN int
	var hardware, processorName string
	physID := ""
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "processor":
			r.Threads++
			physID = ""
		case "model name":
			if r.Model == "" {
				r.Model = v
			}
		case "Hardware":
			hardware = v
		case "Processor":
			processorName = v
		case "physical id":
			physID = v
		case "core id":
			cores[physID+"/"+v] = true
		case "cpu MHz":
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				mhzSum += f
				mhzN++
			}
		}
	}
	if r.Model == "" {
		r.Model = processorName
	}
	if r.Model == "" {
		r.Model = hardware
	}
	r.Cores = len(cores)
	if r.Cores == 0 {
		r.Cores = r.Threads
	}
	if mhzN > 0 {
		r.MHz = round1(mhzSum / float64(mhzN))
	}
	return r
}

func round1(v float64) float64 {
	if v < 0 {
		return -float64(int64(-v*10+0.5)) / 10
	}
	return float64(int64(v*10+0.5)) / 10
}

func round2(v float64) float64 {
	if v < 0 {
		return -float64(int64(-v*100+0.5)) / 100
	}
	return float64(int64(v*100+0.5)) / 100
}
