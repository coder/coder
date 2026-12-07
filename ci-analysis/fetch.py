#!/usr/bin/env python3
"""Fetch recent ci.yaml runs and their jobs (with step timings) from GitHub.

Usage: python3 fetch.py OUT_DIR [MAX_RUNS] [MAX_JOB_RUNS]

Writes OUT_DIR/runs.jsonl (one run per line), OUT_DIR/jobs/<run_id>.json
(raw jobs API pages) and OUT_DIR/alljobs.jsonl (one flattened job per line).
Needs an authenticated `gh` CLI. Read-only: it only calls GET endpoints.
"""
import json
import os
import subprocess
import sys
from concurrent.futures import ThreadPoolExecutor

REPO = "coder/coder"


def gh(path, paginate=False, jq=None):
    cmd = ["gh", "api", path]
    if paginate:
        cmd.append("--paginate")
    if jq:
        cmd += ["-q", jq]
    return subprocess.run(cmd, check=True, capture_output=True, text=True).stdout


def main():
    out = sys.argv[1]
    max_runs = int(sys.argv[2]) if len(sys.argv) > 2 else 400
    max_job_runs = int(sys.argv[3]) if len(sys.argv) > 3 else 220
    os.makedirs(os.path.join(out, "jobs"), exist_ok=True)

    lines = gh(
        f"repos/{REPO}/actions/workflows/ci.yaml/runs?per_page=100&status=completed",
        paginate=True,
        jq=".workflow_runs[] | {id,event,head_branch,head_sha,conclusion,created_at,run_started_at,updated_at,run_attempt}",
    ).splitlines()[:max_runs]
    with open(os.path.join(out, "runs.jsonl"), "w") as f:
        f.write("\n".join(lines) + "\n")
    runs = [json.loads(l) for l in lines]

    ids = [
        r["id"]
        for r in runs
        if r["conclusion"] in ("success", "failure") and r["event"] in ("pull_request", "push")
    ][:max_job_runs]

    def fetch(rid):
        path = os.path.join(out, "jobs", f"{rid}.json")
        if not os.path.exists(path):
            body = gh(f"repos/{REPO}/actions/runs/{rid}/jobs?per_page=100&filter=latest")
            with open(path, "w") as f:
                f.write(body)
        return rid

    with ThreadPoolExecutor(8) as pool:
        list(pool.map(fetch, ids))

    with open(os.path.join(out, "alljobs.jsonl"), "w") as f:
        for rid in ids:
            try:
                data = json.load(open(os.path.join(out, "jobs", f"{rid}.json")))
            except json.JSONDecodeError:
                continue
            for j in data.get("jobs", []):
                f.write(json.dumps({
                    "run": j["run_id"],
                    "id": j["id"],
                    "name": j["name"],
                    "conclusion": j["conclusion"],
                    "runner": ",".join(j.get("labels") or []),
                    "created_at": j["created_at"],
                    "started_at": j["started_at"],
                    "completed_at": j["completed_at"],
                    "steps": [
                        {k: s.get(k) for k in ("name", "conclusion", "started_at", "completed_at")}
                        for s in j.get("steps") or []
                    ],
                }) + "\n")
    print(f"{len(runs)} runs, jobs for {len(ids)} runs -> {out}")


if __name__ == "__main__":
    main()
