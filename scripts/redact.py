#!/usr/bin/env python3
"""Masks what identifies a device in a capture (scripts/capture-host.sh) or a recorded API response.

Usage: redact.py FILE [--names a,b,c] > OUT
  MAC addresses   -> 02:00:00:00:00:NN (consistent within the file)
  IPv4 addresses  -> 192.0.2.N (documentation range; loopback and 0.0.0.0 kept), Docker 172.x -> 172.31.0.N
  serial numbers  -> SERIAL-N, in JSON "serial_number" / "serial" fields and model_serial ids
  LVM UUIDs       -> LVM-REDACTED-N
  hostname        -> nas
  --names         other names to replace with app-N
  A /api/v1/docker answer has its containers' names, images, mounts and networks replaced (nas-agent's own kept).
"""
import json
import re
import sys

args = sys.argv[1:]
names = []
if "--names" in args:
    i = args.index("--names")
    names = [n for n in args[i + 1].split(",") if n]
    del args[i:i + 2]
text = open(args[0], encoding="utf-8", errors="replace").read()


def anonymise_containers(doc):
    """A recorded /api/v1/docker answer: names, images, mounts and networks say what someone runs; replace them."""
    items = doc if isinstance(doc, list) else [doc]
    if not items or not all(isinstance(c, dict) and "image" in c and "state" in c for c in items):
        return None
    nets = {}
    for i, c in enumerate(items, 1):
        if c.get("name") == "nas-agent":
            continue
        app = "app-%d" % i
        c["name"], c["image"], c["version"] = app, "example/%s:latest" % app, ""
        c["id"] = "%012x" % (0xA0000000 + i)
        for k, v in enumerate(c.get("volume_mappings") or [], 1):
            v["container_path"] = "/data%d" % k
            v["host_path"] = "/volume1/docker/%s/data%d" % (app, k)
        for n in c.get("networks") or []:
            if n.get("network") not in ("bridge", "host", "none"):
                n["network"] = nets.setdefault(n["network"], "net-%d" % (len(nets) + 1))
            n["network_id"] = ""
        if c.get("network_mode") not in ("bridge", "host", "none", "default"):
            c["network_mode"] = nets.setdefault(c["network_mode"], "net-%d" % (len(nets) + 1))
    return doc


try:
    _doc = json.loads(text)
    _anon = anonymise_containers(_doc)
    if _anon is not None:
        text = json.dumps(_anon, indent=1)
except ValueError:
    pass

maps = {}


def sub(kind, value, fmt):
    m = maps.setdefault(kind, {})
    if value not in m:
        m[value] = fmt(len(m) + 1)
    return m[value]


def mac(mo):
    v = mo.group(0).lower()
    if v in ("00:00:00:00:00:00", "ff:ff:ff:ff:ff:ff"):
        return v
    return sub("mac", v, lambda n: "02:00:00:00:%02x:%02x" % (n // 256, n % 256))


def ip(mo):
    v = mo.group(0)
    parts = [int(p) for p in v.split(".")]
    if any(p > 255 for p in parts) or v.startswith("127.") or v == "0.0.0.0" or v.startswith("255."):
        return v
    if parts[0] == 172 and 16 <= parts[1] <= 31:
        return sub("dip", v, lambda n: "172.31.%d.%d" % (n // 250, n % 250 + 1))
    return sub("ip", v, lambda n: "192.0.2.%d" % n)


# Serials first, so their values can also be replaced wherever else they appear (ids).
serials = set(re.findall(r'"serial(?:_number)?"\s*:\s*"([^"]+)"', text))
for s in sorted(serials, key=len, reverse=True):
    text = text.replace(s, sub("serial", s, lambda n: "SERIAL%d" % n))
text = re.sub(r"\b[0-9a-fA-F]{2}(?::[0-9a-fA-F]{2}){5}\b", mac, text)
text = re.sub(r"(?<![\d.])(\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3})(?![\d.])", ip, text)
text = re.sub(r"LVM-[A-Za-z0-9]{32,}", lambda mo: sub("lvm", mo.group(0), lambda n: "LVM-REDACTED%d" % n), text)
text = re.sub(r'("hostname"\s*:\s*")[^"]*(")', r"\1nas\2", text)
for n in sorted(names, key=len, reverse=True):
    text = re.sub(r"(?<![\w-])" + re.escape(n) + r"(?![\w-])", sub("name", n, lambda k: "app-%d" % k), text)
sys.stdout.write(text)
