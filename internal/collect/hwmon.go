package collect

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/F3NN3X/nas-agent/internal/host"
)

// Temperature is one temperature sensor, in the Unraid agent's shape.
type Temperature struct {
	Name       string   `json:"name"`
	Value      float64  `json:"value_celsius"`
	SensorType string   `json:"sensor_type"` // cpu, motherboard, chipset, disk, other
	Source     string   `json:"source"`      // the hwmon chip, or thermal for a thermal zone
	Label      string   `json:"label,omitempty"`
	Max        *float64 `json:"max_celsius,omitempty"`
	Critical   *float64 `json:"critical_celsius,omitempty"`
}

// Fan is one fan sensor, in the Unraid agent's shape.
type Fan struct {
	Name   string `json:"name"`
	RPM    int    `json:"rpm"`
	Source string `json:"source,omitempty"`
	Label  string `json:"label,omitempty"`
}

// Voltage is one voltage sensor.
type Voltage struct {
	Name   string  `json:"name"`
	Volts  float64 `json:"volts"`
	Source string  `json:"source"`
	Label  string  `json:"label,omitempty"`
}

// Sensors is everything hwmon and the thermal zones report.
type Sensors struct {
	Temperatures []Temperature `json:"temperatures"`
	Fans         []Fan         `json:"fans"`
	Voltages     []Voltage     `json:"voltages"`
}

var reSensorFile = regexp.MustCompile(`^(temp|fan|in)(\d+)_input$`)

// ReadSensors walks /sys/class/hwmon (looking in each chip's device/ directory too, where kernels before 4.x and some
// drivers keep the attributes) and /sys/class/thermal.
func ReadSensors(sys string) Sensors {
	s := Sensors{Temperatures: []Temperature{}, Fans: []Fan{}, Voltages: []Voltage{}}
	chips, _ := filepath.Glob(filepath.Join(sys, "class", "hwmon", "hwmon*"))
	sort.Slice(chips, func(i, j int) bool { return naturalLess(filepath.Base(chips[i]), filepath.Base(chips[j])) })
	seenName := map[string]int{}
	for _, chip := range chips {
		dirs := []string{chip, filepath.Join(chip, "device")}
		name, _ := host.ReadString(filepath.Join(chip, "name"))
		if name == "" {
			name, _ = host.ReadString(filepath.Join(chip, "device", "name"))
		}
		if name == "" {
			name = filepath.Base(chip)
		}
		seenName[name]++
		source := name
		if seenName[name] > 1 {
			source = name + "-" + strconv.Itoa(seenName[name])
		}
		done := map[string]bool{}
		for _, dir := range dirs {
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				names = append(names, e.Name())
			}
			sort.Slice(names, func(i, j int) bool { return naturalLess(names[i], names[j]) })
			for _, f := range names {
				m := reSensorFile.FindStringSubmatch(f)
				if m == nil || done[m[1]+m[2]] {
					continue
				}
				v, ok := host.ReadInt(filepath.Join(dir, f))
				if !ok {
					continue
				}
				done[m[1]+m[2]] = true
				label, _ := host.ReadString(filepath.Join(dir, m[1]+m[2]+"_label"))
				id := m[1] + m[2]
				display := label
				if display == "" {
					display = id
				}
				switch m[1] {
				case "temp":
					c := float64(v) / 1000
					if c <= -40 || c >= 150 {
						continue // an unconnected sensor's reading
					}
					t := Temperature{Name: source + "_" + strings.ReplaceAll(display, " ", "_"), Value: round1(c), SensorType: sensorType(name, label), Source: source, Label: label}
					if mx, ok := host.ReadInt(filepath.Join(dir, id+"_max")); ok && mx > 0 {
						f := round1(float64(mx) / 1000)
						t.Max = &f
					}
					if cr, ok := host.ReadInt(filepath.Join(dir, id+"_crit")); ok && cr > 0 {
						f := round1(float64(cr) / 1000)
						t.Critical = &f
					}
					s.Temperatures = append(s.Temperatures, t)
				case "fan":
					fname := display
					if label == "" {
						fname = source + " " + id
					}
					s.Fans = append(s.Fans, Fan{Name: fname, RPM: int(v), Source: source, Label: label})
				case "in":
					s.Voltages = append(s.Voltages, Voltage{Name: source + "_" + strings.ReplaceAll(display, " ", "_"), Volts: round2(float64(v) / 1000), Source: source, Label: label})
				}
			}
		}
	}
	zones, _ := filepath.Glob(filepath.Join(sys, "class", "thermal", "thermal_zone*"))
	sort.Slice(zones, func(i, j int) bool { return naturalLess(filepath.Base(zones[i]), filepath.Base(zones[j])) })
	for _, z := range zones {
		v, ok := host.ReadInt(filepath.Join(z, "temp"))
		if !ok {
			continue
		}
		c := float64(v) / 1000
		if c <= -40 || c >= 150 {
			continue
		}
		typ, _ := host.ReadString(filepath.Join(z, "type"))
		if typ == "" {
			typ = filepath.Base(z)
		}
		s.Temperatures = append(s.Temperatures, Temperature{Name: "thermal_" + typ, Value: round1(c), SensorType: sensorType(typ, ""), Source: "thermal", Label: filepath.Base(z)})
	}
	return s
}

func sensorType(chip, label string) string {
	c, l := strings.ToLower(chip), strings.ToLower(label)
	switch {
	case c == "coretemp" || c == "k10temp" || c == "zenpower" || c == "cpu_thermal" || c == "x86_pkg_temp" || strings.HasPrefix(c, "cpu") || strings.Contains(c, "soc"):
		return "cpu"
	case c == "nvme" || c == "drivetemp":
		return "disk"
	case strings.HasPrefix(c, "pch") || c == "acpitz":
		return "chipset"
	case strings.HasPrefix(c, "nct") || strings.HasPrefix(c, "it87") || strings.HasPrefix(c, "f71") || strings.HasPrefix(c, "w83"):
		if strings.Contains(l, "cpu") || strings.Contains(l, "peci") {
			return "cpu"
		}
		return "motherboard"
	}
	return "other"
}

// CPUTemp picks the processor's temperature: the package sensor (Intel; "Physical id 0" on kernels before 4.x),
// Tctl or Tdie (AMD), else the hottest CPU sensor.
func CPUTemp(ts []Temperature) *float64 {
	var best *float64
	for _, t := range ts {
		l := strings.ToLower(t.Label)
		if t.SensorType == "cpu" && (strings.HasPrefix(l, "package id") || strings.HasPrefix(l, "physical id") || l == "tctl" || l == "tdie" || t.Name == "thermal_x86_pkg_temp") {
			v := t.Value
			return &v
		}
	}
	for _, t := range ts {
		if t.SensorType == "cpu" && (best == nil || t.Value > *best) {
			v := t.Value
			best = &v
		}
	}
	return best
}

// BoardTemp picks a motherboard temperature, when a Super I/O chip reports one.
func BoardTemp(ts []Temperature) *float64 {
	for _, t := range ts {
		if t.SensorType == "motherboard" {
			v := t.Value
			return &v
		}
	}
	return nil
}

var reDigits = regexp.MustCompile(`\d+|\D+`)

func naturalLess(a, b string) bool {
	pa, pb := reDigits.FindAllString(a, -1), reDigits.FindAllString(b, -1)
	for i := 0; i < len(pa) && i < len(pb); i++ {
		if pa[i] == pb[i] {
			continue
		}
		na, ea := strconv.Atoi(pa[i])
		nb, eb := strconv.Atoi(pb[i])
		if ea == nil && eb == nil {
			return na < nb
		}
		return pa[i] < pb[i]
	}
	return len(pa) < len(pb)
}
