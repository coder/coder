#!/usr/bin/env python3
"""Markdown evidence report: one row per run and per-arm stats grouped by the
CPU type of the job that set the wall time. Usage: report.py runs.tsv jobs.jsonl"""
import json, statistics, sys
from collections import defaultdict
from datetime import datetime
PRICE = {"depot-ubuntu-22.04-8": 0.024, "depot-ubuntu-22.04-16": 0.048, "depot-ubuntu-22.04-32": 0.096}
# r1/r2 ran before the harness printed the CPU model. Inferred from coderd
# elapsed at 8x4 (Intel 503-551 s, AMD 361-366 s) or rest-job gotestsum.
INFERRED = {47920348241: "I", 47922787105: "I", 47920368917: "A", 47920387144: "A", 47920405155: "A",
            47920434590: "A", 47922805379: "A", 47922824781: "A", 47922887472: "I"}
def t(s): return datetime.fromisoformat(s.replace("Z", "+00:00"))
def cpu(m): return "?" if not m else ("AMD" if "AMD" in m else "Intel")
runs = [l.rstrip("\n").split("\t") for l in open(sys.argv[1]) if l.strip()]
jobs = defaultdict(list)
for l in open(sys.argv[2]):
    d = json.loads(l); jobs[d["run"]].append(d)
groups = defaultdict(list)
print("| round | arm | run | limiting job CPU | wall s | gotestsum s (limiting job) | coderd pkg s | coderd job s | cost $ | idle % mean / busiest 30 s | result |")
print("|---|---|---|---|---|---|---|---|---|---|---|")
for rnd, arm, rid, _ in runs:
    js = jobs.get(int(rid), [])
    if not js: continue
    meta = {j["job"]: json.load(open(j["log"].replace(".log", ".json"))) for j in js}
    wall = (max(t(m["completed_at"]) for m in meta.values()) - min(t(m["started_at"]) for m in meta.values())).total_seconds()
    cost = sum(j["job_s"] / 60 * PRICE[j["labels"][0]] for j in js)
    lim = max(js, key=lambda j: j["job_s"])
    cj = next((j for j in js if meta[j["job"]]["name"].endswith("-coderd")), None)
    c = cpu(lim.get("cpu_model"))
    if c == "?" and int(rid) in INFERRED: c = INFERRED[int(rid)] .replace("I", "Intel*").replace("A", "AMD*") if len(INFERRED[int(rid)]) == 1 else c
    cod = next((x[1] for j in js for x in (j.get("top") or []) if x[0] == "coderd"), None)
    fails = sorted({f.split()[0] for j in js for f in (j.get("test_fail") or [])})
    ok = all(j.get("conclusion") == "success" for j in js)
    res = "ok" if ok else ("FAIL " + ", ".join(fails) if fails else "harness error")
    cp = lim.get("cpu") or {}
    print(f"| {rnd} | {arm} | [{rid}](https://github.com/coder/coder/actions/runs/{rid}) | {c} | {wall:.0f} | {lim.get('done_s') or 0:.0f} | {cod or 0:.0f} | {cj['job_s'] if cj else '':} | {cost:.2f} | {cp.get('idle_mean')} / {cp.get('idle_min30')} | {res} |")
    if ok:
        groups[(arm, c.rstrip("*"))].append((wall, lim.get("done_s"), cost))
# split and split8 run the same rest job (only the coderd job differs), and
# the rest job sets their wall time, so they pool into the shipped config.
for c in ("AMD", "Intel"):
    groups[("this PR (split + split8 rest job)", c)] = groups.get(("split", c), []) + groups.get(("split8", c), [])
print()
print("| arm | CPU | runs | wall median (range) s | gotestsum median (range) s | cost median $ |")
print("|---|---|---|---|---|---|")
for (arm, c), v in sorted(groups.items()):
    w = [x[0] for x in v]; d = [x[1] for x in v]; co = [x[2] for x in v]
    print(f"| {arm} | {c} | {len(v)} | {statistics.median(w):.0f} ({min(w):.0f}-{max(w):.0f}) | {statistics.median(d):.0f} ({min(d):.0f}-{max(d):.0f}) | {statistics.median(co):.2f} |")
