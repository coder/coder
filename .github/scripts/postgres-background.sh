#!/usr/bin/env bash
# Starts the test PostgreSQL container in the background, then waits for it.
#
#   postgres-background.sh start   # right after checkout
#   postgres-background.sh wait    # before anything uses the database
#
# `start` runs `make test-postgres-docker` in the background, so the image
# pull and the container start overlap with tool setup.
#
# Docker waits for pending writes to reach the disk when it extracts the
# image and when it creates the container. With the kernel defaults, writes
# wait in memory until they are 30 seconds old or reach 10% of RAM, so the
# setup steps leave 2 to 3 GB pending and Docker took 8 to 11 seconds to
# write them. `start` therefore also makes the kernel write in the background
# once 64 MB are pending, for the rest of the job.
#
# `wait` prints the output of the background start and exits with its
# status. When `start` did not run in this job, it runs the make target in
# the foreground instead.
set -euo pipefail

dir="${RUNNER_TEMP:?}/postgres-background"
config="POSTGRES_VERSION=${POSTGRES_VERSION:-} TEST_POSTGRES_LOG_STATEMENT=${TEST_POSTGRES_LOG_STATEMENT:-}"

case "${1:-}" in
start)
	if ! sudo -n sysctl -q -w vm.dirty_background_bytes=$((64 << 20)); then
		echo "::warning::Could not lower vm.dirty_background_bytes; starting PostgreSQL will be slower."
	fi
	mkdir -p "$dir"
	echo "$config" >"$dir/config"
	date +%s >"$dir/started"
	# The subshell keeps running after this step ends and ignores SIGHUP,
	# as nohup would. The status file appears only once make has exited.
	#
	# This runs before mise installs Go, so the Makefile's `go env` calls
	# use the runner's Go. GOTOOLCHAIN=local stops that Go from downloading
	# the toolchain go.mod names; `go env` works without it.
	(
		trap '' HUP
		status=0
		GOTOOLCHAIN=local make test-postgres-docker >"$dir/log" 2>&1 || status=$?
		date +%s >"$dir/finished"
		echo "$status" >"$dir/status.tmp"
		mv "$dir/status.tmp" "$dir/status"
	) </dev/null >/dev/null 2>&1 &
	;;
wait)
	if [[ ! -f "$dir/config" ]]; then
		exec make test-postgres-docker
	fi
	if [[ "$(cat "$dir/config")" != "$config" ]]; then
		echo "::error::PostgreSQL was started with $(cat "$dir/config"), but this step needs $config."
		exit 1
	fi
	timeout=300
	until [[ -f "$dir/status" ]]; do
		if ((SECONDS >= timeout)); then
			cat "$dir/log"
			echo "::error::PostgreSQL did not start within ${timeout} seconds."
			exit 1
		fi
		sleep 1
	done
	cat "$dir/log"
	echo "The background start took $(($(cat "$dir/finished") - $(cat "$dir/started"))) seconds, and this step waited ${SECONDS} seconds for it."
	status=$(cat "$dir/status")
	if [[ "$status" != 0 ]]; then
		echo "::error::make test-postgres-docker failed with exit code ${status}."
	fi
	exit "$status"
	;;
*)
	echo "usage: $0 start|wait" >&2
	exit 2
	;;
esac
