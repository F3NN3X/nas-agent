package collect

import "time"

// The response shapes. Field names and meanings follow the Unraid Management Agent's /api/v1 (its dto package), so
// a client written for it reads these unchanged; fields marked "nas-agent" are additions, and a field that has no
// meaning on a NAS is left out rather than faked.

// SystemInfo is GET /api/v1/system.
type SystemInfo struct {
	Hostname        string             `json:"hostname"`
	Version         string             `json:"version"` // the NAS OS's version: 7.2.1-69057 Update 5
	AgentVersion    string             `json:"agent_version"`
	Uptime          int64              `json:"uptime_seconds"`
	CPUUsage        float64            `json:"cpu_usage_percent"`
	CPUModel        string             `json:"cpu_model"`
	CPUCores        int                `json:"cpu_cores"`
	CPUThreads      int                `json:"cpu_threads"`
	CPUMHz          float64            `json:"cpu_mhz"`
	CPUPerCore      map[string]float64 `json:"cpu_per_core_usage,omitempty"`
	CPUTemp         *float64           `json:"cpu_temp_celsius"`
	RAMUsage        float64            `json:"ram_usage_percent"`
	RAMTotal        uint64             `json:"ram_total_bytes"`
	RAMUsed         uint64             `json:"ram_used_bytes"`
	RAMFree         uint64             `json:"ram_free_bytes"`
	RAMBuffers      uint64             `json:"ram_buffers_bytes"`
	RAMCached       uint64             `json:"ram_cached_bytes"`
	SwapUsage       float64            `json:"swap_usage_percent"`
	SwapTotal       uint64             `json:"swap_total_bytes"`
	SwapUsed        uint64             `json:"swap_used_bytes"`
	SwapFree        uint64             `json:"swap_free_bytes"`
	ServerModel     string             `json:"server_model"`
	MotherboardTemp *float64           `json:"motherboard_temp_celsius"`
	KernelVersion   string             `json:"kernel_version,omitempty"`
	Temperatures    []Temperature      `json:"temperatures,omitempty"`
	RAMUsedMB       float64            `json:"ram_used_mb"`
	RAMTotalMB      float64            `json:"ram_total_mb"`
	Fans            []Fan              `json:"fans"`
	Timestamp       time.Time          `json:"timestamp"`

	// nas-agent
	Platform     string     `json:"platform"`   // synology, terramaster, linux
	OSName       string     `json:"os_name"`    // DSM, TOS
	OSDisplay    string     `json:"os_display"` // DSM 7.2.1-69057 Update 5
	LoadAverage  [3]float64 `json:"load_average"`
	RAMAvailable uint64     `json:"ram_available_bytes"`
	Voltages     []Voltage  `json:"voltages,omitempty"`
	Arch         string     `json:"arch,omitempty"`
}

// ArrayStatus is GET /api/v1/array: the data storage as a whole. On a NAS that is every data pool (md RAID, with
// Synology SHR or TerraMaster TRAID as md arrays joined by LVM) and the volumes on them.
type ArrayStatus struct {
	State               string     `json:"state"` // STARTED, DEGRADED (nas-agent), STOPPED
	UsedPercent         float64    `json:"used_percent"`
	FreeBytes           uint64     `json:"free_bytes"`
	TotalBytes          uint64     `json:"total_bytes"`
	UsedBytes           uint64     `json:"used_bytes"`
	ParityValid         *bool      `json:"parity_valid,omitempty"`          // only when a pool uses parity (RAID 5/6, SHR on them)
	ParityCheckStatus   string     `json:"parity_check_status,omitempty"`   // the md sync action on a parity pool: check, resync, recovery, repair, reshape
	ParityCheckProgress *float64   `json:"parity_check_progress,omitempty"` // percent
	NumDisks            int        `json:"num_disks"`
	NumDataDisks        int        `json:"num_data_disks"`
	NumParityDisks      *int       `json:"num_parity_disks,omitempty"` // disks' worth of parity, when parity applies
	Timestamp           time.Time  `json:"timestamp"`
	CapacitySampledAt   *time.Time `json:"capacity_sampled_at,omitempty"`

	// nas-agent
	Level           string   `json:"level"` // shr, shr2, traid, raid1, raid5, raid6, raid10, mixed, none
	Degraded        bool     `json:"degraded"`
	RedundancyValid *bool    `json:"redundancy_valid,omitempty"` // every pool has the redundancy its level promises
	SyncAction      string   `json:"sync_action,omitempty"`      // any md sync on a data pool, parity or not
	SyncProgress    *float64 `json:"sync_progress_percent,omitempty"`
	Pools           []Pool   `json:"pools"`
	Platform        string   `json:"platform"`
}

// Pool is one storage pool: md arrays (one, or several joined by LVM) and the volumes on it. nas-agent.
type Pool struct {
	Name          string   `json:"name"`         // the LVM volume group, or the md array
	Level         string   `json:"level"`        // shr, shr2, traid, raid1, raid5 ...
	LevelSource   string   `json:"level_source"` // md, lvm (several md arrays in one group), POOL_LEVELS (set by the operator)
	Layout        string   `json:"layout"`       // md, md+lvm
	Arrays        []string `json:"arrays"`
	Levels        []string `json:"md_levels"`
	Disks         []string `json:"disks"`
	MissingDisks  int      `json:"missing_disks"`
	State         string   `json:"state"` // normal, degraded, rebuilding, checking, inactive
	Degraded      bool     `json:"degraded"`
	SyncAction    string   `json:"sync_action,omitempty"`
	SyncProgress  *float64 `json:"sync_progress_percent,omitempty"`
	SyncFinishMin *float64 `json:"sync_finish_minutes,omitempty"`
	ParityDisks   *int     `json:"parity_disks,omitempty"`
	MismatchCount *int64   `json:"mismatch_count,omitempty"`
	Volumes       []string `json:"volumes"`
	TotalBytes    uint64   `json:"total_bytes"`
	UsedBytes     uint64   `json:"used_bytes"`
	FreeBytes     uint64   `json:"free_bytes"`
	SizeBytes     uint64   `json:"raw_size_bytes"`
}

// DiskInfo is one entry of GET /api/v1/disks.
type DiskInfo struct {
	ID              string                    `json:"id"`
	Device          string                    `json:"device"`
	Name            string                    `json:"name"`   // disk1..N for data pool members, cache/cache2 for SSD cache, else the device
	Status          string                    `json:"status"` // DISK_OK, DISK_DSBL (failed in md), DISK_INVALID (being rebuilt), DISK_NP (missing)
	Size            uint64                    `json:"size_bytes"`
	Used            *uint64                   `json:"used_bytes,omitempty"`
	Free            *uint64                   `json:"free_bytes,omitempty"`
	Temperature     *float64                  `json:"temperature_celsius"`
	SMARTStatus     string                    `json:"smart_status"`
	SMARTErrors     int                       `json:"smart_errors"`
	SMARTExitStatus int                       `json:"smart_exit_status,omitempty"`
	FileSystem      string                    `json:"filesystem"`
	SerialNumber    string                    `json:"serial_number,omitempty"`
	Model           string                    `json:"model,omitempty"`
	Role            string                    `json:"role,omitempty"`       // data, cache, unassigned
	SpinState       string                    `json:"spin_state,omitempty"` // active, standby, unknown
	SMARTAttributes map[string]SMARTAttribute `json:"smart_attributes,omitempty"`
	PowerOnHours    uint64                    `json:"power_on_hours,omitempty"`
	PowerCycleCount uint64                    `json:"power_cycle_count,omitempty"`
	ReadBytes       uint64                    `json:"read_bytes"`
	WriteBytes      uint64                    `json:"write_bytes"`
	ReadOps         uint64                    `json:"read_ops"`
	WriteOps        uint64                    `json:"write_ops"`
	IOUtilization   float64                   `json:"io_utilization_percent"`
	MountPoint      string                    `json:"mount_point,omitempty"`
	UsagePercent    float64                   `json:"usage_percent,omitempty"`
	Timestamp       time.Time                 `json:"timestamp"`

	// nas-agent
	ReadBytesPerSec  float64    `json:"read_bytes_per_sec"`
	WriteBytesPerSec float64    `json:"write_bytes_per_sec"`
	Rotational       *bool      `json:"rotational,omitempty"`
	Transport        string     `json:"transport,omitempty"` // sata, nvme, usb, sas
	Vendor           string     `json:"vendor,omitempty"`
	Firmware         string     `json:"firmware_version,omitempty"`
	Arrays           []string   `json:"arrays,omitempty"`
	Pool             string     `json:"pool,omitempty"`
	SMARTCheckedAt   *time.Time `json:"smart_checked_at,omitempty"`
	SMARTError       string     `json:"smart_error,omitempty"`
}

// NetworkInfo is one entry of GET /api/v1/network.
type NetworkInfo struct {
	Name            string    `json:"name"`
	MACAddress      string    `json:"mac_address"`
	IPAddress       string    `json:"ip_address"`
	Speed           int       `json:"speed_mbps"`
	State           string    `json:"state"`
	BytesReceived   uint64    `json:"bytes_received"`
	BytesSent       uint64    `json:"bytes_sent"`
	PacketsReceived uint64    `json:"packets_received"`
	PacketsSent     uint64    `json:"packets_sent"`
	ErrorsReceived  uint64    `json:"errors_received"`
	ErrorsSent      uint64    `json:"errors_sent"`
	RxBytesPerSec   float64   `json:"rx_bytes_per_sec"`
	TxBytesPerSec   float64   `json:"tx_bytes_per_sec"`
	Duplex          string    `json:"duplex,omitempty"`
	LinkDetected    bool      `json:"link_detected,omitempty"`
	MTU             int       `json:"mtu,omitempty"`
	Timestamp       time.Time `json:"timestamp"`

	// nas-agent
	Kind          string `json:"kind"` // physical, bridge, bond, vlan, virtual, loopback
	Physical      bool   `json:"physical"`
	DropsReceived uint64 `json:"drops_received"`
	DropsSent     uint64 `json:"drops_sent"`
}

// RAIDArray is one entry of GET /api/v1/nas/raid: an md array, what it's for, and where it sits.
type RAIDArray struct {
	MDArray
	Role     string   `json:"role"` // data, cache, system, swap, other
	Pool     string   `json:"pool,omitempty"`
	LVMGroup string   `json:"lvm_volume_group,omitempty"`
	Volumes  []string `json:"volumes"`
}

// DiskIO is one entry of GET /api/v1/nas/diskio.
type DiskIO struct {
	Device           string  `json:"device"`
	ReadBytes        uint64  `json:"read_bytes"`
	WriteBytes       uint64  `json:"write_bytes"`
	ReadOps          uint64  `json:"read_ops"`
	WriteOps         uint64  `json:"write_ops"`
	ReadBytesPerSec  float64 `json:"read_bytes_per_sec"`
	WriteBytesPerSec float64 `json:"write_bytes_per_sec"`
	ReadOpsPerSec    float64 `json:"read_ops_per_sec"`
	WriteOpsPerSec   float64 `json:"write_ops_per_sec"`
	IOUtilization    float64 `json:"io_utilization_percent"`
	InFlight         uint64  `json:"in_flight"`
	Kind             string  `json:"kind"` // disk, md, dm
}

// CPUDetail is GET /api/v1/nas/cpu.
type CPUDetail struct {
	Model       string             `json:"model"`
	Cores       int                `json:"cores"`
	Threads     int                `json:"threads"`
	MHz         float64            `json:"mhz"`
	Usage       float64            `json:"usage_percent"`
	PerCore     []CoreUsage        `json:"per_core"`
	LoadAverage map[string]float64 `json:"load_average"`
	Temperature *float64           `json:"temperature_celsius"`
	Timestamp   time.Time          `json:"timestamp"`
}

// CoreUsage is one logical CPU's use.
type CoreUsage struct {
	CPU   string  `json:"cpu"`
	Usage float64 `json:"usage_percent"`
}

// MemoryDetail is GET /api/v1/nas/memory.
type MemoryDetail struct {
	TotalBytes     uint64    `json:"total_bytes"`
	UsedBytes      uint64    `json:"used_bytes"`
	FreeBytes      uint64    `json:"free_bytes"`
	AvailableBytes uint64    `json:"available_bytes"`
	BuffersBytes   uint64    `json:"buffers_bytes"`
	CachedBytes    uint64    `json:"cached_bytes"`
	UsedPercent    float64   `json:"used_percent"`
	SwapTotalBytes uint64    `json:"swap_total_bytes"`
	SwapUsedBytes  uint64    `json:"swap_used_bytes"`
	SwapFreeBytes  uint64    `json:"swap_free_bytes"`
	SwapPercent    float64   `json:"swap_used_percent"`
	Timestamp      time.Time `json:"timestamp"`
}

// SourceStatus says how one data source fared on its last run.
type SourceStatus struct {
	OK        bool       `json:"ok"`
	Error     string     `json:"error,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}
