package collect

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/F3NN3X/nas-agent/internal/host"
)

// Config is how the collector runs.
type Config struct {
	Paths            host.Paths
	Interval         time.Duration // CPU, memory, disks I/O, RAID, volumes, sensors, network
	DockerInterval   time.Duration
	SmartInterval    time.Duration
	PlatformInterval time.Duration
	DockerSocket     string // empty: no Docker
	Smart            SmartRunner
	SmartEnabled     bool
	Overrides        Overrides
	PoolLevels       map[string]string // pool name -> level, for what md can't show (a one-array SHR)
	Version          string
	Logger           *slog.Logger
}

// Snapshot is everything the API serves, from the last collection. It is never modified once published.
type Snapshot struct {
	At       time.Time
	System   SystemInfo
	Array    ArrayStatus
	Disks    []DiskInfo
	Network  []NetworkInfo
	RAID     []RAIDArray
	Volumes  []Volume
	Sensors  Sensors
	DiskIO   []DiskIO
	CPU      CPUDetail
	Memory   MemoryDetail
	Platform Platform
	Docker   []Container
	SMART    []SMART
	Sources  map[string]SourceStatus
}

// Collector reads the host on a short interval and keeps the latest Snapshot, so requests only copy it out.
type Collector struct {
	cfg  Config
	log  *slog.Logger
	snap atomic.Pointer[Snapshot]

	mu         sync.Mutex
	prevCPU    CPUTimes
	prevCores  map[string]CPUTimes
	prevDisk   map[string]DiskStat
	prevDiskAt time.Time
	prevNet    map[string]NetDev
	prevNetAt  time.Time
	platform   Platform
	platformAt time.Time
	smart      map[string]SMART
	smartErr   map[string]string
	smartAt    time.Time
	smartOK    bool
	docker     []Container
	dockerSt   SourceStatus
	diskNames  []string
	dockerCli  *Docker
}

// New makes a collector.
func New(cfg Config) *Collector {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	c := &Collector{cfg: cfg, log: cfg.Logger, prevCores: map[string]CPUTimes{}, smart: map[string]SMART{}, smartErr: map[string]string{}}
	if cfg.DockerSocket != "" {
		c.dockerCli = NewDocker(cfg.DockerSocket)
	}
	return c
}

// Snapshot returns the latest collection (nil before the first).
func (c *Collector) Snapshot() *Snapshot { return c.snap.Load() }

// Run collects until the context ends. The first snapshot is ready before it returns from priming.
func (c *Collector) Run(ctx context.Context) {
	c.collect()
	select {
	case <-ctx.Done():
		return
	case <-time.After(time.Second):
	}
	c.collect() // CPU and rates need two readings
	if c.dockerCli != nil {
		go c.loop(ctx, c.cfg.DockerInterval, c.collectDocker)
	}
	if c.cfg.SmartEnabled {
		go c.loop(ctx, c.cfg.SmartInterval, c.collectSmart)
	}
	c.loop(ctx, c.cfg.Interval, c.collect)
}

// Prime runs one collection synchronously (for tests and the first answer).
func (c *Collector) Prime() { c.collect() }

func (c *Collector) loop(ctx context.Context, every time.Duration, f func()) {
	f()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			f()
		}
	}
}

func (c *Collector) collectDocker() {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	list, err := c.dockerCli.List(ctx)
	now := time.Now().UTC()
	c.mu.Lock()
	if err != nil {
		if c.dockerSt.OK || c.dockerSt.Error == "" {
			c.log.Warn("docker unavailable", "error", err.Error())
		}
		c.dockerSt = SourceStatus{OK: false, Error: err.Error(), UpdatedAt: c.dockerSt.UpdatedAt}
	} else {
		c.docker = list
		c.dockerSt = SourceStatus{OK: true, UpdatedAt: &now}
	}
	c.mu.Unlock()
	c.republish(func(s *Snapshot) {
		c.mu.Lock()
		s.Docker = c.docker
		s.Sources["docker"] = c.dockerSt
		c.mu.Unlock()
	})
}

func (c *Collector) collectSmart() {
	c.mu.Lock()
	names := append([]string(nil), c.diskNames...)
	c.mu.Unlock()
	results := map[string]SMART{}
	errs := map[string]string{}
	for _, d := range names {
		devType := ""
		if !strings.HasPrefix(d, "nvme") && transportOf(c.cfg.Paths.Sys, d) == "nvme" {
			devType = "nvme"
		}
		s, err := c.cfg.Smart.Run(context.Background(), filepath.Join(c.cfg.Paths.Dev, d), devType)
		if err != nil {
			errs[d] = err.Error()
			continue
		}
		results[d] = s
	}
	c.mu.Lock()
	for d, s := range results {
		// A sleeping disk keeps its last full reading, marked as asleep now.
		if s.Standby && s.Passed == nil {
			if old, ok := c.smart[d]; ok && !old.Standby {
				old.Standby, old.Temperature, old.PowerMode = true, nil, "STANDBY"
				s = old
			}
		}
		c.smart[d] = s
		delete(c.smartErr, d)
	}
	for d, e := range errs {
		if _, had := c.smartErr[d]; !had {
			c.log.Info("smart unavailable for disk", "disk", d, "error", e)
		}
		c.smartErr[d] = e
	}
	c.smartAt = time.Now().UTC()
	c.smartOK = len(results) > 0 || len(names) == 0
	c.mu.Unlock()
	c.collect()
}

func (c *Collector) republish(f func(*Snapshot)) {
	old := c.snap.Load()
	if old == nil {
		return
	}
	cp := *old
	cp.Sources = map[string]SourceStatus{}
	for k, v := range old.Sources {
		cp.Sources[k] = v
	}
	f(&cp)
	c.snap.Store(&cp)
}

var reWholeDisk = regexp.MustCompile(`^(sd[a-z]+|sata\d+|sas\d+|nvme\d+n\d+|hd[a-z]+|vd[a-z]+|xvd[a-z]+|mmcblk\d+|usb\d+)$`)

func (c *Collector) collect() {
	p := c.cfg.Paths
	now := time.Now().UTC()
	src := map[string]SourceStatus{}
	ok := func(name string) { src[name] = SourceStatus{OK: true, UpdatedAt: &now} }
	fail := func(name string, err error) {
		src[name] = SourceStatus{OK: false, Error: err.Error()}
	}
	read := func(rel string) (string, error) {
		b, err := os.ReadFile(filepath.Join(p.Proc, rel))
		return string(b), err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.platformAt.IsZero() || now.Sub(c.platformAt) > c.cfg.PlatformInterval {
		c.platform = DetectPlatform(p, c.cfg.Overrides)
		c.platformAt = now
		ok("platform")
	} else {
		src["platform"] = SourceStatus{OK: true, UpdatedAt: &c.platformAt}
	}
	plat := c.platform

	// CPU
	var usage float64
	perCore := map[string]float64{}
	var cores []CoreUsage
	if text, err := read("stat"); err == nil {
		all, cs := ParseStat(text)
		if u, good := Usage(c.prevCPU, all); good {
			usage = u
		}
		names := make([]string, 0, len(cs))
		for n := range cs {
			names = append(names, n)
		}
		sort.Slice(names, func(i, j int) bool { return naturalLess(names[i], names[j]) })
		for _, n := range names {
			u, _ := Usage(c.prevCores[n], cs[n])
			perCore[n] = u
			cores = append(cores, CoreUsage{CPU: n, Usage: u})
		}
		c.prevCPU, c.prevCores = all, cs
		ok("cpu")
	} else {
		fail("cpu", err)
	}
	cpuText, _ := read("cpuinfo")
	ci := ParseCPUInfo(cpuText)

	var mem Memory
	if text, err := read("meminfo"); err == nil {
		mem = MemoryFrom(ParseMeminfo(text))
		ok("memory")
	} else {
		fail("memory", err)
	}
	var load [3]float64
	if text, err := read("loadavg"); err == nil {
		load[0], load[1], load[2], _ = ParseLoadavg(text)
	}
	var uptime int64
	if text, err := read("uptime"); err == nil {
		uptime, _ = ParseUptime(text)
	}

	sensors := ReadSensors(p.Sys)
	ok("sensors")

	// Disk I/O
	var stats map[string]DiskStat
	if text, err := read("diskstats"); err == nil {
		stats = ParseDiskstats(text)
		ok("diskstats")
	} else {
		fail("diskstats", err)
		stats = map[string]DiskStat{}
	}
	dt := now.Sub(c.prevDiskAt).Seconds()
	rate := func(name string) (r, w, ro, wo, util float64) {
		cur, a := stats[name]
		old, b := c.prevDisk[name]
		if !a || !b || dt <= 0 || cur.ReadSectors < old.ReadSectors || cur.WriteSectors < old.WriteSectors {
			return
		}
		r = round1(float64(cur.ReadSectors-old.ReadSectors) * 512 / dt)
		w = round1(float64(cur.WriteSectors-old.WriteSectors) * 512 / dt)
		ro = round2(float64(cur.ReadOps-old.ReadOps) / dt)
		wo = round2(float64(cur.WriteOps-old.WriteOps) / dt)
		if cur.IOTicksMs >= old.IOTicksMs {
			util = round1(float64(cur.IOTicksMs-old.IOTicksMs) / (dt * 1000) * 100)
			if util > 100 {
				util = 100
			}
		}
		return
	}

	// RAID and volumes
	var arrays []MDArray
	if text, err := read("mdstat"); err == nil {
		arrays = ParseMDStat(text)
		for i := range arrays {
			EnrichFromSysfs(&arrays[i], p.Sys)
		}
		ok("mdstat")
	} else if os.IsNotExist(err) {
		ok("mdstat") // no md driver: no arrays
	} else {
		fail("mdstat", err)
	}
	tree := NewBlockTree(p.Sys)
	var vols []Volume
	mi, err := read("1/mountinfo")
	if err != nil {
		mi, err = read("self/mountinfo")
	}
	if err == nil {
		vols = Volumes(ParseMountinfo(mi), tree)
		for i := range vols {
			if plat.Platform != "linux" && vols[i].Role == "data" && !reNASVolume.MatchString(vols[i].MountPoint) {
				vols[i].Role = "other" // on a NAS only /volumeN is a share volume; /mnt/* is the OS's own
			}
			if vols[i].Role != "other" {
				Statfs(&vols[i], p)
			}
		}
		ok("mounts")
	} else {
		fail("mounts", err)
	}
	swaps := map[string]bool{}
	if text, err := read("swaps"); err == nil {
		for _, line := range strings.Split(text, "\n")[1:] {
			if f := strings.Fields(line); len(f) > 0 {
				swaps[filepath.Base(f[0])] = true
			}
		}
	}

	// Whole disks
	entries, _ := os.ReadDir(filepath.Join(p.Sys, "block"))
	var diskNames []string
	for _, e := range entries {
		n := e.Name()
		if !reWholeDisk.MatchString(n) {
			continue
		}
		if sz, ok := host.ReadInt(filepath.Join(p.Sys, "block", n, "size")); !ok || sz == 0 {
			continue
		}
		diskNames = append(diskNames, n)
	}
	sort.Slice(diskNames, func(i, j int) bool { return naturalLess(diskNames[i], diskNames[j]) })
	c.diskNames = diskNames
	rotational := map[string]bool{}
	for _, d := range diskNames {
		if v, ok := host.ReadInt(filepath.Join(p.Sys, "block", d, "queue", "rotational")); ok {
			rotational[d] = v == 1
		}
	}

	raid, pools := classify(arrays, vols, swaps, rotational, tree, plat.Platform)
	for i := range pools {
		if lvl, ok := c.cfg.PoolLevels[pools[i].Name]; ok {
			pools[i].Level = lvl
			pools[i].LevelSource = "POOL_LEVELS"
		}
	}

	// Disk I/O list
	var diskio []DiskIO
	ioNames := make([]string, 0, len(stats))
	for n := range stats {
		if reWholeDisk.MatchString(n) || strings.HasPrefix(n, "md") || strings.HasPrefix(n, "dm-") {
			ioNames = append(ioNames, n)
		}
	}
	sort.Slice(ioNames, func(i, j int) bool { return naturalLess(ioNames[i], ioNames[j]) })
	for _, n := range ioNames {
		s := stats[n]
		r, w, ro, wo, u := rate(n)
		kind := "disk"
		if strings.HasPrefix(n, "md") {
			kind = "md"
		} else if strings.HasPrefix(n, "dm-") {
			kind = "dm"
		}
		diskio = append(diskio, DiskIO{Device: n, ReadBytes: s.ReadSectors * 512, WriteBytes: s.WriteSectors * 512, ReadOps: s.ReadOps, WriteOps: s.WriteOps,
			ReadBytesPerSec: r, WriteBytesPerSec: w, ReadOpsPerSec: ro, WriteOpsPerSec: wo, IOUtilization: u, InFlight: s.InFlight, Kind: kind})
	}

	disks := c.buildDisks(diskNames, raid, pools, vols, stats, rate, rotational, now)

	// Network
	var nics []NetworkInfo
	if text, err := host.ReadString(p.ProcNet("dev")); err == nil {
		devs := ParseNetDev(text)
		ndt := now.Sub(c.prevNetAt).Seconds()
		macs := map[string]string{}
		infos := map[string]NICInfo{}
		for n := range devs {
			infos[n] = ReadNIC(p.Sys, n)
			macs[n] = infos[n].MAC
		}
		ips := LocalIPv4(p, macs)
		for n, d := range devs {
			if reVeth.MatchString(n) {
				continue // a container's end of a veth pair
			}
			inf := infos[n]
			ni := NetworkInfo{Name: n, MACAddress: inf.MAC, IPAddress: ips[n], Speed: inf.SpeedMbps, State: inf.State,
				BytesReceived: d.RxBytes, BytesSent: d.TxBytes, PacketsReceived: d.RxPackets, PacketsSent: d.TxPackets,
				ErrorsReceived: d.RxErrs, ErrorsSent: d.TxErrs, DropsReceived: d.RxDrop, DropsSent: d.TxDrop,
				Duplex: inf.Duplex, LinkDetected: inf.Carrier, MTU: inf.MTU, Timestamp: now, Kind: inf.Kind, Physical: inf.Kind == "physical"}
			if ni.State == "" {
				ni.State = "unknown"
			}
			if old, had := c.prevNet[n]; had && ndt > 0 && d.RxBytes >= old.RxBytes && d.TxBytes >= old.TxBytes {
				ni.RxBytesPerSec = round1(float64(d.RxBytes-old.RxBytes) / ndt)
				ni.TxBytesPerSec = round1(float64(d.TxBytes-old.TxBytes) / ndt)
			}
			nics = append(nics, ni)
		}
		sort.Slice(nics, func(i, j int) bool { return naturalLess(nics[i].Name, nics[j].Name) })
		// DSM's Open vSwitch bridge ovs_ethN carries ethN's address but reports no speed: give it the port's.
		for i := range nics {
			if port, ok := strings.CutPrefix(nics[i].Name, "ovs_"); ok && nics[i].Speed == 0 {
				for _, o := range nics {
					if o.Name == port {
						nics[i].Speed = o.Speed
					}
				}
			}
		}
		c.prevNet, c.prevNetAt = devs, now
		ok("network")
	} else {
		fail("network", err)
	}

	c.prevDisk, c.prevDiskAt = stats, now

	cpuTemp := CPUTemp(sensors.Temperatures)
	hostname := plat.Hostname
	if h, err := host.ReadString(filepath.Join(p.Proc, "sys", "kernel", "hostname")); err == nil && h != "" {
		hostname = h
	}
	sys := SystemInfo{Hostname: hostname, Version: strings.TrimSpace(strings.TrimPrefix(plat.Display, plat.OSName)), AgentVersion: c.cfg.Version, Uptime: uptime,
		CPUUsage: usage, CPUModel: ci.Model, CPUCores: ci.Cores, CPUThreads: ci.Threads, CPUMHz: ci.MHz, CPUPerCore: perCore, CPUTemp: cpuTemp,
		RAMUsage: mem.UsedPercent, RAMTotal: mem.Total, RAMUsed: mem.Used, RAMFree: mem.Free, RAMBuffers: mem.Buffers, RAMCached: mem.Cached,
		RAMAvailable: mem.Available, SwapUsage: mem.SwapPercent, SwapTotal: mem.SwapTotal, SwapUsed: mem.SwapUsed, SwapFree: mem.SwapFree,
		ServerModel: plat.Model, MotherboardTemp: BoardTemp(sensors.Temperatures), KernelVersion: plat.Kernel, Temperatures: sensors.Temperatures,
		RAMUsedMB: round1(float64(mem.Used) / 1048576), RAMTotalMB: round1(float64(mem.Total) / 1048576), Fans: sensors.Fans, Timestamp: now,
		Platform: plat.Platform, OSName: plat.OSName, OSDisplay: plat.Display, LoadAverage: load, Voltages: sensors.Voltages, Arch: plat.Arch}
	if sys.Version == "" {
		sys.Version = plat.OSVersion
	}

	smartList := make([]SMART, 0, len(c.smart))
	for _, d := range diskNames {
		if s, ok := c.smart[d]; ok {
			smartList = append(smartList, s)
		}
	}
	if c.cfg.SmartEnabled {
		if c.smartAt.IsZero() {
			src["smart"] = SourceStatus{OK: false, Error: "first run pending"}
		} else if c.smartOK {
			src["smart"] = SourceStatus{OK: true, UpdatedAt: &c.smartAt}
		} else {
			src["smart"] = SourceStatus{OK: false, Error: "smartctl could not read any disk: give the container the disks (see README)", UpdatedAt: &c.smartAt}
		}
	}
	if c.dockerCli != nil {
		if c.dockerSt.OK || c.dockerSt.Error != "" {
			src["docker"] = c.dockerSt
		} else {
			src["docker"] = SourceStatus{OK: false, Error: "first run pending"}
		}
	}

	loadMap := map[string]float64{"1m": load[0], "5m": load[1], "15m": load[2]}
	snap := &Snapshot{
		At:       now,
		System:   sys,
		Array:    buildArray(pools, vols, plat.Platform, now),
		Disks:    disks,
		Network:  nics,
		RAID:     raid,
		Volumes:  vols,
		Sensors:  sensors,
		DiskIO:   diskio,
		CPU:      CPUDetail{Model: ci.Model, Cores: ci.Cores, Threads: ci.Threads, MHz: ci.MHz, Usage: usage, PerCore: cores, LoadAverage: loadMap, Temperature: cpuTemp, Timestamp: now},
		Memory:   MemoryDetail{TotalBytes: mem.Total, UsedBytes: mem.Used, FreeBytes: mem.Free, AvailableBytes: mem.Available, BuffersBytes: mem.Buffers, CachedBytes: mem.Cached, UsedPercent: mem.UsedPercent, SwapTotalBytes: mem.SwapTotal, SwapUsedBytes: mem.SwapUsed, SwapFreeBytes: mem.SwapFree, SwapPercent: mem.SwapPercent, Timestamp: now},
		Platform: plat,
		Docker:   c.docker,
		SMART:    smartList,
		Sources:  src,
	}
	if snap.Disks == nil {
		snap.Disks = []DiskInfo{}
	}
	if snap.Network == nil {
		snap.Network = []NetworkInfo{}
	}
	if snap.RAID == nil {
		snap.RAID = []RAIDArray{}
	}
	if snap.Volumes == nil {
		snap.Volumes = []Volume{}
	}
	if snap.DiskIO == nil {
		snap.DiskIO = []DiskIO{}
	}
	if snap.Docker == nil {
		snap.Docker = []Container{}
	}
	c.snap.Store(snap)
}

var reVeth = regexp.MustCompile(`^veth|^docker-?[0-9a-f]{7,8}$`)

var reNASVolume = regexp.MustCompile(`^/(?:volume|Volume)\d+$|^/volumeUSB\d+/usbshare\d*$|^/(?:volume|Volume)USB\d+$`)

type rateFunc func(string) (r, w, ro, wo, util float64)

func (c *Collector) buildDisks(names []string, raid []RAIDArray, pools []Pool, vols []Volume, stats map[string]DiskStat, rate rateFunc, rotational map[string]bool, now time.Time) []DiskInfo {
	p := c.cfg.Paths
	roleOf := map[string]string{}
	poolOf := map[string]string{}
	arraysOf := map[string][]string{}
	status := map[string]string{}
	for _, a := range raid {
		for _, m := range a.Members {
			if a.Role == "system" || a.Role == "swap" {
				if roleOf[m.Disk] == "" {
					roleOf[m.Disk] = "system"
				}
			}
			if a.Role == "data" || a.Role == "cache" {
				if roleOf[m.Disk] != "data" {
					roleOf[m.Disk] = a.Role
				}
				if a.Pool != "" {
					poolOf[m.Disk] = a.Pool
				}
			}
			arraysOf[m.Disk] = appendUnique(arraysOf[m.Disk], a.Name)
			switch {
			case m.Faulty:
				status[m.Disk] = "DISK_DSBL"
			case m.State == "rebuilding" && status[m.Disk] != "DISK_DSBL":
				status[m.Disk] = "DISK_INVALID"
			}
		}
	}
	var out []DiskInfo
	dataN, cacheN := 0, 0
	nameFor := func(d string) string {
		switch roleOf[d] {
		case "data":
			dataN++
			return "disk" + strconv.Itoa(dataN)
		case "cache":
			cacheN++
			if cacheN == 1 {
				return "cache"
			}
			return "cache" + strconv.Itoa(cacheN)
		}
		return d
	}
	// Data disks first, numbered in bay order, then cache, then the rest.
	order := append([]string(nil), names...)
	rank := func(d string) int {
		switch roleOf[d] {
		case "data":
			return 0
		case "cache":
			return 1
		}
		return 2
	}
	poolRank := map[string]int{}
	for i, pl := range pools {
		poolRank[pl.Name] = i
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if rank(a) != rank(b) {
			return rank(a) < rank(b)
		}
		return rank(a) == 0 && poolRank[poolOf[a]] < poolRank[poolOf[b]]
	})
	for _, d := range order {
		di := DiskInfo{Device: d, Name: nameFor(d), Status: "DISK_OK", Timestamp: now, Role: roleOf[d], Pool: poolOf[d], Arrays: arraysOf[d]}
		if di.Role == "" {
			di.Role = "unassigned"
		}
		if s, ok := status[d]; ok {
			di.Status = s
		}
		if sz, ok := host.ReadInt(filepath.Join(p.Sys, "block", d, "size")); ok {
			di.Size = uint64(sz) * 512
		}
		di.Model, _ = host.ReadString(filepath.Join(p.Sys, "block", d, "device", "model"))
		di.Vendor, _ = host.ReadString(filepath.Join(p.Sys, "block", d, "device", "vendor"))
		di.SerialNumber, _ = host.ReadString(filepath.Join(p.Sys, "block", d, "device", "serial"))
		di.Firmware, _ = host.ReadString(filepath.Join(p.Sys, "block", d, "device", "firmware_rev"))
		if r, ok := rotational[d]; ok {
			rr := r
			di.Rotational = &rr
		}
		di.Transport = transportOf(p.Sys, d)
		if s, ok := stats[d]; ok {
			di.ReadBytes, di.WriteBytes, di.ReadOps, di.WriteOps = s.ReadSectors*512, s.WriteSectors*512, s.ReadOps, s.WriteOps
		}
		r, w, _, _, u := rate(d)
		di.ReadBytesPerSec, di.WriteBytesPerSec, di.IOUtilization = r, w, u
		di.SpinState = "unknown"
		di.SMARTStatus = "UNKNOWN"
		if s, ok := c.smart[d]; ok {
			if s.Model != "" {
				di.Model = s.Model
			}
			if s.Serial != "" {
				di.SerialNumber = s.Serial
			}
			if s.Firmware != "" {
				di.Firmware = s.Firmware
			}
			di.SMARTStatus = s.Status
			if s.Status == "STANDBY" {
				di.SMARTStatus = "UNKNOWN"
			}
			if s.Passed != nil {
				if *s.Passed {
					di.SMARTStatus = "PASSED"
				} else {
					di.SMARTStatus = "FAILED"
				}
			}
			if s.ExitStatus&(1<<3) != 0 {
				di.SMARTStatus = "FAILED"
			}
			di.SMARTErrors = s.ErrorCount
			di.SMARTExitStatus = s.ExitStatus
			di.SMARTAttributes = s.Attributes
			di.PowerOnHours, di.PowerCycleCount = s.PowerOnHours, s.PowerCycles
			if !s.Standby {
				di.Temperature = s.Temperature
				di.SpinState = "active"
			} else {
				di.SpinState = "standby"
			}
			t := s.CheckedAt
			di.SMARTCheckedAt = &t
		}
		if e, ok := c.smartErr[d]; ok {
			di.SMARTError = e
		}
		if r > 0 || w > 0 {
			di.SpinState = "active" // it's doing I/O, so it's awake whatever the last SMART run saw
		}
		di.Model = strings.TrimSpace(di.Model)
		di.ID = diskID(di.Model, di.SerialNumber, d)
		for _, v := range vols {
			if len(v.Arrays) == 0 && len(v.Disks) == 1 && v.Disks[0] == d && v.Role == "data" {
				di.MountPoint, di.FileSystem = v.MountPoint, v.Filesystem
				di.Used, di.Free = v.UsedBytes, v.FreeBytes
				if v.UsedPercent != nil {
					di.UsagePercent = *v.UsedPercent
				}
				break
			}
		}
		out = append(out, di)
	}
	// A slot a degraded pool has lost shows as a missing disk, as Unraid shows an empty slot.
	for _, pl := range pools {
		for i := 0; i < pl.MissingDisks; i++ {
			dataN++
			out = append(out, DiskInfo{ID: "missing-" + pl.Name + "-" + strconv.Itoa(i+1), Name: "disk" + strconv.Itoa(dataN), Status: "DISK_NP", Role: "data",
				Pool: pl.Name, Arrays: pl.Arrays, SpinState: "unknown", SMARTStatus: "UNKNOWN", Timestamp: now})
		}
	}
	return out
}

func diskID(model, serial, dev string) string {
	if serial == "" {
		return dev
	}
	id := strings.TrimSpace(model + "_" + serial)
	id = strings.Join(strings.Fields(id), "_")
	return strings.Trim(id, "_")
}

func transportOf(sys, d string) string {
	if strings.HasPrefix(d, "nvme") {
		return "nvme"
	}
	if strings.HasPrefix(d, "mmcblk") {
		return "mmc"
	}
	target, err := filepath.EvalSymlinks(filepath.Join(sys, "block", d))
	if err == nil {
		switch {
		case strings.Contains(target, "/nvme/"):
			return "nvme" // an NVMe drive under another name (TOS's internal sdza)
		case strings.Contains(target, "/usb"):
			return "usb"
		case strings.Contains(target, "/ata"):
			return "sata"
		case strings.Contains(target, "/virtio"):
			return "virtio"
		}
	}
	if strings.HasPrefix(d, "usb") {
		return "usb"
	}
	if strings.HasPrefix(d, "sata") {
		return "sata"
	}
	if strings.HasPrefix(d, "sas") {
		return "sas"
	}
	return ""
}

func appendUnique(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}
