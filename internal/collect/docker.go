package collect

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Container is one container, in the Unraid agent's shape.
type Container struct {
	ID                   string             `json:"id"`
	Name                 string             `json:"name"`
	Image                string             `json:"image"`
	Version              string             `json:"version"`
	State                string             `json:"state"`
	Status               string             `json:"status"`
	Health               string             `json:"health,omitempty"`
	NetworkMode          string             `json:"network_mode"`
	IPAddress            string             `json:"ip_address"`
	Networks             []ContainerNetwork `json:"networks,omitempty"`
	CPUPercent           float64            `json:"cpu_percent"`
	MemoryUsage          uint64             `json:"memory_usage_bytes"`
	MemoryUsageMB        float64            `json:"memory_usage_mb"`
	MemoryLimit          uint64             `json:"memory_limit_bytes"`
	MemoryPercent        float64            `json:"memory_percent"`
	MemoryDisplay        string             `json:"memory_display"`
	NetworkRX            uint64             `json:"network_rx_bytes"`
	NetworkTX            uint64             `json:"network_tx_bytes"`
	NetworkRXBytesPerSec float64            `json:"network_rx_bytes_per_sec"`
	NetworkTXBytesPerSec float64            `json:"network_tx_bytes_per_sec"`
	BlockRead            uint64             `json:"block_read_bytes"`
	BlockWrite           uint64             `json:"block_write_bytes"`
	Ports                []PortMapping      `json:"ports"`
	PortMappings         []string           `json:"port_mappings"`
	VolumeMappings       []VolumeMapping    `json:"volume_mappings"`
	RestartPolicy        string             `json:"restart_policy"`
	Uptime               string             `json:"uptime"`
	RestartCount         int                `json:"restart_count"`
	UpdateStatus         string             `json:"update_status"`
	Created              time.Time          `json:"created"`
	Timestamp            time.Time          `json:"timestamp"`
}

// ContainerNetwork is one network a container is attached to.
type ContainerNetwork struct {
	Network    string `json:"network"`
	NetworkID  string `json:"network_id"`
	IPAddress  string `json:"ip_address"`
	MACAddress string `json:"mac_address,omitempty"`
}

// PortMapping is one published port.
type PortMapping struct {
	PrivatePort int    `json:"private_port"`
	PublicPort  int    `json:"public_port"`
	Type        string `json:"type"`
}

// VolumeMapping is one mount.
type VolumeMapping struct {
	ContainerPath string `json:"container_path"`
	HostPath      string `json:"host_path"`
	Mode          string `json:"mode"`
}

// Docker reads containers from the Engine API over the socket. It only ever sends GET requests.
type Docker struct {
	client  *http.Client
	prevNet map[string]netSample
	mu      sync.Mutex
}

type netSample struct {
	at     time.Time
	rx, tx uint64
}

// NewDocker talks to the Engine API on a Unix socket.
func NewDocker(socket string) *Docker {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
		MaxIdleConns:    4,
		IdleConnTimeout: 30 * time.Second,
	}
	return &Docker{client: &http.Client{Transport: tr, Timeout: 20 * time.Second}, prevNet: map[string]netSample{}}
}

func (d *Docker) get(ctx context.Context, path string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+path, nil)
	if err != nil {
		return err
	}
	res, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return fmt.Errorf("docker %s: HTTP %d %s", path, res.StatusCode, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(res.Body).Decode(v)
}

// APIList is one entry of GET /containers/json.
type APIList struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	Created int64             `json:"Created"`
	State   string            `json:"State"`
	Status  string            `json:"Status"`
	Labels  map[string]string `json:"Labels"`
	Ports   []struct {
		PrivatePort int    `json:"PrivatePort"`
		PublicPort  int    `json:"PublicPort"`
		Type        string `json:"Type"`
		IP          string `json:"IP"`
	} `json:"Ports"`
	HostConfig struct {
		NetworkMode string `json:"NetworkMode"`
	} `json:"HostConfig"`
	NetworkSettings struct {
		Networks map[string]struct {
			NetworkID  string `json:"NetworkID"`
			IPAddress  string `json:"IPAddress"`
			MacAddress string `json:"MacAddress"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
	Mounts []struct {
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
		Mode        string `json:"Mode"`
		RW          bool   `json:"RW"`
	} `json:"Mounts"`
}

// APIInspect is the part of GET /containers/{id}/json used here.
type APIInspect struct {
	RestartCount int `json:"RestartCount"`
	State        struct {
		StartedAt string `json:"StartedAt"`
		Health    *struct {
			Status string `json:"Status"`
		} `json:"Health"`
	} `json:"State"`
	HostConfig struct {
		RestartPolicy struct {
			Name string `json:"Name"`
		} `json:"RestartPolicy"`
	} `json:"HostConfig"`
}

// APIStats is the part of GET /containers/{id}/stats?stream=false used here, for cgroup v1 and v2.
type APIStats struct {
	Read     string `json:"read"`
	CPUStats struct {
		CPUUsage struct {
			TotalUsage  uint64   `json:"total_usage"`
			PercpuUsage []uint64 `json:"percpu_usage"`
		} `json:"cpu_usage"`
		SystemUsage uint64 `json:"system_cpu_usage"`
		OnlineCPUs  int    `json:"online_cpus"`
	} `json:"cpu_stats"`
	PreCPUStats struct {
		CPUUsage struct {
			TotalUsage uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
		SystemUsage uint64 `json:"system_cpu_usage"`
	} `json:"precpu_stats"`
	MemoryStats struct {
		Usage uint64            `json:"usage"`
		Limit uint64            `json:"limit"`
		Stats map[string]uint64 `json:"stats"`
	} `json:"memory_stats"`
	Networks map[string]struct {
		RxBytes uint64 `json:"rx_bytes"`
		TxBytes uint64 `json:"tx_bytes"`
	} `json:"networks"`
	BlkioStats struct {
		IOServiceBytesRecursive []struct {
			Op    string `json:"op"`
			Value uint64 `json:"value"`
		} `json:"io_service_bytes_recursive"`
	} `json:"blkio_stats"`
}

// StatsCPU works out CPU use the way `docker stats` does: the container's share of the host's CPU time between the
// two samples the daemon took, times the CPU count (so a busy 4-core container reads 400 %).
func StatsCPU(s APIStats) float64 {
	cpuDelta := float64(s.CPUStats.CPUUsage.TotalUsage) - float64(s.PreCPUStats.CPUUsage.TotalUsage)
	sysDelta := float64(s.CPUStats.SystemUsage) - float64(s.PreCPUStats.SystemUsage)
	cpus := s.CPUStats.OnlineCPUs
	if cpus == 0 {
		cpus = len(s.CPUStats.CPUUsage.PercpuUsage)
	}
	if cpus == 0 {
		cpus = 1
	}
	if cpuDelta <= 0 || sysDelta <= 0 {
		return 0
	}
	return round2(cpuDelta / sysDelta * float64(cpus) * 100)
}

// StatsMemory is usage less the inactive page cache, as `docker stats` shows it (cgroup v1: total_inactive_file;
// v2: inactive_file).
func StatsMemory(s APIStats) uint64 {
	u := s.MemoryStats.Usage
	for _, k := range []string{"total_inactive_file", "inactive_file"} {
		if v, ok := s.MemoryStats.Stats[k]; ok && v < u {
			return u - v
		}
	}
	if v, ok := s.MemoryStats.Stats["cache"]; ok && v < u {
		return u - v
	}
	return u
}

// List reads every container, with stats for the running ones (in parallel: the daemon takes about a second per
// container to sample CPU).
func (d *Docker) List(ctx context.Context) ([]Container, error) {
	var list []APIList
	if err := d.get(ctx, "/containers/json?all=1", &list); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	out := make([]Container, len(list))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for i := range list {
		out[i] = FromList(list[i], now)
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			c := &out[i]
			var ins APIInspect
			if err := d.get(ctx, "/containers/"+list[i].ID+"/json", &ins); err == nil {
				ApplyInspect(c, ins, now)
			}
			if list[i].State != "running" {
				return
			}
			var st APIStats
			if err := d.get(ctx, "/containers/"+list[i].ID+"/stats?stream=false", &st); err == nil {
				ApplyStats(c, st)
				d.rates(list[i].ID, c, now)
			}
		}(i)
	}
	wg.Wait()
	d.mu.Lock()
	for id := range d.prevNet {
		found := false
		for _, l := range list {
			if l.ID == id {
				found = true
				break
			}
		}
		if !found {
			delete(d.prevNet, id)
		}
	}
	d.mu.Unlock()
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (d *Docker) rates(id string, c *Container, now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if p, ok := d.prevNet[id]; ok {
		dt := now.Sub(p.at).Seconds()
		if dt > 0 && c.NetworkRX >= p.rx && c.NetworkTX >= p.tx {
			c.NetworkRXBytesPerSec = round1(float64(c.NetworkRX-p.rx) / dt)
			c.NetworkTXBytesPerSec = round1(float64(c.NetworkTX-p.tx) / dt)
		}
	}
	d.prevNet[id] = netSample{at: now, rx: c.NetworkRX, tx: c.NetworkTX}
}

// FromList maps a list entry.
func FromList(l APIList, now time.Time) Container {
	c := Container{ID: shortID(l.ID), Image: l.Image, State: l.State, Status: l.Status, NetworkMode: l.HostConfig.NetworkMode,
		Created: time.Unix(l.Created, 0).UTC(), Timestamp: now, UpdateStatus: "unknown",
		Ports: []PortMapping{}, PortMappings: []string{}, VolumeMappings: []VolumeMapping{}}
	if len(l.Names) > 0 {
		c.Name = strings.TrimPrefix(l.Names[0], "/")
	}
	c.Version = firstNonEmpty(l.Labels["org.opencontainers.image.version"], l.Labels["build_version"])
	if i := strings.LastIndex(l.Image, ":"); c.Version == "" && i > 0 && !strings.Contains(l.Image[i:], "/") && !strings.HasPrefix(l.Image, "sha256:") {
		c.Version = l.Image[i+1:]
	}
	nets := make([]string, 0, len(l.NetworkSettings.Networks))
	for n := range l.NetworkSettings.Networks {
		nets = append(nets, n)
	}
	sort.Strings(nets)
	for _, n := range nets {
		v := l.NetworkSettings.Networks[n]
		c.Networks = append(c.Networks, ContainerNetwork{Network: n, NetworkID: v.NetworkID, IPAddress: v.IPAddress, MACAddress: v.MacAddress})
		if c.IPAddress == "" && v.IPAddress != "" {
			c.IPAddress = v.IPAddress
		}
	}
	seen := map[string]bool{}
	for _, p := range l.Ports {
		if p.PublicPort == 0 {
			continue
		}
		key := fmt.Sprintf("%d:%d/%s", p.PublicPort, p.PrivatePort, p.Type)
		if seen[key] {
			continue // published on IPv4 and IPv6
		}
		seen[key] = true
		c.Ports = append(c.Ports, PortMapping{PrivatePort: p.PrivatePort, PublicPort: p.PublicPort, Type: p.Type})
		c.PortMappings = append(c.PortMappings, key)
	}
	for _, m := range l.Mounts {
		mode := m.Mode
		if mode == "" {
			mode = "rw"
			if !m.RW {
				mode = "ro"
			}
		}
		c.VolumeMappings = append(c.VolumeMappings, VolumeMapping{ContainerPath: m.Destination, HostPath: m.Source, Mode: mode})
	}
	if l.State == "running" {
		c.Uptime = strings.TrimPrefix(strings.Split(l.Status, " (")[0], "Up ")
	}
	switch {
	case strings.Contains(l.Status, "(unhealthy)"):
		c.Health = "unhealthy"
	case strings.Contains(l.Status, "(healthy)"):
		c.Health = "healthy"
	case strings.Contains(l.Status, "(health: starting)"):
		c.Health = "starting"
	}
	return c
}

// ApplyInspect adds the restart policy, restart count and health.
func ApplyInspect(c *Container, ins APIInspect, now time.Time) {
	c.RestartPolicy = ins.HostConfig.RestartPolicy.Name
	c.RestartCount = ins.RestartCount
	if ins.State.Health != nil && ins.State.Health.Status != "" {
		c.Health = ins.State.Health.Status
	}
}

// ApplyStats adds CPU, memory, network and block I/O.
func ApplyStats(c *Container, st APIStats) {
	c.CPUPercent = StatsCPU(st)
	c.MemoryUsage = StatsMemory(st)
	c.MemoryLimit = st.MemoryStats.Limit
	c.MemoryUsageMB = round2(float64(c.MemoryUsage) / 1048576)
	if c.MemoryLimit > 0 {
		c.MemoryPercent = round2(float64(c.MemoryUsage) / float64(c.MemoryLimit) * 100)
	}
	c.MemoryDisplay = humanBytes(c.MemoryUsage) + " / " + humanBytes(c.MemoryLimit)
	c.NetworkRX, c.NetworkTX = 0, 0
	for _, n := range st.Networks {
		c.NetworkRX += n.RxBytes
		c.NetworkTX += n.TxBytes
	}
	for _, b := range st.BlkioStats.IOServiceBytesRecursive {
		switch strings.ToLower(b.Op) {
		case "read":
			c.BlockRead += b.Value
		case "write":
			c.BlockWrite += b.Value
		}
	}
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func humanBytes(b uint64) string {
	const unit = 1024
	if b < unit {
		return strconv.FormatUint(b, 10) + " B"
	}
	div, exp := uint64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return strconv.FormatFloat(float64(b)/float64(div), 'f', 2, 64) + " " + string("KMGTPE"[exp]) + "iB"
}
