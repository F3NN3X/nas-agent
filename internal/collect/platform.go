package collect

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/F3NN3X/nas-agent/internal/host"
)

// Platform says which NAS this is, as far as the host's files tell.
type Platform struct {
	Platform  string   `json:"platform"` // synology, terramaster, linux
	Vendor    string   `json:"vendor,omitempty"`
	Model     string   `json:"model,omitempty"`
	OSName    string   `json:"os_name,omitempty"`    // DSM, TOS
	OSVersion string   `json:"os_version,omitempty"` // 7.2.1
	Build     string   `json:"build,omitempty"`      // 69057
	Update    string   `json:"update,omitempty"`     // DSM's Update n
	Display   string   `json:"version"`              // DSM 7.2.1-69057 Update 5
	Kernel    string   `json:"kernel_version,omitempty"`
	Arch      string   `json:"arch,omitempty"`
	Hostname  string   `json:"hostname"`
	Sources   []string `json:"sources"` // the files the answer came from
	Overrides []string `json:"overrides,omitempty"`
}

// Overrides lets the operator name what the files can't tell.
type Overrides struct {
	Platform, Model, OSVersion string
}

func readHost(p host.Paths, path string, sources *[]string) (string, bool) {
	f, ok := p.HostFile(path)
	if !ok {
		return "", false
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return "", false
	}
	*sources = append(*sources, path)
	return string(b), true
}

func readProc(p host.Paths, rel string, sources *[]string) (string, bool) {
	s, err := host.ReadString(filepath.Join(p.Proc, rel))
	if err != nil || s == "" {
		return "", false
	}
	*sources = append(*sources, "/proc/"+rel)
	return s, true
}

// DetectPlatform looks for DSM (/etc.defaults/VERSION, /etc/synoinfo.conf, /proc/sys/kernel/syno_hw_version), then
// TOS (TerraMaster's version files and the board's DMI vendor), then any Linux (/etc/os-release).
func DetectPlatform(p host.Paths, o Overrides) Platform {
	r := Platform{Platform: "linux", Sources: []string{}}
	r.Kernel, _ = host.ReadString(filepath.Join(p.Proc, "sys", "kernel", "osrelease"))
	r.Hostname, _ = host.ReadString(filepath.Join(p.Proc, "sys", "kernel", "hostname"))
	r.Arch = archOf(p)

	if hw, ok := readProc(p, "sys/kernel/syno_hw_version", &r.Sources); ok {
		r.Platform, r.Vendor, r.Model = "synology", "Synology", hw
	}
	if text, ok := readHost(p, "/etc.defaults/VERSION", &r.Sources); ok {
		kv := host.ParseKV(text)
		if kv["os_name"] == "DSM" || kv["productversion"] != "" || kv["majorversion"] != "" {
			r.Platform, r.Vendor = "synology", "Synology"
			r.OSName = firstNonEmpty(kv["os_name"], "DSM")
			r.OSVersion = firstNonEmpty(kv["productversion"], joinNonEmpty(".", kv["majorversion"], kv["minorversion"], kv["micro"]))
			r.Build = kv["buildnumber"]
			if n := kv["smallfixnumber"]; n != "" && n != "0" {
				r.Update = n
			}
		}
	}
	if r.Platform == "synology" {
		if text, ok := readHost(p, "/etc/synoinfo.conf", &r.Sources); ok {
			kv := host.ParseKV(text)
			if m := kv["upnpmodelname"]; m != "" {
				r.Model = m
			}
		} else if text, ok := readHost(p, "/etc.defaults/synoinfo.conf", &r.Sources); ok {
			if m := host.ParseKV(text)["upnpmodelname"]; m != "" {
				r.Model = m
			}
		}
		if r.OSName == "" {
			r.OSName = "DSM"
		}
	}

	if r.Platform == "linux" {
		detectTOS(p, &r)
	}
	if r.Platform == "linux" {
		if text, ok := readHost(p, "/etc/os-release", &r.Sources); ok {
			kv := host.ParseKV(text)
			r.OSName = firstNonEmpty(kv["NAME"], kv["ID"])
			r.OSVersion = kv["VERSION_ID"]
			if strings.Contains(strings.ToUpper(kv["NAME"]+kv["ID"]+kv["PRETTY_NAME"]), "TOS") {
				r.Platform, r.Vendor, r.OSName = "terramaster", "TerraMaster", "TOS"
			}
		}
		if r.Model == "" {
			r.Model = dmiModel(p)
		}
	}

	if o.Platform != "" {
		if want := strings.ToLower(o.Platform); want != r.Platform {
			r.Platform = want
			switch want {
			case "synology":
				r.Vendor, r.OSName = "Synology", "DSM"
			case "terramaster":
				r.Vendor, r.OSName = "TerraMaster", "TOS"
			}
		}
		r.Overrides = append(r.Overrides, "NAS_PLATFORM")
	}
	if o.Model != "" {
		r.Model = o.Model
		r.Overrides = append(r.Overrides, "NAS_MODEL")
	}
	if o.OSVersion != "" {
		r.OSVersion = o.OSVersion
		r.Overrides = append(r.Overrides, "NAS_OS_VERSION")
	}
	if r.Platform == "terramaster" && r.OSName == "" {
		r.OSName = "TOS"
	}
	if r.Platform == "synology" && r.OSName == "" {
		r.OSName = "DSM"
	}
	r.Display = displayVersion(r)
	return r
}

// detectTOS looks for TerraMaster's files. TOS doesn't document where it keeps its version, so this tries the places
// it has been seen and says which one answered; NAS_MODEL and NAS_OS_VERSION fill in what's missing.
func detectTOS(p host.Paths, r *Platform) {
	vendor := strings.ToLower(strings.ReplaceAll(dmi(p, "sys_vendor")+" "+dmi(p, "board_vendor"), " ", ""))
	// TerraMaster's firmware writes its name backwards in the DMI vendor field ("retsamarret").
	isTM := strings.Contains(vendor, "terramaster") || strings.Contains(vendor, "retsamarret")
	// TOS 6 and 7 print the version in /etc/issue: "TOS Version:   7.0.1341".
	if text, ok := readHost(p, "/etc/issue", &r.Sources); ok {
		if m := reTOSIssue.FindStringSubmatch(text); m != nil {
			r.Platform, r.Vendor, r.OSName, r.OSVersion = "terramaster", "TerraMaster", "TOS", m[1]
		} else {
			r.Sources = r.Sources[:len(r.Sources)-1]
		}
	}
	for _, f := range []string{"/etc/tos_version", "/etc/tosversion", "/etc/version", "/etc/tos/tos_version", "/usr/share/tos/version"} {
		if r.OSVersion != "" {
			break
		}
		text, ok := readHost(p, f, &r.Sources)
		if !ok {
			continue
		}
		text = strings.TrimSpace(text)
		if strings.Contains(text, "=") {
			kv := host.ParseKV(text)
			v := firstNonEmpty(kv["version"], kv["VERSION"], kv["tos_version"], kv["TOS_VERSION"], kv["firmware"])
			if v == "" {
				continue
			}
			text = v
			if m := firstNonEmpty(kv["model"], kv["MODEL"], kv["product"]); m != "" {
				r.Model = m
			}
		}
		if f == "/etc/version" && !isTM && !strings.Contains(strings.ToUpper(text), "TOS") {
			continue // some other distribution's /etc/version
		}
		r.Platform, r.Vendor, r.OSName = "terramaster", "TerraMaster", "TOS"
		r.OSVersion = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(firstLine(text), "TOS"), "tos"))
		break
	}
	if isTM {
		r.Platform, r.Vendor, r.OSName = "terramaster", "TerraMaster", "TOS"
		r.Sources = append(r.Sources, "/sys/class/dmi/id")
	}
	if r.Platform == "terramaster" && r.Model == "" {
		for _, f := range []string{"/etc/model", "/etc/tos/model", "/etc/product"} {
			if text, ok := readHost(p, f, &r.Sources); ok && strings.TrimSpace(text) != "" {
				r.Model = firstLine(strings.TrimSpace(text))
				break
			}
		}
		if r.Model == "" {
			r.Model = tosModel(dmiModel(p))
		}
	}
}

var (
	reTOSIssue = regexp.MustCompile(`(?i)TOS\s+Version:\s*([0-9][0-9A-Za-z.\-]*)`)
	reTOSModel = regexp.MustCompile(`([A-Z]{1,2})(\d)-?(\d{3})(Pro|Plus|Max)?`)
)

// tosModel turns TerraMaster's DMI product name (000-F4424Pro-EU325-2000) into the model it sells as (F4-424 Pro).
func tosModel(product string) string {
	m := reTOSModel.FindStringSubmatch(product)
	if m == nil {
		return product
	}
	out := m[1] + m[2] + "-" + m[3]
	if m[4] != "" {
		out += " " + m[4]
	}
	return out
}

func dmi(p host.Paths, name string) string {
	s, _ := host.ReadString(filepath.Join(p.Sys, "class", "dmi", "id", name))
	return s
}

func dmiModel(p host.Paths) string {
	for _, k := range []string{"product_name", "board_name"} {
		v := dmi(p, k)
		l := strings.ToLower(v)
		if v != "" && !strings.Contains(l, "to be filled") && !strings.Contains(l, "default string") && !strings.Contains(l, "system product name") {
			return v
		}
	}
	if m, err := host.ReadString(filepath.Join(p.Proc, "device-tree", "model")); err == nil {
		return strings.TrimRight(m, "\x00")
	}
	return ""
}

func archOf(p host.Paths) string {
	if s, err := host.ReadString(filepath.Join(p.Proc, "sys", "kernel", "arch")); err == nil {
		return s
	}
	return ""
}

func displayVersion(r Platform) string {
	v := strings.TrimSpace(r.OSName + " " + r.OSVersion)
	if r.Build != "" {
		v += "-" + r.Build
	}
	if r.Update != "" {
		v += " Update " + r.Update
	}
	return v
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(line)
}

func joinNonEmpty(sep string, parts ...string) string {
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, sep)
}
