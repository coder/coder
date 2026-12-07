#!/usr/bin/env bash
# Usage: fetch_jobs.sh <run_id>...  Fetch every test-go-race-pg* job of each run,
# save log + job JSON under $OUT (default $XUM_SCRATCH_DIR/logs), print parsed summaries.
set -euo pipefail
OUT=${OUT:-$XUM_SCRATCH_DIR/logs}
H=$(dirname "$0")
mkdir -p "$OUT"
for run in "$@"; do
  timeout 60 gh api "repos/coder/coder/actions/runs/$run/jobs?per_page=100" --paginate \
    -q '.jobs[] | select(.name|startswith("test-go-race-pg")) | select(.status=="completed") | .id' |
  while read -r job; do
    [[ -s "$OUT/j$job.log" ]] || timeout 120 gh api --allow-escape-sequences "repos/coder/coder/actions/jobs/$job/logs" > "$OUT/j$job.log" 2>/dev/null || true
    [[ -s "$OUT/j$job.json" ]] || timeout 60 gh api "repos/coder/coder/actions/jobs/$job" > "$OUT/j$job.json"
    python3 "$H/parse_race_log.py" "$OUT/j$job.log" "$OUT/j$job.json" | python3 -c "import json,sys; d=json.load(sys.stdin); d['run']=$run; d['job']=$job; print(json.dumps(d))"
  done
done
