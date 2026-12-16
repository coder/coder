#!/usr/bin/env bash
# macOS and Windows use one disposable cluster on the runner's RAM disk.
set -euo pipefail
trap 'echo "::error::Fastclone startup failed at line $LINENO (exit $?)"' ERR
umask 077
bin=${1:?expected verified PostgreSQL installation}/bin
root=${2:?expected cluster directory}
data="$root/data"
mkdir -p "$root"
mkdir "$data"
password=$(mktemp)
trap 'rm -f "$password"' EXIT
printf 'postgres\n' >"$password"
"$bin/initdb" -D "$data" -U postgres -E UTF8 --no-sync -A scram-sha-256 --pwfile="$password"

# Match scripts/embedded-pg/main.go before the first start. A fastclone
# cluster cannot restart after ALTER SYSTEM.
printf '%s\n' \
	"listen_addresses = 'localhost'" \
	"unix_socket_directories = ''" \
	"effective_cache_size = '1GB'" \
	"shared_buffers = '1GB'" \
	'max_connections = 1000' \
	'fsync = off' \
	'full_page_writes = off' \
	'synchronous_commit = off' \
	'restart_after_crash = off' \
	"client_encoding = 'UTF8'" \
	'logging_collector = on' \
	"log_directory = 'log'" \
	"log_filename = 'postgresql.log'" \
	'log_rotation_age = 0' \
	'log_rotation_size = 0' >>"$data/postgresql.conf"
PG_FASTCLONE_PREFIX=tpl_ "$bin/pg_ctl" -D "$data" -l "$root/startup.log" -w start
[[ -d $data/pg_fastclone ]]
PGPASSWORD=postgres "$bin/psql" -X -h 127.0.0.1 -p 5432 -U postgres -d postgres -c 'SELECT version()'
