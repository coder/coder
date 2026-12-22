#!/usr/bin/env python3
"""Stress CREATE DATABASE ... TEMPLATE under memory pressure and scan every
8 KiB block of each new database with PostgreSQL's page header check
(PageIsVerifiedExtended without checksums)."""
import os, struct, subprocess, sys, threading, time, collections

PGBIN = os.environ["PGBIN"]
PGDATA = os.environ["PGDATA"]
STRATEGY = os.environ["STRATEGY"]  # FILE_COPY or WAL_LOG
DURATION = int(os.environ.get("DURATION", "1200"))
WORKERS = int(os.environ.get("WORKERS", "8"))
KEEP = int(os.environ.get("KEEP", "25"))
BLCKSZ = 8192
ZERO = bytes(BLCKSZ)

lock = threading.Lock()
stats = collections.Counter()
bad = []


def psql(db, sql):
    return subprocess.run(
        [os.environ.get("PSQL", "psql"), "-X", "-q", "-At", "-v", "ON_ERROR_STOP=1", "-h", "127.0.0.1", "-U", "postgres", "-d", db, "-c", sql],
        capture_output=True, text=True,
    )


def page_ok(b):
    if b == ZERO:
        return True
    pd_flags, pd_lower, pd_upper, pd_special = struct.unpack_from("<HHHH", b, 10)
    if pd_upper == 0:  # PageIsNew but not all zero
        return False
    return ((pd_flags & ~0x7) == 0 and pd_lower <= pd_upper <= pd_special <= BLCKSZ
            and pd_special % 8 == 0)


def scan_db(oid, when, name):
    d = os.path.join(PGDATA, "base", str(oid))
    nblocks = 0
    for f in os.listdir(d):
        if not f[0].isdigit():
            continue
        p = os.path.join(d, f)
        try:
            with open(p, "rb") as fh:
                data = fh.read()
        except FileNotFoundError:
            continue
        for blk in range(len(data) // BLCKSZ):
            nblocks += 1
            b = data[blk * BLCKSZ:(blk + 1) * BLCKSZ]
            if not page_ok(b):
                with lock:
                    bad.append((when, name, f, blk))
                    stats["bad_blocks_" + when] += 1
                print(f"BAD {when} db={name} oid={oid} file={f} block={blk} head={b[:24].hex()}", flush=True)
    with lock:
        stats["blocks_scanned"] += nblocks


WORKLOAD = """
SET enable_seqscan = off;
SELECT count(*) FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace WHERE t.typname >= 'a';
SELECT count(*) FROM pg_proc WHERE proname >= 'a';
SELECT count(*) FROM pg_attribute WHERE attrelid > 0;
SET enable_seqscan = on;
SELECT count(*) FROM pg_proc; SELECT count(*) FROM pg_type; SELECT count(*) FROM pg_class; SELECT count(*) FROM pg_attribute;
CREATE TEMP TABLE t_x (a int, b text); INSERT INTO t_x SELECT g, md5(g::text) FROM generate_series(1, 2000) g;
"""


def worker(w, deadline):
    alive = collections.deque()
    i = 0
    while time.time() < deadline:
        name = f"d_{w}_{i}"
        i += 1
        r = psql("postgres", f"CREATE DATABASE {name} WITH TEMPLATE tpl STRATEGY {STRATEGY}")
        if r.returncode != 0:
            with lock:
                stats["create_err"] += 1
            print(f"create error {name}: {r.stderr.strip()}", flush=True)
            continue
        oid = psql("postgres", f"SELECT oid FROM pg_database WHERE datname = '{name}'").stdout.strip()
        with lock:
            stats["creates"] += 1
        scan_db(oid, "after_create", name)
        r = psql(name, WORKLOAD)
        if r.returncode != 0:
            with lock:
                stats["workload_err"] += 1
                if "invalid page" in r.stderr:
                    stats["pg_invalid_page"] += 1
            print(f"workload error {name}: {r.stderr.strip()}", flush=True)
        alive.append((name, oid))
        if len(alive) > KEEP:
            old, ooid = alive.popleft()
            scan_db(ooid, "before_drop", old)
            psql("postgres", f"DROP DATABASE {old}")
    for old, ooid in alive:
        scan_db(ooid, "before_drop", old)


def reporter(deadline):
    while time.time() < deadline:
        time.sleep(60)
        with lock:
            print(f"progress {dict(stats)}", flush=True)


deadline = time.time() + DURATION
ts = [threading.Thread(target=worker, args=(w, deadline)) for w in range(WORKERS)]
ts.append(threading.Thread(target=reporter, args=(deadline,), daemon=True))
for t in ts:
    t.start()
for t in ts[:-1]:
    t.join()
print(f"FINAL strategy={STRATEGY} {dict(stats)}", flush=True)
sys.exit(1 if bad or stats["pg_invalid_page"] else 0)
