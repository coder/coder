#!/usr/bin/env bash
set -euo pipefail
root=$RUNNER_TEMP
stop_workers() {
	local i
	for ((i = 0; i < PG_WORKERS; i++)); do
		"$root/fastclone/bin/pg_ctl" -D "$RUNNER_TEMP/postgres/$i" -m fast -w stop
	done
	sudo umount "$RUNNER_TEMP/postgres"
}
stop_workers
for trial in 1-stock 2-fastclone 3-fastclone 4-stock; do
	mode=${trial#*-}
	export RUNNER_TEMP="$root/$trial"
	export PG_SOCKETS="$RUNNER_TEMP/pg-sockets"
	export CODER_CLONE_TRIAL="$RUNNER_TEMP/clone-trial"
	export GOTESTSUM_JSONFILE="$RUNNER_TEMP/go-test.json"
	export GOTESTSUM_JUNITFILE="$RUNNER_TEMP/gotests.xml"
	mkdir -p "$CODER_CLONE_TRIAL"
	ln -s "$root/fastclone" "$RUNNER_TEMP/fastclone"
	.github/scripts/start-postgres.sh 17 "$mode"
	start=$(date +%s%3N)
	result=0
	make test || result=$?
	elapsed=$(($(date +%s%3N) - start))
	python3 -I - "$trial" "$elapsed" "$result" <<'PY'
import os, sys, statistics
from pathlib import Path
trial,elapsed,status=sys.argv[1:]
rows=[line.split() for f in Path(os.environ['CODER_CLONE_TRIAL']).glob('*.txt') for line in f.read_text().splitlines() if not line.startswith('private ')]
rows=[r for r in rows if r[4] in ('cow','fallback')]
cow=sum(r[4]=='cow' for r in rows)
print(f'::notice::PG17 trial={trial} wall_ms={elapsed} status={status} accelerated={cow}/{len(rows)} create_p50_ms={statistics.median(int(r[-1]) for r in rows)/1000:.2f}')
if (cow>0) != trial.endswith('fastclone'): raise SystemExit('incorrect clone mode')
PY
	stop_workers
	if ((result)); then failed=1; fi
done
exit "${failed:-0}"
