#!/bin/sh
# Prints the /proc, /sys and /etc files nas-agent reads, as one text bundle for test fixtures:
#   === f <path>      a file, its content follows
#   === l <path> <target>   a symlink (sysfs block devices point into /sys/devices)
#   === d <path>      a directory that only needs to exist (holders/, slaves/, a NIC's device link)
# Run it on the NAS (read-only; it writes nothing):  ssh nas 'sh -s' < scripts/capture-host.sh > host.txt
# then redact it:  python3 scripts/redact.py host.txt > testdata/hosts/<name>.txt
# It skips serial numbers, the IP route tables and the system serial; redact.py masks MACs, IPs and hostnames.

f() { [ -r "$1" ] && [ -f "$1" ] || return 0; printf '=== f %s\n' "$1"; cat "$1" 2>/dev/null; printf '\n'; }
d() { [ -e "$1" ] && printf '=== d %s\n' "$1"; return 0; }
l() { [ -L "$1" ] && printf '=== l %s %s\n' "$1" "$(readlink "$1")"; return 0; }

for p in mdstat diskstats stat meminfo loadavg uptime cpuinfo swaps sys/kernel/osrelease sys/kernel/syno_hw_version; do f /proc/$p; done
printf '=== f /proc/sys/kernel/hostname\nnas\n'
printf '=== f /proc/1/mountinfo\n'
awk '{ for (i = 1; i <= NF; i++) if ($i == "-") { fs = $(i+1); src = $(i+2) } }
     src ~ /^\/dev\// && fs ~ /^(ext[234]|xfs|btrfs|vfat|exfat|ntfs3?|f2fs)$/ && $5 !~ /@docker|DockerEngine|@appstore|@apps\// && $5 ~ /^\/[^\/]*(\/[^\/]+)?$/' /proc/1/mountinfo 2>/dev/null ||
awk '{ for (i = 1; i <= NF; i++) if ($i == "-") { fs = $(i+1); src = $(i+2) } }
     src ~ /^\/dev\// && fs ~ /^(ext[234]|xfs|btrfs|vfat|exfat|ntfs3?|f2fs)$/ && $5 !~ /@docker|DockerEngine|@appstore|@apps\// && $5 ~ /^\/[^\/]*(\/[^\/]+)?$/' /proc/self/mountinfo
printf '\n'
f /proc/1/net/dev || true
[ -r /proc/1/net/dev ] || { printf '=== f /proc/1/net/dev\n'; cat /proc/net/dev; printf '\n'; }

for b in /sys/block/*; do
  n=${b##*/}
  case $n in loop*|ram*|zram*|synoboot|sr*|nbd*|iscsi*) continue ;; esac
  l "$b"
  for x in size queue/rotational removable device/model device/vendor device/firmware_rev; do f "$b/$x"; done
  for x in "$b"/holders/* "$b"/slaves/*; do [ -e "$x" ] && d "$x"; done
  for p in "$b"/"$n"*; do [ -f "$p/partition" ] && { d "$p"; f "$p/partition"; }; done
  if [ -d "$b/md" ]; then
    for x in array_state level sync_action sync_completed sync_speed degraded mismatch_cnt raid_disks; do f "$b/md/$x"; done
  fi
  if [ -d "$b/dm" ]; then f "$b/dm/name"; f "$b/dm/uuid"; fi
done
for c in /sys/class/block/*; do
  n=${c##*/}
  case $n in loop*|ram*|zram*|synoboot*|sr*|nbd*|iscsi*) continue ;; esac
  [ -f "$c/partition" ] && { d "$c"; for x in "$c"/holders/*; do [ -e "$x" ] && d "$x"; done; }
done

for h in /sys/class/hwmon/hwmon*; do
  for dir in "$h" "$h/device"; do
    f "$dir/name"
    for x in "$dir"/temp*_input "$dir"/temp*_label "$dir"/temp*_max "$dir"/temp*_crit "$dir"/fan*_input "$dir"/fan*_label "$dir"/in*_input "$dir"/in*_label; do f "$x"; done
  done
done
for z in /sys/class/thermal/thermal_zone*; do f "$z/type"; f "$z/temp"; done

for n in /sys/class/net/*; do
  for x in address operstate speed mtu duplex carrier; do f "$n/$x"; done
  d "$n/device"; d "$n/bridge"; d "$n/bonding"
done
for x in sys_vendor board_vendor product_name board_name; do f /sys/class/dmi/id/$x; done

f /etc.defaults/VERSION
[ -r /etc/synoinfo.conf ] && { printf '=== f /etc/synoinfo.conf\n'; grep -E '^(upnpmodelname|unique|company_title)=' /etc/synoinfo.conf; printf '\n'; }
[ -r /etc/issue ] && grep -q 'TOS Version' /etc/issue && { printf '=== f /etc/issue\n'; grep 'TOS Version' /etc/issue; printf '\n'; }
f /etc/os-release
exit 0
