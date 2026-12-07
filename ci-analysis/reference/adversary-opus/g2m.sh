#!/bin/bash
# prints: number base mergedAt sha required-check-runs(conclusion@completed@suite)
n=$1; b=$2; m=$3; sha=$4
cr=$(cd /tmp && gh api "repos/coder/coder/commits/$sha/check-runs?check_name=required&per_page=100" --jq '[.check_runs[]|"\(.conclusion)@\(.completed_at)@\(.html_url|split("/")[7])"]|join(",")')
echo "$n $b $m $sha $cr"
