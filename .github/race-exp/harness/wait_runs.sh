#!/usr/bin/env bash
# Usage: wait_runs.sh <deadline_secs> <run_id>...  Poll every 60 s until all runs complete.
set -uo pipefail
deadline=$(( $(date +%s) + $1 )); shift
while :; do
  pending=0
  for r in "$@"; do
    s=$(timeout 60 gh api "repos/coder/coder/actions/runs/$r" -q .status 2>/dev/null || echo unknown)
    [[ "$s" == completed ]] || pending=$((pending+1))
  done
  [[ $pending -eq 0 ]] && { echo "ALL_DONE"; exit 0; }
  (( $(date +%s) > deadline )) && { echo "DEADLINE pending=$pending"; exit 1; }
  sleep 60
done
