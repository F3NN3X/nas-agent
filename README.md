# nas-agent

A small read-only helper container for **Synology DSM 7.x** and **TerraMaster TOS** NAS boxes. It serves the NAS's
system, storage, disk, network and container data over HTTP, with the routes and response shapes of the
[Unraid Management Agent](https://github.com/tinkerologie/unraid-management-agent)'s `/api/v1/`. A client written for
that agent (such as InfoPanel Studio's Unraid widget) reads a Synology or TerraMaster box unchanged, and gets more than
DSM's Web API or SNMP give: md RAID health and rebuild progress, SMART attributes per disk, per-disk I/O, hwmon
sensors and per-container CPU and memory.

- One static Go binary on Alpine with smartmontools, about 30 MB; images for `linux/amd64` and `linux/arm64`.
- Works on old kernels (DSM 7 runs Linux 4.4) and new ones (TOS 7 runs 6.12), with cgroup v1 and v2.
- **Read-only by design.** There are no write endpoints. Anything other than `GET`, `HEAD` and `OPTIONS` is refused
  with `405`. It mounts the host's `/proc`, `/sys`, volumes and Docker socket read-only.
- Collects on a short interval and serves from a cache, so requests are cheap. The intervals are 5 s for CPU, memory,
  I/O, RAID, volumes and network, 10 s for Docker and 5 min for SMART. SMART uses `smartctl -n standby`, so it never
  wakes a sleeping disk.
- Optional bearer token (`API_TOKEN`), sent the same way as to the Unraid agent: `Authorization: Bearer <token>`.
- Health endpoint, image `HEALTHCHECK`, JSON logs.

Image: `ghcr.io/f3nn3x/nas-agent`: `:latest`, and `:X.Y.Z` / `:vX.Y.Z` per release (e.g. `:0.1.2`). Pin a version in production.

## Deploy on Synology DSM 7.x (Container Manager)

1. In **Container Manager**, make sure it is installed (DSM 7.2+; on DSM 7.0/7.1 the package is called **Docker**).
2. In **File Station**, create the folder `docker/nas-agent` on `volume1` (that is, `/volume1/docker/nas-agent`).
3. Upload [`deploy/synology/docker-compose.yml`](deploy/synology/docker-compose.yml) there. Edit it so `devices:`
   lists your drives: DSM 7 names the bays `sata1`…`sataN` and the M.2 slots `nvme0n1`, `nvme1n1`. A device listed
   that doesn't exist stops the container from starting. Add one `/volumeN:/host/volumeN:ro` line per volume.
4. Create a `.env` file in the same folder from [`deploy/example.env`](deploy/example.env), with a token:
   `API_TOKEN=<a long random string>` (e.g. from `openssl rand -hex 32`).
5. **Container Manager › Project › Create**: name `nas-agent`, path `/volume1/docker/nas-agent`, source
   **Use existing docker-compose.yml**, then **Next › Done**. DSM may warn that the project uses a high-privilege
   setting (host network, capabilities). That is expected.
6. Check it: `http://nas.local:8043/api/v1/health` should answer `{"status":"ok"}`.

Over SSH instead (as an administrator):

```sh
sudo mkdir -p /volume1/docker/nas-agent && cd /volume1/docker/nas-agent
sudo curl -fsSLo docker-compose.yml https://raw.githubusercontent.com/F3NN3X/nas-agent/main/deploy/synology/docker-compose.yml
printf 'API_TOKEN=%s\n' "$(openssl rand -hex 32)" | sudo tee .env >/dev/null && sudo chmod 600 .env
sudo docker compose up -d        # DSM 7.0/7.1: sudo docker-compose up -d
```

## Deploy on TerraMaster TOS (Docker Manager)

1. Install **Docker Manager** from the TOS App Center.
2. Create the folder `/Volume1/docker/nas-agent` (File Manager, or over SSH).
3. Put [`deploy/terramaster/docker-compose.yml`](deploy/terramaster/docker-compose.yml) there. Edit `devices:` to
   list your disks: TOS names them `sda`, `sdb`, …, and `sdza` is the internal system SSD. Add one
   `/VolumeN:/host/VolumeN:ro` line per volume.
4. Create `.env` next to it from [`deploy/example.env`](deploy/example.env), with `API_TOKEN=…`.
5. **Docker Manager › Compose › Create**: point it at that folder, or paste the YAML, and start it. On TOS
   versions without a Compose page, use SSH.
6. Check `http://nas.local:8043/api/v1/health`.

Over SSH:

```sh
mkdir -p /Volume1/docker/nas-agent && cd /Volume1/docker/nas-agent
curl -fsSLo docker-compose.yml https://raw.githubusercontent.com/F3NN3X/nas-agent/main/deploy/terramaster/docker-compose.yml
printf 'API_TOKEN=%s\n' "$(openssl rand -hex 32)" > .env && chmod 600 .env
docker compose up -d
```

On TOS 7 the Docker CLI may not be on the `PATH`. It lives at `/Volume1/@apps/DockerEngine/dockerd/bin/docker`.

To remove it on either box: `docker compose down` in the folder (or delete the project in the UI), then delete
the folder.

## In InfoPanel Studio (or any Unraid-agent client)

Address: **`http://nas.local:8043/api/v1/`** (your NAS's name or address, port 8043, ending in `/api/v1/`).
Token: the `API_TOKEN` from `.env`, as the connection's credential. The client sends it as
`Authorization: Bearer <token>`.

## What it needs, and why

| Mount / setting | Why |
| --- | --- |
| `network_mode: host` | NIC counters, link speed and addresses are the host's. A client matches the LAN interface by its IP. Without host networking, counters still come from `/host/proc/1/net/dev`, and addresses from the host's routing table. |
| `/proc:/host/proc:ro` | CPU, memory, load, uptime, `/proc/mdstat`, `/proc/diskstats`, the host's mount table, swaps, network counters |
| `/sys:/host/sys:ro` | md array state and sync progress (`/sys/block/md*/md`), the LVM/device-mapper stack, disk models and sizes, hwmon sensors, NIC link state, DMI model |
| `/var/run/docker.sock:ro` | Containers, with CPU, memory, network and block I/O (only `GET` requests are sent) |
| `/volumeN:/host/volumeN:ro` (DSM), `/VolumeN:/host/VolumeN:ro` (TOS) | Free space (`statfs`) per volume. Alternatively a privileged container reads it through `/host/proc/1/root`. |
| `/etc.defaults:/host/etc.defaults:ro` (DSM) | DSM version (`VERSION`) and model (`synoinfo.conf`). The model also comes from `/proc/sys/kernel/syno_hw_version`. |
| `/etc/issue:/host/etc/issue:ro` (TOS) | TOS version (`TOS Version: 7.0.1341`). The model comes from DMI. |
| `devices:` per disk + `cap_add: SYS_RAWIO` | SMART on SATA/SAS disks (ATA pass-through needs `CAP_SYS_RAWIO`) |
| `cap_add: SYS_ADMIN` + `/dev/nvmeXn1` | SMART on NVMe drives (the kernel only allows NVMe admin commands with `CAP_SYS_ADMIN`) |
| `privileged: true` | The fallback when the above isn't enough on your box. It also lets the agent read host files through `/proc/1/root` without the extra mounts. |

The least privilege that works is the default in both compose files, tested on two boxes:

| Box | Disks | What SMART needed |
| --- | --- | --- |
| DS920+, DSM 7.4.1, kernel 4.4, Docker 24 | 4 SATA (`sata1`–`sata4`), 2 M.2 NVMe (`nvme0n1`, `nvme1n1`) | `devices:` for all six, `SYS_RAWIO` (SATA) and `SYS_ADMIN` (NVMe) |
| F4-424 Pro, TOS 7.0, kernel 6.12, Docker 29 | 4 SATA (`sda`–`sdd`), internal system NVMe SSD (named `sdza` by TOS) | `devices:` for all five, `SYS_RAWIO` (SATA) and `SYS_ADMIN` (the NVMe system SSD, read with `-d nvme`) |

Neither needed `privileged`. Without the devices or capabilities, everything except SMART still works, and
`/api/v1/disks` says why in `smart_error`.

### Settings (environment)

| Variable | Default | |
| --- | --- | --- |
| `API_TOKEN` | empty | Require `Authorization: Bearer <token>` on every route except `/api/v1/health` |
| `PORT` / `LISTEN` | `8043` / `:8043` | `LISTEN=192.0.2.10:8043` binds one address only |
| `COLLECT_INTERVAL` | `5s` | CPU, memory, I/O, RAID, volumes, sensors, network |
| `DOCKER_INTERVAL` | `10s` | Containers and their stats |
| `SMART_INTERVAL` | `5m` | smartctl per disk (`-n standby`) |
| `SMART` / `DOCKER` | `on` | `off` to skip either |
| `SMART_DEVICE_TYPE` | auto | Passed to smartctl as `-d` for non-NVMe disks (e.g. `sat`) |
| `POOL_LEVELS` | empty | Name a pool's level where md can't tell (`vg1=shr`; see below) |
| `NAS_PLATFORM`, `NAS_MODEL`, `NAS_OS_VERSION` | detected | Override detection |
| `HOST_PROC`, `HOST_SYS`, `HOST_ROOT`, `HOST_DEV` | `/host/proc`, `/host/sys`, `/host`, `/dev` | Where the host's trees are mounted |
| `LOG_LEVEL`, `LOG_FORMAT` | `info`, `json` | `debug` logs every request; `text` for plain logs |

## How NAS storage maps onto Unraid's array

Unraid has one array of data disks plus parity disks. A NAS has md RAID arrays, usually under LVM, with btrfs or
ext4 volumes on top. nas-agent maps them like this, and does not pretend:

- **Pools.** Each LVM volume group over md arrays is a pool (DSM `vg1`, TOS `vg0`). So is a lone md array. Several md
  arrays in one group is **SHR** on DSM (`shr`, or `shr2` with RAID 6 layers) or **TRAID** on TOS (`traid`,
  `traid2`): one array per disk-size layer. A pool with one array reports that array's md level (`raid1`, `raid5`,
  `raid6`, `raid10`, `raidF1`). SHR on equal-size disks is a single md array, and nothing in `/proc` or `/sys`
  distinguishes it from plain RAID 5. Set `POOL_LEVELS=vg1=shr` if you know it is SHR. `level_source` says where each
  level came from (`md`, `lvm` or `POOL_LEVELS`).
- **`/api/v1/array`** is every data pool together: capacity from `statfs` on the volumes, `state` `STARTED`,
  `DEGRADED` (nas-agent's addition) or `STOPPED`, and `level` (the pool's, or `mixed`). `num_disks` counts member
  disks plus missing slots.
- **Parity fields only where there is parity.** `parity_valid`, `num_parity_disks`, `parity_check_status` and
  `parity_check_progress` appear when a pool is RAID 4/5/6 (or SHR/TRAID on them). `num_parity_disks` is the parity
  disks' worth (1 for RAID 5, 2 for RAID 6). With mirrors only (RAID 1, two-disk SHR), they are absent, and
  `redundancy_valid`, `sync_action` and `sync_progress_percent` say the same for any level. `parity_check_status` is
  the md sync action (`check`, `resync`, `recovery`, `repair`, `reshape`) and is absent when idle.
  `parity_valid` is false when the pool is degraded, or when the last check found mismatches.
- **Disks.** Data pool members are named `disk1`…`diskN` (by pool, then bay), with `role: "data"` and their `pool`.
  SSD-cache members are `cache`, `cache2` (`role: "cache"`). OS-only disks (TOS's internal `sdza`) keep their device
  name with `role: "system"`, and others are `unassigned`. `status` is `DISK_OK`, `DISK_DSBL` (failed out of md),
  `DISK_INVALID` (being rebuilt) or `DISK_NP`: an empty slot in a degraded pool appears as a disk with that status, as
  Unraid shows an empty slot. Member disks of a pool have no per-disk filesystem, so `used_bytes`/`free_bytes` are
  absent. The volumes carry them.
- **System arrays.** DSM's `md0` (root) and `md1` (swap) span every bay with 16 slots reserved (`[16/4]`), and TOS's
  `md9`/`md8` live on the internal SSD. They have `role` `system` / `swap` in `/api/v1/nas/raid`, stay out of the
  array, and their reserved empty slots don't count as degraded.

## Routes

All `GET`. Errors use the Unraid agent's shape: `{"success": false, "error_code": "NOT_FOUND", "message": "…", "timestamp": "…"}`.

| Route | |
| --- | --- |
| `/api/v1/health` | `{"status":"ok"}`, never needs the token |
| `/api/v1/system` | Host, OS version, model, uptime, CPU (total, per core, model, cores, MHz, temperature), RAM and swap, temperatures, fans |
| `/api/v1/array` | Data storage as one array: state, capacity, parity or redundancy, sync progress, and `pools` |
| `/api/v1/disks`, `/api/v1/disks/{id}` | Every disk (or one, by device `sata1`, name `disk1` or id `model_serial`): role, md status, SMART, temperature, spin state, I/O counters and rates |
| `/api/v1/network` | Every interface (container veths left out): address, MAC, link, speed, counters, rates, `kind`, `physical` |
| `/api/v1/docker`, `/api/v1/docker/{id}` | Every container (or one, by name or id), with CPU %, memory, network and block I/O, ports, mounts, restart policy |
| `/api/v1/nas` | The route list, agent version and each data source's status |
| `/api/v1/nas/platform` | Which NAS this is (synology, terramaster, linux), model, OS version, and which files said so |
| `/api/v1/nas/raid` | Every md array: level, members and their state, `[n/m]`, degraded, resync/rebuild progress, speed and ETA, mismatch count, role, pool, volumes |
| `/api/v1/nas/pools` | The pools: level, md arrays, disks, missing disks, state (`normal`, `degraded`, `rebuilding`, `resyncing`, `checking`, `inactive`), capacity |
| `/api/v1/nas/volumes` | Mounted filesystems: mount point, device, filesystem, md arrays and disks under it, LVM group, size, used, free |
| `/api/v1/nas/smart`, `/api/v1/nas/smart/{id}` | smartctl's reading per disk: health, attributes, temperature, power-on hours, error count, NVMe health log, standby |
| `/api/v1/nas/diskio` | Per device (disks, md, dm): bytes, operations, rates, utilisation, in-flight |
| `/api/v1/nas/cpu` | Model, per-core usage, load average, temperature |
| `/api/v1/nas/memory` | RAM and swap |
| `/api/v1/nas/network` | Physical interfaces only |
| `/api/v1/nas/sensors` | hwmon and thermal-zone temperatures, fans, voltages |

Example shapes, abbreviated, from a DS920+ running nas-agent 0.1.1 (redacted). The full recorded responses of every
route, from that DS920+ and from an F4-424 Pro, are in [`testdata/responses`](testdata/responses).

```jsonc
// GET /api/v1/system
{ "hostname": "nas", "version": "7.4.1-90080 Update 2", "agent_version": "0.1.1", "uptime_seconds": 12196,
  "cpu_usage_percent": 3.3, "cpu_model": "Intel(R) Celeron(R) J4125 CPU @ 2.00GHz", "cpu_cores": 4, "cpu_threads": 4,
  "cpu_per_core_usage": { "cpu0": 4.1, "cpu1": 2, "cpu2": 3, "cpu3": 4 }, "cpu_temp_celsius": 35,
  "ram_usage_percent": 55.4, "ram_total_bytes": 12385910784, "server_model": "DS920+", "motherboard_temp_celsius": null,
  "temperatures": [ { "name": "coretemp_Physical_id_0", "value_celsius": 35, "sensor_type": "cpu", "source": "coretemp",
                      "label": "Physical id 0", "max_celsius": 105, "critical_celsius": 105 } ],
  "fans": [], "platform": "synology", "os_name": "DSM", "os_display": "DSM 7.4.1-90080 Update 2",
  "load_average": [0.46, 0.38, 0.31], "timestamp": "2026-11-30T23:10:59Z" }

// GET /api/v1/array
{ "state": "STARTED", "used_percent": 25, "free_bytes": 8983075463168, "total_bytes": 11976774008832,
  "used_bytes": 2993698545664, "parity_valid": true, "num_disks": 6, "num_data_disks": 5, "num_parity_disks": 1,
  "capacity_sampled_at": "2026-11-30T23:10:59Z", "level": "mixed", "degraded": false, "redundancy_valid": true,
  "platform": "synology",
  "pools": [ { "name": "vg1", "level": "raid5", "level_source": "md", "layout": "md+lvm", "arrays": ["md2"],
               "md_levels": ["raid5"], "disks": ["sata1", "sata2", "sata3", "sata4"], "missing_disks": 0, "state": "normal",
               "degraded": false, "parity_disks": 1, "mismatch_count": 0, "volumes": ["/volume1"],
               "total_bytes": 11507763576832, "used_bytes": 2941256806400, "free_bytes": 8566506770432 },
             { "name": "vg2", "level": "raid1", "arrays": ["md3"], "disks": ["nvme0n1", "nvme1n1"], "volumes": ["/volume2"], "…": "…" } ] }

// GET /api/v1/disks (one entry)
{ "id": "ST4000VN008-2DR166_SERIAL1", "device": "sata1", "name": "disk1", "status": "DISK_OK", "size_bytes": 4000787030016,
  "temperature_celsius": 28, "smart_status": "PASSED", "smart_errors": 0, "role": "data", "spin_state": "active",
  "smart_attributes": { "5": { "id": 5, "name": "Reallocated_Sector_Ct", "value": 100, "worst": 100, "threshold": 10, "raw_value": "0" } },
  "power_on_hours": 41983, "read_bytes": 1485652992, "write_bytes": 3799756288, "read_bytes_per_sec": 69579.7,
  "write_bytes_per_sec": 224701.4, "io_utilization_percent": 10.7, "transport": "sata", "rotational": true,
  "pool": "vg1", "arrays": ["md0", "md1", "md2"], "timestamp": "2026-11-30T23:10:59Z" }

// GET /api/v1/nas/raid (one entry, from a test fixture: RAID 5 rebuilding onto a replacement disk)
{ "name": "md0", "state": "active", "level": "raid5", "members": [ { "device": "sdc4", "disk": "sdc", "slot": 3, "state": "faulty", "faulty": true },
  { "device": "sde4", "disk": "sde", "slot": 4, "state": "rebuilding" } ], "raid_disks": 4, "active_disks": 3,
  "status_map": "UUU_", "degraded": true, "missing_disks": 1, "sync_action": "recovery", "sync_progress_percent": 12.6,
  "sync_finish_minutes": 1440.5, "sync_speed_kb_per_sec": 197312, "role": "data", "pool": "vg0", "volumes": ["/Volume1"] }
```

### Unraid plugin fields covered

InfoPanel's Unraid widget reads these, and all are served with the same names and types:

| Route | Fields |
| --- | --- |
| `system` | `hostname`, `version`, `cpu_usage_percent`, `ram_usage_percent`, `cpu_temp_celsius`, `uptime_seconds` |
| `array` | `state`, `used_percent`, `free_bytes`, `total_bytes`, `num_data_disks`; `parity_valid`, `parity_check_status`, `parity_check_progress`, `num_parity_disks` where parity applies |
| `network` | `name`, `ip_address` (matched against the connection's host), `rx_bytes_per_sec`, `tx_bytes_per_sec`, `errors_received`, `errors_sent` |
| `disks` | `id`, `name`, `model`, `mount_point`, `device`, `role`, `status`, `temperature_celsius`, `smart_status`, `smart_errors`, `spin_state`, `used_bytes`, `free_bytes` (non-pool disks), `read_bytes`, `write_bytes`, `timestamp` (the I/O counters' sample time, for rates) |
| `docker` | `name`, `image`, `state`, `status`, `cpu_percent`, `memory_usage_bytes` |

The Unraid widget names its fallback interface `br0`. On a NAS the address is on `eth0`, `bond0` or DSM's `ovs_eth0`,
so it matches by IP: use the NAS's address (not a name that resolves elsewhere) in the connection.

Not served: the Unraid agent's write routes (array start/stop, container and VM control), shares, VMs, UPS, plugins,
notifications, the WebSocket, MCP and Prometheus endpoints.

## Platform detection

At start-up and hourly, the agent reads the host's files and reports which ones answered in `/api/v1/nas/platform`:

- **DSM:** `/proc/sys/kernel/syno_hw_version` (model), `/etc.defaults/VERSION` (`productversion`, `buildnumber`,
  `smallfixnumber`), `/etc/synoinfo.conf` or `/etc.defaults/synoinfo.conf` (`upnpmodelname`).
- **TOS:** `/etc/issue` (`TOS Version: …`, TOS 6/7), the DMI vendor (TerraMaster's firmware writes `retsamarret`),
  and the DMI product name (`000-F4424Pro-…` becomes `F4-424 Pro`). Older TOS releases: a handful of candidate
  version files. Set `NAS_MODEL` / `NAS_OS_VERSION` if detection misses.
- **Anything else:** `/etc/os-release` and DMI.

## Development

```sh
go test ./...                     # parsers, the collector over captured DSM and TOS trees, the API
go build -o nas-agent . && HOST_ROOT=/ ./nas-agent   # run on any Linux host against its own /proc and /sys
docker build -t nas-agent .       # the image
```

`testdata/hosts/*.txt` are real `/proc` and `/sys` captures from a DS920+ and an F4-424 Pro, redacted. They were made
with `scripts/capture-host.sh` (read-only, run on the NAS) and `scripts/redact.py`, which masks MACs, IPs, serials,
LVM UUIDs and the hostname. `testdata/mdstat`, `testdata/smartctl` and `testdata/docker` hold edge cases: SHR layers,
degraded with a rebuild, RAID 6 resync, delayed resync on an auto-read-only mirror, RAID 0, linear, inactive, a failing
disk, a sleeping disk, cgroup v1 and v2 container stats.

## Credits

The API (routes, field names and meanings, error shape) follows the
[Unraid Management Agent](https://github.com/tinkerologie/unraid-management-agent) by Ruaan Deysel and its
contributors (MIT licence), used as a specification. No code was copied from it. smartctl is from
[smartmontools](https://www.smartmontools.org) (GPL-2.0), installed from Alpine's package in the image and run as a
separate program.

## Licence

MIT, see [LICENSE](LICENSE).
