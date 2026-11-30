package collect

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/F3NN3X/nas-agent/internal/host"
)

// Mount is one line of /proc/1/mountinfo.
type Mount struct {
	MajMin     string
	Root       string
	MountPoint string
	FSType     string
	Source     string
	Options    string
}

// ParseMountinfo parses /proc/<pid>/mountinfo.
func ParseMountinfo(text string) []Mount {
	var out []Mount
	for _, line := range strings.Split(text, "\n") {
		pre, post, ok := strings.Cut(line, " - ")
		if !ok {
			continue
		}
		a, b := strings.Fields(pre), strings.Fields(post)
		if len(a) < 6 || len(b) < 2 {
			continue
		}
		out = append(out, Mount{MajMin: a[2], Root: unescape(a[3]), MountPoint: unescape(a[4]), Options: a[5], FSType: b[0], Source: unescape(b[1])})
	}
	return out
}

func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

var (
	reDataMount = regexp.MustCompile(`^/(?:volume|Volume)\d+$|^/volumeUSB\d+/usbshare\d*$|^/mnt/[^/]+$|^/srv/[^/]+$`)
	realFS      = map[string]bool{"ext2": true, "ext3": true, "ext4": true, "xfs": true, "btrfs": true, "zfs": true, "f2fs": true, "jfs": true, "reiserfs": true, "vfat": true, "exfat": true, "ntfs": true, "ntfs3": true, "fuseblk": true}
)

// Volume is a mounted filesystem on a block device.
type Volume struct {
	MountPoint  string   `json:"mount_point"`
	Device      string   `json:"device"`     // the kernel's name for the block device: md2, dm-1, sda1
	Source      string   `json:"source"`     // as mounted: /dev/mapper/cachedev_0, /dev/md2
	Filesystem  string   `json:"filesystem"` // btrfs, ext4, xfs
	Role        string   `json:"role"`       // data (a /volumeN or /mnt/* share volume), system (/), other
	Arrays      []string `json:"arrays"`     // the md arrays under it
	Disks       []string `json:"disks"`      // the whole disks under it
	LVMGroup    string   `json:"lvm_volume_group,omitempty"`
	ReadOnly    bool     `json:"read_only"`
	TotalBytes  *uint64  `json:"total_bytes,omitempty"`
	UsedBytes   *uint64  `json:"used_bytes,omitempty"`
	FreeBytes   *uint64  `json:"free_bytes,omitempty"`
	UsedPercent *float64 `json:"used_percent,omitempty"`
	StatfsError string   `json:"statfs_error,omitempty"`
}

// BlockTree resolves block devices to the md arrays and disks under them, from /sys/block.
type BlockTree struct {
	Sys     string
	dmNames map[string]string // dm name (vg1-volume_1, cachedev_0) -> dm-N
}

// NewBlockTree reads the device-mapper names.
func NewBlockTree(sys string) *BlockTree {
	t := &BlockTree{Sys: sys, dmNames: map[string]string{}}
	dms, _ := filepath.Glob(filepath.Join(sys, "block", "dm-*"))
	for _, d := range dms {
		if name, err := host.ReadString(filepath.Join(d, "dm", "name")); err == nil {
			t.dmNames[name] = filepath.Base(d)
		}
	}
	return t
}

// Resolve names the kernel block device behind a mount source.
func (t *BlockTree) Resolve(source, majmin string) string {
	if strings.HasPrefix(source, "/dev/mapper/") {
		if dm, ok := t.dmNames[strings.TrimPrefix(source, "/dev/mapper/")]; ok {
			return dm
		}
	}
	if strings.HasPrefix(source, "/dev/") {
		rest := strings.TrimPrefix(source, "/dev/")
		if vg, lv, ok := strings.Cut(rest, "/"); ok && !strings.Contains(lv, "/") {
			name := strings.ReplaceAll(vg, "-", "--") + "-" + strings.ReplaceAll(lv, "-", "--")
			if dm, ok := t.dmNames[name]; ok {
				return dm
			}
		}
		base := filepath.Base(source)
		if host.Exists(filepath.Join(t.Sys, "class", "block", base)) || host.Exists(filepath.Join(t.Sys, "block", base)) {
			return base
		}
	}
	if majmin != "" && !strings.HasPrefix(majmin, "0:") {
		if target, err := os.Readlink(filepath.Join(t.Sys, "dev", "block", majmin)); err == nil {
			return filepath.Base(target)
		}
	}
	return ""
}

// Walk follows a device's slaves down to the disks, returning the md arrays it passes, the whole disks it reaches and
// the LVM volume group, if any.
func (t *BlockTree) Walk(dev string) (arrays, disks []string, vg string) {
	seenA, seenD := map[string]bool{}, map[string]bool{}
	var walk func(name string, depth int)
	walk = func(name string, depth int) {
		if depth > 8 {
			return
		}
		if strings.HasPrefix(name, "md") && !seenA[name] {
			seenA[name] = true
			arrays = append(arrays, name)
		}
		if strings.HasPrefix(name, "dm-") && vg == "" {
			if uuid, err := host.ReadString(filepath.Join(t.Sys, "block", name, "dm", "uuid")); err == nil && strings.HasPrefix(uuid, "LVM-") {
				if n, err := host.ReadString(filepath.Join(t.Sys, "block", name, "dm", "name")); err == nil {
					vg = LVMGroupOf(n)
				}
			}
		}
		slaves, _ := os.ReadDir(filepath.Join(t.Sys, "class", "block", name, "slaves"))
		if len(slaves) == 0 {
			slaves, _ = os.ReadDir(filepath.Join(t.Sys, "block", name, "slaves"))
		}
		if len(slaves) == 0 {
			if !strings.HasPrefix(name, "md") && !strings.HasPrefix(name, "dm-") {
				d := DiskOf(name)
				if !seenD[d] {
					seenD[d] = true
					disks = append(disks, d)
				}
			}
			return
		}
		for _, s := range slaves {
			walk(s.Name(), depth+1)
		}
	}
	walk(dev, 0)
	sort.Strings(arrays)
	sort.Strings(disks)
	return arrays, disks, vg
}

// Holders lists the device-mapper devices built on a block device (an md array's LVM physical volume, say).
func (t *BlockTree) Holders(dev string) []string {
	entries, _ := os.ReadDir(filepath.Join(t.Sys, "block", dev, "holders"))
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// VGOfHolder returns the LVM volume group a dm device belongs to.
func (t *BlockTree) VGOfHolder(dm string) string {
	uuid, err := host.ReadString(filepath.Join(t.Sys, "block", dm, "dm", "uuid"))
	if err != nil || !strings.HasPrefix(uuid, "LVM-") {
		return ""
	}
	n, err := host.ReadString(filepath.Join(t.Sys, "block", dm, "dm", "name"))
	if err != nil {
		return ""
	}
	return LVMGroupOf(n)
}

// LVMGroupOf takes the volume group from a device-mapper name, where a single hyphen separates the group from the
// logical volume and hyphens inside names are doubled: vg1-volume_1 -> vg1, my--vg-lv -> my-vg.
func LVMGroupOf(dmName string) string {
	for i := 0; i < len(dmName); i++ {
		if dmName[i] != '-' {
			continue
		}
		if i+1 < len(dmName) && dmName[i+1] == '-' {
			i++
			continue
		}
		return strings.ReplaceAll(dmName[:i], "--", "-")
	}
	return ""
}

// Volumes picks the block-backed filesystems from the host's mount table, one per device.
func Volumes(mounts []Mount, tree *BlockTree) []Volume {
	byDev := map[string]Volume{}
	var order []string
	for _, m := range mounts {
		if !realFS[m.FSType] || !strings.HasPrefix(m.Source, "/dev/") || strings.HasPrefix(m.Source, "/dev/loop") ||
			strings.HasPrefix(m.MountPoint, "/tmp/") || strings.HasPrefix(m.MountPoint, "/run/") {
			continue
		}
		dev := tree.Resolve(m.Source, m.MajMin)
		if dev == "" {
			dev = filepath.Base(m.Source)
		}
		role := "other"
		if reDataMount.MatchString(m.MountPoint) {
			role = "data"
		} else if m.MountPoint == "/" {
			role = "system"
		}
		v := Volume{MountPoint: m.MountPoint, Device: dev, Source: m.Source, Filesystem: m.FSType, Role: role, ReadOnly: hasOpt(m.Options, "ro")}
		old, seen := byDev[dev]
		if seen && !better(v, old) {
			continue
		}
		if !seen {
			order = append(order, dev)
		}
		byDev[dev] = v
	}
	out := make([]Volume, 0, len(order))
	for _, d := range order {
		v := byDev[d]
		v.Arrays, v.Disks, v.LVMGroup = tree.Walk(v.Device)
		if v.Arrays == nil {
			v.Arrays = []string{}
		}
		if v.Disks == nil {
			v.Disks = []string{}
		}
		out = append(out, v)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].MountPoint < out[j].MountPoint })
	return out
}

func better(v, old Volume) bool {
	if (v.Role == "data") != (old.Role == "data") {
		return v.Role == "data"
	}
	if v.Role == "system" && old.Role != "system" {
		return true
	}
	return len(v.MountPoint) < len(old.MountPoint)
}

func hasOpt(opts, want string) bool {
	for _, o := range strings.Split(opts, ",") {
		if o == want {
			return true
		}
	}
	return false
}

// Statfs fills in a volume's sizes, from the first copy of its mount point that is the host filesystem (an explicit
// mount under the host root, or the host's own tree through /proc/1/root).
func Statfs(v *Volume, p host.Paths) {
	var rootStat syscall.Stat_t
	_ = syscall.Stat("/", &rootStat)
	candidates := p.HostCandidates(v.MountPoint)
	if v.MountPoint == "/" && p.Root != "/" {
		candidates = []string{filepath.Join(p.Proc, "1", "root")} // the host's root, not the container's
	}
	last := "not mounted in the container (mount it at " + filepath.Join(p.Root, v.MountPoint) + ":ro)"
	if v.MountPoint == "/" {
		last = "the host's root filesystem is only readable from a privileged container"
	}
	for _, c := range candidates {
		var st syscall.Stat_t
		if err := syscall.Stat(c, &st); err != nil {
			continue
		}
		if p.Root != "/" && st.Dev == rootStat.Dev && v.MountPoint != "/" {
			last = "path is not the host filesystem"
			continue
		}
		var fs syscall.Statfs_t
		if err := syscall.Statfs(c, &fs); err != nil {
			last = err.Error()
			continue
		}
		bs := uint64(fs.Bsize)
		total := fs.Blocks * bs
		free := fs.Bavail * bs
		used := (fs.Blocks - fs.Bfree) * bs
		v.TotalBytes, v.FreeBytes, v.UsedBytes = &total, &free, &used
		if used+free > 0 {
			pct := round2(float64(used) / float64(used+free) * 100)
			v.UsedPercent = &pct
		}
		v.StatfsError = ""
		return
	}
	v.StatfsError = last
}
