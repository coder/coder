#!/usr/bin/env python3
"""Parse a test-go-race-pg (or split) job log into one JSON summary line.

Usage: parse_race_log.py <job_log_file> [job_json_file]
Prints: settings, cached/ran package counts, DONE line, slowest packages with
finish offset from the gotestsum start, failures, and step/job durations.
"""
import json, re, sys
from datetime import datetime

TS = re.compile(r"^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d+)Z (.*)$")
ANSI = re.compile(r"\x1b\[[0-9;]*m")

def ts(s):
    return datetime.strptime(s[:26], "%Y-%m-%dT%H:%M:%S.%f")

def main():
    path = sys.argv[1]
    out = {"log": path}
    lines = []
    with open(path, errors="replace") as f:
        for raw in f:
            raw = ANSI.sub("", raw.rstrip("\n").lstrip("\ufeff"))
            m = TS.match(raw)
            if m:
                lines.append((ts(m.group(1)), m.group(2)))
    pkgs = []  # (name, status, elapsed or None, t)
    start = None
    done = None
    fails = []
    for t, msg in lines:
        if "TEST_NUM_PARALLEL_PACKAGES:" in msg:
            out["p"] = msg.split(":", 1)[1].strip()
        elif "TEST_NUM_PARALLEL_TESTS:" in msg:
            out["parallel"] = msg.split(":", 1)[1].strip()
        elif re.match(r"\s*TEST_PACKAGES:", msg):
            out["packages"] = msg.split(":", 1)[1].strip()
        elif re.match(r"\s*TEST_COUNT:", msg):
            out["count"] = msg.split(":", 1)[1].strip()
        elif msg.startswith("CPU_MODEL "):
            out["cpu_model"] = msg[len("CPU_MODEL "):]
        elif msg.startswith("CPU_SUMMARY "):
            out["cpu"] = json.loads(msg[len("CPU_SUMMARY "):])
        elif "CODER_CI_EXPERIMENT_NONCE\", \"" in msg and not msg.startswith("##"):
            out["nonce"] = msg.split('"')[3]
        elif msg.startswith("INFO(version.sh): It appears") and start is None:
            start = t
        m = re.match(r"^(ok|FAIL)\s+(\S+)\s+(\(cached\)|[\d.]+s)", msg)
        if m:
            el = None if m.group(3) == "(cached)" else float(m.group(3)[:-1])
            pkgs.append((m.group(2), m.group(1), el, t))
        m = re.match(r"^DONE (\d+) tests(?:, (\d+) skipped)?(?:, (\d+) failures?)?(?:, (\d+) errors?)? in ([\d.]+)s", msg)
        if m:
            done = (t, int(m.group(1)), int(m.group(3) or 0), int(m.group(4) or 0), float(m.group(5)))
        m = re.match(r"^=== (?:FAIL|Failed): (\S+) (\S+)", msg)
        if m:
            fails.append(f"{m.group(1)} {m.group(2)}")
        m = re.match(r"^--- FAIL: (\S+)", msg)
        if m:
            fails.append(m.group(1))
    if done:
        from datetime import timedelta
        start = done[0] - timedelta(seconds=done[4])
    out["cached"] = sum(1 for p in pkgs if p[2] is None)
    out["ran"] = sum(1 for p in pkgs if p[2] is not None)
    out["pkg_fail"] = sorted({p[0] for p in pkgs if p[1] == "FAIL"})
    out["test_fail"] = sorted(set(fails))[:20]
    if done:
        out["done_tests"], out["done_failures"], out["done_errors"], out["done_s"] = done[1], done[2], done[3], done[4]
    ran = sorted((p for p in pkgs if p[2] is not None), key=lambda p: -p[2])
    top = []
    for name, st, el, t in ran[:6]:
        short = name.replace("github.com/coder/coder/v2/", "")
        fin = round((t - start).total_seconds(), 1) if start else None
        top.append([short, el, fin])
    out["top"] = top
    if pkgs and start:
        last = max(pkgs, key=lambda p: p[3])
        out["last_pkg"] = [last[0].replace("github.com/coder/coder/v2/", ""), round((last[3] - start).total_seconds(), 1)]
    if len(sys.argv) > 2:
        job = json.load(open(sys.argv[2]))
        js, jc = job.get("started_at"), job.get("completed_at")
        if js and jc:
            out["job_s"] = (datetime.fromisoformat(jc.replace("Z", "+00:00")) - datetime.fromisoformat(js.replace("Z", "+00:00"))).total_seconds()
        out["conclusion"] = job.get("conclusion")
        out["runner"] = job.get("runner_name")
        out["labels"] = job.get("labels")
        for s in job.get("steps", []):
            if s["name"] == "Run Tests" and s.get("started_at") and s.get("completed_at"):
                out["step_s"] = (datetime.fromisoformat(s["completed_at"].replace("Z", "+00:00")) - datetime.fromisoformat(s["started_at"].replace("Z", "+00:00"))).total_seconds()
    print(json.dumps(out))

main()
