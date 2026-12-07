#!/usr/bin/env bash
# Usage: dispatch.sh <round-label> <arm>...  Dispatch ci on each arm branch, record run ids.
set -euo pipefail
LOG=${LOG:-$XUM_SCRATCH_DIR/runs.tsv}
round=$1; shift
for arm in "$@"; do
  br=tk/ci-race-exp-$arm
  before=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  timeout 60 gh workflow run ci -R coder/coder --ref "$br" >/dev/null
  id=""
  for i in $(seq 1 20); do
    sleep 3
    id=$(timeout 60 gh run list -R coder/coder --workflow ci --branch "$br" --event workflow_dispatch --limit 5 --json databaseId,createdAt -q "[.[] | select(.createdAt >= \"$before\")][0].databaseId // empty")
    [[ -n "$id" ]] && break
  done
  printf '%s\t%s\t%s\t%s\n' "$round" "$arm" "$id" "$before" | tee -a "$LOG"
done
