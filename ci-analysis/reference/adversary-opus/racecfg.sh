#!/bin/bash
# usage: racecfg.sh RUNID -> "RUNID P=<packages> coderd=<s> enterprise/coderd=<s> cli=<s>"
run=$1; S=/home/coder/.xum/sessions/9c481d0810/scratch; out=$S/logs/race-$run.log
cd /tmp
[ -s $out ] || { jid=$(gh api repos/coder/coder/actions/runs/$run/jobs --paginate --jq '.jobs[]|select(.name=="test-go-race-pg")|.id' | head -1); gh run view $run -R coder/coder --log --job $jid > $out 2>/dev/null; }
p=$(grep -aoE "TEST_NUM_PARALLEL_PACKAGES: [0-9]+" $out | head -1 | awk '{print $2}')
c=$(grep -aoE "github.com/coder/coder/v2/coderd	[0-9.]+s" $out | awk '{print $2}' | head -1)
e=$(grep -aoE "github.com/coder/coder/v2/enterprise/coderd	[0-9.]+s" $out | awk '{print $2}' | head -1)
l=$(grep -aoE "github.com/coder/coder/v2/cli	[0-9.]+s" $out | awk '{print $2}' | head -1)
echo "$run P=$p coderd=$c ent=$e cli=$l"
