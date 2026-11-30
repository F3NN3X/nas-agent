package collect

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// SMARTAttribute is one ATA attribute, in the Unraid agent's shape.
type SMARTAttribute struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Value      int    `json:"value"`
	Worst      int    `json:"worst"`
	Threshold  int    `json:"threshold"`
	RawValue   string `json:"raw_value"`
	WhenFailed string `json:"when_failed,omitempty"`
}

// SMART is what one smartctl run says about a disk.
type SMART struct {
	Device        string                    `json:"device"`
	Protocol      string                    `json:"protocol,omitempty"` // ATA, NVMe, SCSI
	Type          string                    `json:"type,omitempty"`     // smartctl's device type: sat, nvme, scsi
	Model         string                    `json:"model,omitempty"`
	Family        string                    `json:"model_family,omitempty"`
	Serial        string                    `json:"serial_number,omitempty"`
	Firmware      string                    `json:"firmware_version,omitempty"`
	CapacityBytes uint64                    `json:"capacity_bytes,omitempty"`
	RotationRPM   *int                      `json:"rotation_rate_rpm,omitempty"` // 0 for an SSD
	Passed        *bool                     `json:"passed,omitempty"`
	Status        string                    `json:"status"` // PASSED, FAILED, UNKNOWN, STANDBY
	PowerMode     string                    `json:"power_mode,omitempty"`
	Standby       bool                      `json:"standby"`
	Temperature   *float64                  `json:"temperature_celsius"`
	PowerOnHours  uint64                    `json:"power_on_hours,omitempty"`
	PowerCycles   uint64                    `json:"power_cycle_count,omitempty"`
	ErrorCount    int                       `json:"error_count"`
	Attributes    map[string]SMARTAttribute `json:"attributes,omitempty"`
	NVMe          map[string]any            `json:"nvme_health,omitempty"`
	ExitStatus    int                       `json:"exit_status"`
	Messages      []string                  `json:"messages,omitempty"`
	CheckedAt     time.Time                 `json:"checked_at"`
}

type smartJSON struct {
	Smartctl struct {
		ExitStatus int `json:"exit_status"`
		Messages   []struct {
			String   string `json:"string"`
			Severity string `json:"severity"`
		} `json:"messages"`
	} `json:"smartctl"`
	Device struct {
		Name     string `json:"name"`
		Type     string `json:"type"`
		Protocol string `json:"protocol"`
	} `json:"device"`
	PowerMode    json.RawMessage `json:"power_mode"` // a string before smartctl 7.4, {"name": ...} since
	ModelFamily  string          `json:"model_family"`
	ModelName    string          `json:"model_name"`
	SCSIModel    string          `json:"scsi_model_name"`
	SCSIVendor   string          `json:"scsi_vendor"`
	SCSIProduct  string          `json:"scsi_product"`
	Serial       string          `json:"serial_number"`
	Firmware     string          `json:"firmware_version"`
	UserCapacity struct {
		Bytes uint64 `json:"bytes"`
	} `json:"user_capacity"`
	RotationRate *int `json:"rotation_rate"`
	SmartStatus  *struct {
		Passed *bool `json:"passed"`
	} `json:"smart_status"`
	Temperature struct {
		Current *float64 `json:"current"`
	} `json:"temperature"`
	PowerOnTime struct {
		Hours uint64 `json:"hours"`
	} `json:"power_on_time"`
	PowerCycleCount uint64 `json:"power_cycle_count"`
	ATAAttributes   struct {
		Table []struct {
			ID         int    `json:"id"`
			Name       string `json:"name"`
			Value      int    `json:"value"`
			Worst      int    `json:"worst"`
			Thresh     int    `json:"thresh"`
			WhenFailed string `json:"when_failed"`
			Raw        struct {
				Value  int64  `json:"value"`
				String string `json:"string"`
			} `json:"raw"`
		} `json:"table"`
	} `json:"ata_smart_attributes"`
	ATAErrorLog struct {
		Summary struct {
			Count int `json:"count"`
		} `json:"summary"`
		Extended struct {
			Count int `json:"count"`
		} `json:"extended"`
	} `json:"ata_smart_error_log"`
	NVMeLog map[string]any `json:"nvme_smart_health_information_log"`
}

// ParseSmartctl parses `smartctl --json -a` output. smartctl's exit status is a bit mask, and output that parses is
// used whatever it says; the bits say whether the disk was asleep (with -n standby), failing, or logged errors.
func ParseSmartctl(device string, out []byte, exitCode int) (SMART, error) {
	var j smartJSON
	if err := json.Unmarshal(out, &j); err != nil {
		return SMART{}, err
	}
	s := SMART{Device: device, Protocol: j.Device.Protocol, Type: j.Device.Type, Model: j.ModelName, Family: j.ModelFamily, Serial: j.Serial,
		Firmware: j.Firmware, CapacityBytes: j.UserCapacity.Bytes, RotationRPM: j.RotationRate, PowerMode: powerMode(j.PowerMode),
		PowerOnHours: j.PowerOnTime.Hours, PowerCycles: j.PowerCycleCount, ExitStatus: j.Smartctl.ExitStatus, CheckedAt: time.Now().UTC()}
	if exitCode > s.ExitStatus {
		s.ExitStatus = exitCode
	}
	if s.Model == "" {
		s.Model = strings.TrimSpace(firstNonEmpty(j.SCSIModel, strings.TrimSpace(j.SCSIVendor+" "+j.SCSIProduct)))
	}
	if strings.Contains(strings.ToUpper(s.PowerMode), "STANDBY") || strings.Contains(strings.ToUpper(s.PowerMode), "SLEEP") {
		s.Standby = true
	}
	for _, m := range j.Smartctl.Messages {
		s.Messages = append(s.Messages, m.String)
		if strings.Contains(strings.ToUpper(m.String), "STANDBY") || strings.Contains(strings.ToUpper(m.String), "SLEEP") {
			s.Standby = true
		}
	}
	if s.Device == "" {
		s.Device = j.Device.Name
	}
	if j.Temperature.Current != nil {
		t := *j.Temperature.Current
		s.Temperature = &t
	}
	if len(j.ATAAttributes.Table) > 0 {
		s.Attributes = map[string]SMARTAttribute{}
		for _, a := range j.ATAAttributes.Table {
			raw := a.Raw.String
			if raw == "" {
				raw = strconv.FormatInt(a.Raw.Value, 10)
			}
			s.Attributes[strconv.Itoa(a.ID)] = SMARTAttribute{ID: a.ID, Name: a.Name, Value: a.Value, Worst: a.Worst, Threshold: a.Thresh, RawValue: raw, WhenFailed: a.WhenFailed}
			if s.Temperature == nil && (a.ID == 194 || a.ID == 190) && a.Raw.Value > 0 {
				t := float64(a.Raw.Value & 0xff)
				s.Temperature = &t
			}
		}
	}
	s.ErrorCount = j.ATAErrorLog.Summary.Count
	if j.ATAErrorLog.Extended.Count > s.ErrorCount {
		s.ErrorCount = j.ATAErrorLog.Extended.Count
	}
	if len(j.NVMeLog) > 0 {
		s.NVMe = j.NVMeLog
		if v, ok := j.NVMeLog["media_errors"].(float64); ok {
			s.ErrorCount = int(v)
		}
		if s.Temperature == nil {
			if v, ok := j.NVMeLog["temperature"].(float64); ok {
				s.Temperature = &v
			}
		}
	}
	if j.SmartStatus != nil && j.SmartStatus.Passed != nil {
		p := *j.SmartStatus.Passed
		s.Passed = &p
	}
	switch {
	case s.Passed != nil && !*s.Passed:
		s.Status = "FAILED"
	case s.Passed != nil:
		s.Status = "PASSED"
	case s.Standby:
		s.Status = "STANDBY"
	default:
		s.Status = "UNKNOWN"
	}
	// Bit 3: "DISK FAILING" (smartctl's own verdict, even when smart_status is missing).
	if s.ExitStatus&(1<<3) != 0 {
		s.Status = "FAILED"
	}
	return s, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// SmartRunner runs smartctl.
type SmartRunner struct {
	Path       string // smartctl
	DeviceType string // passed as -d when set (sat, auto)
	Timeout    time.Duration
}

// Run reads one disk without waking it: -n standby makes smartctl give up (exit bit 1) on a sleeping disk.
// devType forces smartctl's -d (nvme for an NVMe drive the OS names like a SCSI disk, as TOS does with sdza).
func (r SmartRunner) Run(ctx context.Context, devPath, devType string) (SMART, error) {
	args := []string{"-j", "-a", "-n", "standby"}
	nvme := devType == "nvme" || strings.HasPrefix(baseName(devPath), "nvme")
	switch {
	case devType != "":
		args = append(args, "-d", devType)
	case r.DeviceType != "" && !nvme:
		args = append(args, "-d", r.DeviceType)
	}
	args = append(args, devPath)
	ctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.Path, args...)
	out, err := cmd.Output()
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		return SMART{}, err
	}
	s, perr := ParseSmartctl(devPath, out, code)
	if perr != nil {
		return SMART{}, perr
	}
	if s.Passed == nil && code&(1<<2) != 0 && strings.Contains(strings.Join(s.Messages, " "), "Permission denied") {
		hint := "smartctl was refused: give the container CAP_SYS_RAWIO (SATA/SAS)"
		if nvme {
			hint = "smartctl was refused: NVMe health needs CAP_SYS_ADMIN (or a privileged container)"
		}
		return s, errors.New(hint)
	}
	// Bit 1 with -n standby: the disk is asleep and was left alone. Otherwise bit 1 means the device could not be opened.
	if code&(1<<1) != 0 && s.Passed == nil {
		low := strings.ToLower(strings.Join(s.Messages, " "))
		if strings.Contains(low, "standby") || strings.Contains(low, "sleep") {
			s.Standby, s.Status = true, "STANDBY"
		} else if s.Model == "" {
			return s, errors.New(firstNonEmpty(strings.Join(s.Messages, "; "), "smartctl could not open the device"))
		}
	}
	return s, nil
}

func baseName(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

func powerMode(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var o struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &o) == nil {
		return o.Name
	}
	return ""
}
