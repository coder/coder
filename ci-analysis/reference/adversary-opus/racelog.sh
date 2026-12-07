#!/bin/bash
# usage: racelog.sh RUNID -> prints coderd-ish package lines from test-go-race-pg log
run=$1; out=$XUM_SCRATCH_DIR/logs/race-$run.log
[ -s $out ] || { jid=$(gh api repos/coder/coder/actions/runs/$run/jobs --paginate --jq '.jobs[]|select(.name=="test-go-race-pg")|.id' | head -1); gh run view $run -R coder/coder --log --job $jid > $out 2>/dev/null; }
grep -aE "(✓|✖|ok|FAIL|DONE).{0,6} +(coderd|enterprise/coderd|cli) \(|github.com/coder/coder/v2/(coderd|enterprise/coderd|cli)[[:space:]]+[0-9.]+s" $out | sed 's/^.*Z //' | cut -c1-160
