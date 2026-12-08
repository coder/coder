#!/usr/bin/env bash
# Start PostgreSQL while the runner prepares the Go test tools.
set -euo pipefail

sockets=${PG17_SOCKETS:?}
clusters=${PG17_CLUSTERS:?}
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
"$clusters/bin/initdb" -D "$clusters/data" -U postgres --locale=en_US.UTF-8 \
	--no-sync -A scram-sha-256 --pwfile=<(echo postgres)

mkdir -p "$sockets"
"$clusters/bin/postgres" -D "$clusters/data" -k "$sockets" -c listen_addresses=localhost \
	-c shared_buffers=32MB -c work_mem=8MB -c max_connections=1000 \
	-c fsync=off -c synchronous_commit=off -c full_page_writes=off \
	>>"$sockets/postgres.log" 2>&1 </dev/null &
pid=$!
deadline=$((SECONDS + 60))
until [[ $(PGPASSWORD=postgres PGCONNECT_TIMEOUT=1 psql -XAt -h 127.0.0.1 \
	-U postgres -d postgres -c "SELECT current_setting('server_version_num')::int / 10000" 2>/dev/null) == 17 ]]; do
	if ((SECONDS >= deadline)) || ! kill -0 "$pid" 2>/dev/null; then
		cat "$sockets/postgres.log" >&2
		exit 1
	fi
	sleep 0.1
done
