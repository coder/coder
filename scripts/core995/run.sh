#!/usr/bin/env bash
# Usage: run.sh <dump.sql> <data-root>   (env: STRATEGY, DURATION, HOG_GB, PG_ARTIFACT)
set -euo pipefail
dump=$1
root=$2
here=$(cd "$(dirname "$0")" && pwd)
art=${PG_ARTIFACT:-embedded-postgres-binaries-darwin-arm64v8}
mkdir -p "$root"
cd "$root"
curl -fsSL -o pg.jar "https://repo.maven.apache.org/maven2/io/zonky/test/postgres/$art/16.9.0/$art-16.9.0.jar"
mkdir -p jar bin && unzip -oq pg.jar -d jar && tar -xJf jar/*.txz -C bin
export PGBIN=$root/bin/bin PGDATA=$root/data
PSQL=${PSQL:-psql}
"$PGBIN/initdb" -D "$PGDATA" -U postgres -A trust -E UTF8 >/dev/null
cat >>"$PGDATA/postgresql.conf" <<'EOF'
effective_cache_size = '1GB'
fsync = off
full_page_writes = off
max_connections = 1000
shared_buffers = '1GB'
synchronous_commit = off
listen_addresses = '127.0.0.1'
log_checkpoints = off
EOF
"$PGBIN/pg_ctl" -D "$PGDATA" -l "$root/pg.log" -w start
"$PSQL" -X -q -h 127.0.0.1 -U postgres -d postgres -c "CREATE DATABASE tpl"
PGOPTIONS="-c check_function_bodies=off" "$PSQL" -X -q -h 127.0.0.1 -U postgres -d tpl -v ON_ERROR_STOP=1 -f "$dump" >/dev/null
"$PSQL" -X -At -h 127.0.0.1 -U postgres -d tpl -c "SELECT pg_size_pretty(pg_database_size('tpl')), pg_relation_size('pg_proc')/8192, pg_relation_size('pg_type_typname_nsp_index')/8192"

hog_pid=
if [ "${HOG_GB:-0}" != 0 ]; then
	python3 -c "
import time, sys
gb = int(sys.argv[1]); chunks = []
for i in range(gb * 4):
    b = bytearray(256 << 20)
    for o in range(0, len(b), 16384): b[o] = (i + o) & 0xff
    chunks.append(b); time.sleep(0.5)
print('hog holding', gb, 'GB', flush=True)
time.sleep(1e6)
" "$HOG_GB" &
	hog_pid=$!
fi
rc=0
python3 "$here/stress.py" || rc=$?
[ -n "$hog_pid" ] && kill "$hog_pid" || true
grep -c "invalid page" "$root/pg.log" || true
"$PGBIN/pg_ctl" -D "$PGDATA" -m fast stop || true
exit $rc
