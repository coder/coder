#!/usr/bin/env python3
"""Summarize CI speed from the files fetch.py writes.

Usage: python3 analyze.py DATA_DIR

Prints, for first-attempt green PR runs (reruns reset run_started_at, so they
are excluded):
  - wait for the `required` check (p50/p90) and which required job finished last
  - per-job duration p50/p90 and queue time (a Gantt in numbers)
  - the slowest steps of the big jobs
  - runner cost per PR run at Depot list prices (documented, not Coder's contract)

Lessons baked in from an adversarial review of the first report:
  - keep PR and push runs apart (push runs differ: -count=1, Pixel auto-review);
  - never split before/after a workflow change by date alone; read the
    effective setting from each job log (stale PR bases keep the old config);
  - compare total job time grouped by cache level, not one package's time.
"""
import collections
import json
import os
import statistics as st
import sys
from datetime import datetime

# Keep in sync with `required.needs` in .github/workflows/ci.yaml.
REQUIRED = {
    "fmt", "lint", "lint-docs", "lint-actions", "gen", "test-go-pg (ubuntu-latest)",
    "test-go-pg (windows-2022)", "test-go-pg (macos-latest)", "test-go-pg-17",
    "test-go-race-pg", "test-js", "test-e2e", "offlinedocs", "sqlc-vet", "check-build",
}
# USD per minute, from depot.dev/docs/github-actions/runner-types (documented).
DEPOT_PRICE = {
    "depot-ubuntu-22.04-4": 0.012, "depot-ubuntu-22.04-8": 0.024, "depot-ubuntu-24.04-8": 0.024,
    "depot-ubuntu-22.04-16": 0.048, "depot-ubuntu-24.04-16": 0.048, "depot-ubuntu-22.04-64": 0.192,
    "depot-windows-2022-16": 0.064, "depot-macos-latest": 0.08,
}


def ts(s):
    return datetime.fromisoformat(s.replace("Z", "+00:00")) if s else None


def pct(v, f):
    v = sorted(v)
    return v[min(int(len(v) * f), len(v) - 1)]


def minutes(a, b):
    return (ts(b) - ts(a)).total_seconds() / 60


def main():
    data = sys.argv[1]
    runs = {}
    for line in open(os.path.join(data, "runs.jsonl")):
        if line.strip():
            r = json.loads(line)
            runs[r["id"]] = r
    jobs = collections.defaultdict(list)
    for line in open(os.path.join(data, "alljobs.jsonl")):
        j = json.loads(line)
        jobs[j["run"]].append(j)

    pr = [
        rid for rid, r in runs.items()
        if r["event"] == "pull_request" and r["conclusion"] == "success"
        and r["run_attempt"] == 1 and rid in jobs
    ]

    waits, last = [], collections.Counter()
    per_job = collections.defaultdict(lambda: {"dur": [], "queue": []})
    steps = collections.defaultdict(lambda: collections.defaultdict(list))
    cost = []
    for rid in pr:
        t0 = runs[rid]["run_started_at"]
        ends, c = {}, 0.0
        for j in jobs[rid]:
            if j["conclusion"] != "success" or not j["completed_at"]:
                continue
            d = minutes(j["started_at"], j["completed_at"])
            c += d * DEPOT_PRICE.get(j["runner"], 0.0)
            if d < 1 / 3:
                continue
            per_job[j["name"]]["dur"].append(d)
            per_job[j["name"]]["queue"].append(minutes(j["created_at"], j["started_at"]))
            if j["name"] in REQUIRED:
                ends[j["name"]] = minutes(t0, j["completed_at"])
            for s in j["steps"]:
                if s["started_at"] and s["completed_at"] and s["conclusion"] != "skipped":
                    steps[j["name"]][s["name"]].append(minutes(s["started_at"], s["completed_at"]) * 60)
        if ends:
            name = max(ends, key=ends.get)
            waits.append(ends[name])
            last[name] += 1
        cost.append(c)

    n = len(waits)
    print(f"first-attempt green PR runs: {n}")
    print(f"wait for required: p50 {st.median(waits):.1f} min, p90 {pct(waits, .9):.1f} min")
    print(f"runner cost per PR run: mean ${st.mean(cost):.2f} (Depot list price)")
    print("\nfinished last among required jobs:")
    for name, k in last.most_common():
        print(f"  {k * 100 / n:5.1f}%  {name}")
    print("\njob duration and queue (minutes):")
    rows = sorted(per_job.items(), key=lambda kv: -st.median(kv[1]["dur"]))
    for name, v in rows:
        if len(v["dur"]) < 10:
            continue
        print(f"  p50 {st.median(v['dur']):5.1f} p90 {pct(v['dur'], .9):5.1f}  queue p90 {pct(v['queue'], .9):5.1f}  n={len(v['dur']):3d}  {name}")
    print("\nslowest steps (seconds, p50 / p90):")
    for name, _ in rows[:8]:
        print(f"  {name}")
        top = sorted(steps[name].items(), key=lambda kv: -st.median(kv[1]))[:4]
        for sname, v in top:
            print(f"    {st.median(v):6.0f} / {pct(v, .9):6.0f}  {sname[:70]}")


if __name__ == "__main__":
    main()
