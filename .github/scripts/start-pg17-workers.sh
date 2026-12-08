#!/usr/bin/env bash
# Each cluster checkpoints independently when parallel tests clone databases.
set -euo pipefail

sockets=${PG17_SOCKETS:?}
clusters=${PG17_CLUSTERS:?}
workers=${PG17_WORKERS:?}
# The workflow joins this background setup before it starts the suite.
trap 'echo $? > "$clusters/status"' EXIT
version=17.12.0
artifact=embedded-postgres-binaries-linux-amd64
jar="$clusters/postgres.jar"

# This is the Linux build of the distribution used by embedded-postgres.
curl --fail --silent --show-error --location --retry 3 \
	"https://repo.maven.apache.org/maven2/io/zonky/test/postgres/$artifact/$version/$artifact-$version.jar" -o "$jar"
echo "7a8951dc117490f2d4161600836c8b1055306aff86e0a472aad55457651e5cbd  $jar" | sha256sum --check
unzip -p "$jar" postgres-linux-x86_64.txz | tar -xJ -C "$clusters"
"$clusters/bin/initdb" -D "$clusters/empty" -U postgres --locale=en_US.UTF-8 \
	--no-sync -A scram-sha-256 --pwfile=<(echo postgres)

mkdir -p "$sockets"
for ((i = 0; i < workers; i++)); do
	mkdir "$sockets/$i"
	cp -a "$clusters/empty" "$clusters/$i"
	# Some integration tests connect explicitly to localhost:5432.
	listen=''
	if ((i == 0)); then listen=localhost; fi
	"$clusters/bin/postgres" -D "$clusters/$i" -k "$sockets/$i" -c "listen_addresses=$listen" \
		-c "cluster_name=worker-$i" -c "log_line_prefix=[worker-$i %p] " \
		-c shared_buffers=32MB -c work_mem=8MB -c max_connections=500 \
		-c fsync=off -c synchronous_commit=off -c full_page_writes=off \
		>>"$sockets/postgres.log" 2>&1 </dev/null &
	pids[i]=$!
done

# Check authentication and the major version on every socket.
deadline=$((SECONDS + 60))
for ((i = 0; i < workers; i++)); do
	until [[ $(PGPASSWORD=postgres PGCONNECT_TIMEOUT=1 psql -XAt -h "$sockets/$i" \
		-U postgres -d postgres -c "SELECT current_setting('server_version_num')::int / 10000" 2>/dev/null) == 17 ]]; do
		if ((SECONDS >= deadline)) || ! kill -0 "${pids[i]}" 2>/dev/null; then
			cat "$sockets/postgres.log" >&2
			exit 1
		fi
		sleep 0.1
	done
done
