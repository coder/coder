#!/usr/bin/env bash
# Start PostgreSQL after checkout so it can initialize during tool setup.
# Wait for the same process before using the database and surface startup errors.
set -euo pipefail

dir="${RUNNER_TEMP:?}/postgres-background"
case "${1:-}" in
start)
	major=${2:?expected a PostgreSQL major version}
	# Keep writeback running during tool setup instead of accumulating dirty pages.
	if ! sudo -n sysctl -q -w vm.dirty_background_bytes=$((64 << 20)); then
		echo "::warning::Could not lower vm.dirty_background_bytes."
	fi
	mkdir -p "$dir"
	rm -f "$dir/status"
	(
		trap '' HUP
		status=0
		./.github/scripts/start-postgres.sh "$major" || status=$?
		echo "PostgreSQL startup took ${SECONDS}s."
		echo "$status" >"$dir/status.tmp"
		mv "$dir/status.tmp" "$dir/status"
	) >"$dir/log" 2>&1 </dev/null &
	;;
wait)
	[[ -d "$dir" ]] || {
		echo "::error::PostgreSQL startup was not requested."
		exit 1
	}
	until [[ -f "$dir/status" ]]; do
		if ((SECONDS >= 300)); then
			cat "$dir/log"
			echo "::error::PostgreSQL did not start within 300 seconds."
			exit 1
		fi
		sleep 0.1
	done
	cat "$dir/log"
	exit "$(cat "$dir/status")"
	;;
*)
	echo "usage: $0 start <major-version> | wait" >&2
	exit 2
	;;
esac
