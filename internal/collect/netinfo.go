package collect

import (
	"encoding/binary"
	"encoding/hex"
	"net"
	"path/filepath"
	"strings"

	"github.com/F3NN3X/nas-agent/internal/host"
)

// NICInfo is what sysfs says about an interface.
type NICInfo struct {
	Kind      string // physical, bridge, bond, vlan, virtual, loopback
	MAC       string
	State     string
	SpeedMbps int
	MTU       int
	Duplex    string
	Carrier   bool
}

// ReadNIC reads /sys/class/net/<name>.
func ReadNIC(sys, name string) NICInfo {
	dir := filepath.Join(sys, "class", "net", name)
	var n NICInfo
	n.MAC, _ = host.ReadString(filepath.Join(dir, "address"))
	n.State, _ = host.ReadString(filepath.Join(dir, "operstate"))
	// A link that's down reads -1 or 65535 (SPEED_UNKNOWN in a u16) on some drivers.
	if v, ok := host.ReadInt(filepath.Join(dir, "speed")); ok && v > 0 && v != 65535 && v != 4294967295 {
		n.SpeedMbps = int(v)
	}
	if v, ok := host.ReadInt(filepath.Join(dir, "mtu")); ok {
		n.MTU = int(v)
	}
	n.Duplex, _ = host.ReadString(filepath.Join(dir, "duplex"))
	if v, ok := host.ReadInt(filepath.Join(dir, "carrier")); ok {
		n.Carrier = v == 1
	}
	switch {
	case name == "lo":
		n.Kind = "loopback"
	case host.Exists(filepath.Join(dir, "bridge")) || strings.HasPrefix(name, "ovs_"): // DSM's Open vSwitch bridge holds the address
		n.Kind = "bridge"
	case host.Exists(filepath.Join(dir, "bonding")):
		n.Kind = "bond"
	case strings.Contains(name, "."):
		n.Kind = "vlan"
	case host.Exists(filepath.Join(dir, "device")):
		n.Kind = "physical"
	default:
		n.Kind = "virtual"
	}
	if n.State == "unknown" && n.Carrier {
		n.State = "up"
	}
	return n
}

// LocalIPv4 maps interface names to their IPv4 addresses. With host networking the container sees the host's
// interfaces directly; otherwise the host's addresses come from /proc/1/net/fib_trie and /proc/1/net/route.
func LocalIPv4(p host.Paths, hostMACs map[string]string) map[string]string {
	out := map[string]string{}
	if ifs, err := net.Interfaces(); err == nil {
		for _, ifc := range ifs {
			mac, known := hostMACs[ifc.Name]
			if !known || (mac != "" && !strings.EqualFold(mac, ifc.HardwareAddr.String()) && ifc.Name != "lo") {
				continue // not the host's interface: this container has its own network
			}
			addrs, _ := ifc.Addrs()
			for _, a := range addrs {
				if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
					out[ifc.Name] = ipn.IP.String()
					break
				}
			}
		}
	}
	if len(out) > 1 {
		return out
	}
	trie, err1 := host.ReadString(p.ProcNet("fib_trie"))
	route, err2 := host.ReadString(p.ProcNet("route"))
	if err1 != nil || err2 != nil {
		return out
	}
	for name, ip := range IPsFromFib(trie, route) {
		if _, ok := out[name]; !ok {
			out[name] = ip
		}
	}
	return out
}

// IPsFromFib finds each interface's local IPv4 address: the "/32 host LOCAL" entries of fib_trie, matched to the
// interface whose connected route (gateway 0) covers them.
func IPsFromFib(trie, route string) map[string]string {
	var locals []net.IP
	seen := map[string]bool{}
	var last string
	for _, line := range strings.Split(trie, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "|--") || strings.HasPrefix(t, "+--") {
			f := strings.Fields(strings.TrimLeft(t, "|+- "))
			if len(f) > 0 {
				last = strings.Split(f[0], "/")[0]
			}
			continue
		}
		if strings.Contains(t, "host LOCAL") && last != "" && !seen[last] {
			if ip := net.ParseIP(last).To4(); ip != nil {
				seen[last] = true
				locals = append(locals, ip)
			}
		}
	}
	type rt struct {
		iface string
		net   net.IPNet
	}
	var routes []rt
	for i, line := range strings.Split(route, "\n") {
		f := strings.Fields(line)
		if i == 0 || len(f) < 8 || f[2] != "00000000" {
			continue
		}
		dst, e1 := hex.DecodeString(f[1])
		mask, e2 := hex.DecodeString(f[7])
		if e1 != nil || e2 != nil || len(dst) != 4 || len(mask) != 4 {
			continue
		}
		// /proc/net/route writes addresses in host byte order (little-endian on x86 and arm64).
		d := make(net.IP, 4)
		binary.BigEndian.PutUint32(d, binary.LittleEndian.Uint32(dst))
		m := make(net.IPMask, 4)
		binary.BigEndian.PutUint32(m, binary.LittleEndian.Uint32(mask))
		ones, _ := m.Size()
		if ones == 0 {
			continue
		}
		routes = append(routes, rt{iface: f[0], net: net.IPNet{IP: d, Mask: m}})
	}
	out := map[string]string{}
	for _, ip := range locals {
		if ip.IsLoopback() {
			out["lo"] = ip.String()
			continue
		}
		best, bestOnes := "", -1
		for _, r := range routes {
			if ones, _ := r.net.Mask.Size(); r.net.Contains(ip) && ones > bestOnes {
				best, bestOnes = r.iface, ones
			}
		}
		if best != "" {
			if _, ok := out[best]; !ok {
				out[best] = ip.String()
			}
		}
	}
	return out
}
