#!/usr/bin/env bash
# Start an authenticated test server on localhost:5432 and verify its version.
set -euo pipefail

major=${1:?expected a PostgreSQL major version}
clusters="$RUNNER_TEMP/postgres"
sockets="$RUNNER_TEMP/pg-sockets"
log="$RUNNER_TEMP/postgres.log"

mkdir -p "$clusters" "$sockets"
sudo mount -t tmpfs -o "size=12g,mode=0700,uid=$(id -u)" tmpfs "$clusters"
"$(dirname "$0")/install-postgres.sh" "$major" "$clusters"

# Each cluster checkpoints independently when tests clone databases.
workers=${PG_WORKERS:-1}
max_connections=1000
if ((workers > 1)); then max_connections=500; fi
"$clusters/bin/initdb" -D "$clusters/0" -U postgres --locale=en_US.UTF-8 \
	--no-sync -A scram-sha-256 --pwfile=<(echo postgres)
for ((i = 1; i < workers; i++)); do cp -a "$clusters/0" "$clusters/$i"; done

for ((i = 0; i < workers; i++)); do
	mkdir -p "$sockets/$i"
	# Some integration tests connect explicitly to localhost:5432.
	listen=''
	if ((i == 0)); then listen=localhost; fi
	"$clusters/bin/postgres" -D "$clusters/$i" -k "$sockets/$i" -c "listen_addresses=$listen" \
		-c "cluster_name=worker-$i" -c "log_line_prefix=[worker-$i %p] " \
		-c shared_buffers=32MB -c work_mem=8MB -c "max_connections=$max_connections" \
		-c fsync=off -c synchronous_commit=off -c full_page_writes=off \
		-c "log_statement=${TEST_POSTGRES_LOG_STATEMENT:-none}" >>"$log" 2>&1 </dev/null &
	pids[i]=$!
done

# Verify the cluster behind each socket and the TCP address used by integrations.
identity() {
	PGPASSWORD=postgres PGCONNECT_TIMEOUT=1 psql -XAt -h "$1" -U postgres -d postgres \
		-c "SELECT current_setting('server_version_num')::int / 10000, current_setting('data_directory')"
}
deadline=$((SECONDS + 60))
for ((i = 0; i < workers; i++)); do
	until [[ $(identity "$sockets/$i" 2>/dev/null) == "$major|$clusters/$i" ]]; do
		if ((SECONDS >= deadline)) || ! kill -0 "${pids[i]}" 2>/dev/null; then
			cat "$log" >&2
			exit 1
		fi
		sleep 0.1
	done
done
[[ $(identity 127.0.0.1) == "$major|$clusters/0" ]]
echo "PostgreSQL $major is ready ($workers workers)"
