#!/usr/bin/env bash
# Run independent PG17 clusters in one disposable container. Each cluster
# checkpoints separately when the fixture broker clones and drops databases.
set -euo pipefail

if [[ ${1:-} == --inside ]]; then
	workers=$2
	initdb -D /clusters/seed --no-sync -A scram-sha-256 --pwfile=<(echo postgres)
	echo 'host all all all scram-sha-256' >>/clusters/seed/pg_hba.conf
	mkdir /sockets/seed
	# The host applies this checkout's migrations and requests a clean shutdown
	# before any data directory is copied.
	postgres -D /clusters/seed -k /sockets/seed -c listen_addresses='*' -c fsync=off
	for ((i = 0; i < workers; i++)); do
		mkdir "/sockets/$i"
		cp -a /clusters/seed "/clusters/$i"
		# Some integration tests connect explicitly to localhost:5432.
		listen=''
		if ((i == 0)); then listen='*'; fi
		postgres -D "/clusters/$i" -k "/sockets/$i" -c "listen_addresses=$listen" \
			-c "cluster_name=worker-$i" -c "log_line_prefix=[worker-$i %p] " \
			-c shared_buffers=32MB -c work_mem=8MB -c max_connections=500 \
			-c fsync=off -c synchronous_commit=off -c full_page_writes=off &
	done
	wait -n
	exit 1
fi

sockets=${PG17_SOCKETS:?}
workers=${PG17_WORKERS:?}
name=test-postgres-docker-17
image=us-docker.pkg.dev/coder-v2-images-public/public/postgres:17
if [[ ${1:-} != --start ]]; then
	mkdir -m 1777 "$sockets"
	# Acquire the lock before returning to the workflow. The background
	# process inherits it, so Go can build while test binaries wait for PG.
	exec 9>"$sockets/start.lock"
	flock --exclusive 9
	if [[ ${1:-} == --background ]]; then
		nohup "$0" --start </dev/null >"$sockets/start.log" 2>&1 &
		exit 0
	fi
fi
./.github/scripts/retry.sh --timeout 120 -- go mod download &
modules_pid=$!
go build -o "${RUNNER_TEMP:?}/pg17-migrate" ./scripts/migrate-ci &
build_pid=$!
docker run -d --name "$name" --user postgres --publish 127.0.0.1:5432:5432 \
	--tmpfs /clusters:size=12g,mode=0700,uid=999,gid=999 --shm-size=1g \
	--mount "type=bind,src=$sockets,dst=/sockets" \
	--mount "type=bind,src=$(realpath "$0"),dst=/start.sh,readonly" \
	--entrypoint bash "$image" /start.sh --inside "$workers"

export PGUSER=postgres PGPASSWORD=postgres PGCONNECT_TIMEOUT=1
wait_for_database() {
	local socket=$1 database=$2 deadline=$((SECONDS + 60))
	until [[ $(psql -XAt -h "$socket" -d "$database" \
		-c "SELECT current_setting('server_version_num')::int / 10000" 2>/dev/null) == 17 ]]; do
		if ((SECONDS >= deadline)) || [[ $(docker inspect -f '{{.State.Running}}' "$name") != true ]]; then
			docker logs "$name" >&2
			return 1
		fi
		sleep 0.1
	done
}

wait_for_database "$sockets/seed" postgres
wait "$build_pid"
template=$("$RUNNER_TEMP/pg17-migrate")
# The broker copies the entire template for each test. Compact the system
# catalogs enlarged by migrations while preserving application statistics.
psql -Xq -v ON_ERROR_STOP=1 -h "$sockets/seed" -d "$template" <<'SQL'
SELECT format('VACUUM (FULL, FREEZE) %I.%I', n.nspname, c.relname)
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'pg_catalog' AND c.relkind = 'r' AND NOT c.relisshared
ORDER BY c.relname
\gexec
SQL
docker exec "$name" pg_ctl -D /clusters/seed -m fast -w stop
for ((i = 0; i < workers; i++)); do
	wait_for_database "$sockets/$i" "$template"
done
wait "$modules_pid"
echo "$template" >"$sockets/template"
