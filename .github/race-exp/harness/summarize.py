#!/usr/bin/env python3
"""Join runs.tsv with parsed job summaries (jobs.jsonl) into one row per run and per-arm stats.

Usage: summarize.py runs.tsv jobs.jsonl
"""
import json, statistics, sys
from collections import defaultdict
from datetime import datetime

PRICE = {"depot-ubuntu-22.04-8": 0.024, "depot-ubuntu-22.04-16": 0.048, "depot-ubuntu-22.04-32": 0.096}

def t(s):
    return datetime.fromisoformat(s.replace("Z", "+00:00"))

runs = [l.rstrip("\n").split("\t") for l in open(sys.argv[1]) if l.strip()]
jobs = defaultdict(list)
for l in open(sys.argv[2]):
    d = json.loads(l)
    jobs[d["run"]].append(d)
rows = []
for rnd, arm, rid, _ in runs:
    js = jobs.get(int(rid), [])
    if not js:
        continue
    jj = [json.load(open(j["log"].replace(".log", ".json"))) for j in js]
    wall = (max(t(j["completed_at"]) for j in jj) - min(t(j["started_at"]) for j in jj)).total_seconds()
    cost = sum(j["job_s"] / 60 * PRICE.get((j["labels"] or ["?"])[0], 0) for j in js)
    main = next(j for j in js if j.get("labels") and j["job"] == min(x["job"] for x in js)) if len(js) == 1 else None
    row = {"round": rnd, "arm": arm, "run": rid, "wall_s": wall, "cost": round(cost, 3),
           "ok": all(j.get("conclusion") == "success" for j in js),
           "jobs": [{k: j.get(k) for k in ("job_s", "step_s", "done_s", "cached", "ran", "p", "parallel", "last_pkg", "top", "cpu", "test_fail", "pkg_fail", "conclusion", "nonce")} for j in sorted(js, key=lambda j: -(j.get("job_s") or 0))]}
    rows.append(row)
for r in rows:
    j = r["jobs"]
    print(r["round"], r["arm"], r["run"], "wall", r["wall_s"], "cost", r["cost"], "ok", r["ok"])
    for x in j:
        print("   job", x["job_s"], "step", x["step_s"], "done", x["done_s"], "cached", x["cached"], "ran", x["ran"], f"{x['p']}x{x['parallel']}", "last", x["last_pkg"], "top3", [tuple(y) for y in (x["top"] or [])[:3]], "cpu", x["cpu"], "fail", x["test_fail"], x["pkg_fail"])
by = defaultdict(list)
for r in rows:
    by[r["arm"]].append(r)
print()
print("arm n ok wall_med wall_min wall_max done_max_med cost_med")
for arm, rs in by.items():
    w = [r["wall_s"] for r in rs if r["ok"]]
    d = [max((x["done_s"] or 0) for x in r["jobs"]) for r in rs if r["ok"]]
    c = [r["cost"] for r in rs if r["ok"]]
    if w:
        print(arm, len(rs), len(w), statistics.median(w), min(w), max(w), statistics.median(d), round(statistics.median(c), 3))
