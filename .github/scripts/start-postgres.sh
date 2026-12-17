#!/usr/bin/env bash
# Start an authenticated test server on localhost:5432 and verify its version.
set -euo pipefail

major=${1:?expected a PostgreSQL major version}
clusters="$RUNNER_TEMP/postgres"
sockets="$RUNNER_TEMP/pg-sockets"
log="$RUNNER_TEMP/postgres.log"

# Use stock PostgreSQL unless the job explicitly opts into disposable clones.
install_stock() {
	local arch version sha artifact jar
	case "$(uname -m)" in
	x86_64) arch=amd64 ;;
	aarch64) arch=arm64v8 ;;
	*)
		echo "Unsupported PostgreSQL architecture: $(uname -m)" >&2
		exit 1
		;;
	esac
	case "$major/$arch" in
	13/amd64)
		version=13.23.0
		sha=0713b8a6dbe13440718ea789eefca6ae562b004bc0541d9c21d20300529c1db2
		;;
	13/arm64v8)
		version=13.23.0
		sha=c863ddbc500987921b55e745e323044dd5e76e346b7f7d37b153cf32d83a3cf2
		;;
	17/amd64)
		version=17.12.0
		sha=7a8951dc117490f2d4161600836c8b1055306aff86e0a472aad55457651e5cbd
		;;
	17/arm64v8)
		version=17.12.0
		sha=b1b880df7027b711852b6fb64d8ceb4d149e1d02bc5fc7665b6af881c64d0fdc
		;;
	*)
		echo "Unsupported PostgreSQL version: $major" >&2
		exit 1
		;;
	esac

	artifact="embedded-postgres-binaries-linux-$arch"
	jar="$clusters/postgres.jar"
	curl --fail --silent --show-error --location --retry 3 \
		"https://repo.maven.apache.org/maven2/io/zonky/test/postgres/$artifact/$version/$artifact-$version.jar" -o "$jar"
	echo "$sha  $jar" | sha256sum --check
	unzip -p "$jar" 'postgres-linux-*.txz' | tar -xJ -C "$clusters"
}

mkdir -p "$clusters" "$sockets"
sudo mount -t tmpfs -o "size=12g,mode=0700,uid=$(id -u)" tmpfs "$clusters"
if [[ ${2:-} == fastclone ]]; then
	bin="$RUNNER_TEMP/fastclone/bin"
else
	install_stock
	bin="$clusters/bin"
fi
# Each cluster checkpoints independently when tests clone databases.
workers=${PG_WORKERS:-1}
max_connections=1000
if ((workers > 1)); then max_connections=500; fi
"$bin/initdb" -D "$clusters/0" -U postgres --locale=en_US.UTF-8 \
	--no-sync -A scram-sha-256 --pwfile=<(echo postgres)
for ((i = 1; i < workers; i++)); do cp -a "$clusters/0" "$clusters/$i"; done

if [[ ${2:-} == fastclone ]]; then export PG_FASTCLONE_PREFIX=tpl_; fi
for ((i = 0; i < workers; i++)); do
	mkdir -p "$sockets/$i"
	# Some integration tests connect explicitly to localhost:5432.
	listen=''
	if ((i == 0)); then listen=localhost; fi
	"$bin/postgres" -D "$clusters/$i" -k "$sockets/$i" -c "listen_addresses=$listen" \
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
	if [[ ${2:-} == fastclone ]]; then [[ -d $clusters/$i/pg_fastclone ]]; fi
done
[[ $(identity 127.0.0.1) == "$major|$clusters/0" ]]
echo "PostgreSQL $major is ready ($workers workers)"
