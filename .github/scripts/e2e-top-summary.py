"""Summarize `top -b -c` samples into CPU use per process group (temporary)."""
import re
import statistics
import sys

GROUPS = [
    ("coderd", re.compile(r"coder\S* server")),
    ("agent", re.compile(r" agent --no-reap")),
    ("postgres", re.compile(r"postgres")),
    ("browser", re.compile(r"chrom|headless")),
    ("node", re.compile(r"node")),
]

samples = []
cur = None
for line in open(sys.argv[1], errors="replace"):
    if line.startswith("top - "):
        cur = {"t": line.split()[2], "idle": None, "groups": {}}
        samples.append(cur)
        continue
    if cur is None:
        continue
    m = re.match(r"%Cpu\(s\):.*?([\d.]+) id,\s*([\d.]+) wa", line)
    if m:
        cur["idle"] = float(m.group(1))
        cur["wa"] = float(m.group(2))
        continue
    f = line.split(None, 11)
    if len(f) < 12 or not f[0].isdigit():
        continue
    cpu = float(f[8].replace(",", "."))
    name = "other"
    for g, rx in GROUPS:
        if rx.search(f[11]):
            name = g
            break
    cur["groups"][name] = cur["groups"].get(name, 0.0) + cpu

samples = [s for s in samples[1:] if s["idle"] is not None]
names = [g for g, _ in GROUPS] + ["other"]
print("time busy% wa% " + " ".join(n + "%" for n in names))
for s in samples:
    vals = " ".join(f"{s['groups'].get(n, 0.0):.0f}" for n in names)
    print(f"{s['t']} {100 - s['idle']:.0f} {s['wa']:.0f} {vals}")
if samples:
    busy = [100 - s["idle"] for s in samples]
    print(f"samples={len(samples)} busy_mean={statistics.mean(busy):.0f} busy_p90={sorted(busy)[int(len(busy) * 0.9)]:.0f}")
    for n in names:
        v = [s["groups"].get(n, 0.0) for s in samples]
        print(f"{n}: mean={statistics.mean(v):.0f}% max={max(v):.0f}% (100% = one core)")
