#!/usr/bin/env python3
"""Per-run table and per-(arm, CPU) stats. Usage: table.py runs.tsv jobs.jsonl"""
import json, statistics, sys
from collections import defaultdict
from datetime import datetime
PRICE = {"depot-ubuntu-22.04-8": 0.024, "depot-ubuntu-22.04-16": 0.048, "depot-ubuntu-22.04-32": 0.096}
def t(s): return datetime.fromisoformat(s.replace("Z", "+00:00"))
def cpu(m):
    if not m: return "?"
    return "A" if "AMD" in m else ("I" if "Intel" in m else "?")
runs = [l.rstrip("\n").split("\t") for l in open(sys.argv[1]) if l.strip()]
jobs = defaultdict(list)
for l in open(sys.argv[2]):
    d = json.loads(l); jobs[d["run"]].append(d)
stats = defaultdict(list)
print("round arm run cpu wall_s cost ok | per job: name job_s done_s coderd_el last_pkg@t idle_mean idle_min30 ran")
for rnd, arm, rid, _ in runs:
    js = sorted(jobs.get(int(rid), []), key=lambda j: j["job"])
    if not js: continue
    jj = {j["job"]: json.load(open(j["log"].replace(".log", ".json"))) for j in js}
    wall = (max(t(x["completed_at"]) for x in jj.values()) - min(t(x["started_at"]) for x in jj.values())).total_seconds()
    cost = sum(j["job_s"] / 60 * PRICE.get(j["labels"][0], 0) for j in js)
    ok = all(j.get("conclusion") == "success" for j in js)
    c = "+".join(cpu(j.get("cpu_model")) for j in js)
    parts = []
    for j in js:
        name = jj[j["job"]]["name"].replace("test-go-race-pg", "race")
        cod = next((x[1] for x in (j.get("top") or []) if x[0] == "coderd"), None)
        cp = j.get("cpu") or {}
        parts.append(f"{name} {j.get('job_s')} {j.get('done_s')} {cod} {j.get('last_pkg')} {cp.get('idle_mean')} {cp.get('idle_min30')} {j.get('ran')} fails={j.get('test_fail') or ''}")
    print(rnd, arm, rid, c, wall, round(cost, 3), ok, "|", " || ".join(parts))
    if ok:
        stats[(arm, c)].append((wall, cost, max(j.get("done_s") or 0 for j in js)))
print()
print("arm cpu n wall_med wall_min wall_max done_med cost_med")
for (arm, c), v in sorted(stats.items()):
    w = [x[0] for x in v]; co = [x[1] for x in v]; d = [x[2] for x in v]
    print(arm, c, len(v), statistics.median(w), min(w), max(w), round(statistics.median(d), 1), round(statistics.median(co), 3))
