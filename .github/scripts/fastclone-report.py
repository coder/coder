"""Temporary RC2 diagnostic. Emit aggregate numbers only, never test or server logs."""
import json
import math
import re
import os
from pathlib import Path
from statistics import mean


def pct(values, q):
    if not values:
        return 0
    return sorted(values)[math.ceil(len(values) * q / 100) - 1]


def report():
    tmp = Path(os.environ['RUNNER_TEMP'])
    workers = int(os.environ.get('PG_WORKERS', '1'))
    counts = {f'worker-{i}': [] for i in range(workers)}
    snapshots = {}
    seal_ms = []
    seal_bytes = retired = unmatched = 0
    for i, worker in enumerate(counts):
        root = (tmp / 'postgres' / str(i) if os.environ['RUNNER_OS'] == 'Linux'
                else Path(os.environ['NATIVE_PG']) / 'data')
        cache = root / 'pg_fastclone'
        if not cache.is_dir():
            raise SystemExit('missing fastclone data directory')
        # RC2 renames ready to retired on template access. Existing clones
        # still reference the immutable snapshot; rename preserves its mtime.
        for ready in cache.glob('template-*-*/*'):
            if ready.name not in ('ready', 'retired'):
                continue
            retired += ready.name == 'retired'
            _, oid, _ = ready.parent.name.split('-')
            files = [p.stat() for p in (ready.parent / 'lower').iterdir() if p.is_file()]
            published = ready.stat().st_mtime_ns // 1000
            # RC2 creates ready immediately after copying the snapshot. This
            # measures the file timestamp span, not CPU time or the entire DDL.
            first = min(f.st_mtime_ns for f in files) // 1000
            snapshots.setdefault((worker, int(oid)), []).append((first, published))
            seal_ms.append((published - first) / 1000)
            seal_bytes += sum(f.st_size for f in files)

    latencies = {'cow': [], 'fallback': []}
    versions = set()
    private = []
    other = overlap = 0
    for path in (tmp / 'clone-trial').glob('*.txt'):
        for line in path.read_text(encoding='ascii').splitlines():
            tag, worker, *fields = line.split()
            if worker not in counts:
                raise SystemExit('unexpected PostgreSQL worker')
            if tag == 'private':
                private.append(tuple(map(int, fields)))
                continue
            version, oid, kind, start, elapsed = fields
            versions.add(int(version))
            if kind == 'other':
                other += 1
                continue
            windows = snapshots.get((worker, int(oid)), [])
            if kind == 'cow' and not windows:
                unmatched += 1
            if kind == 'fallback' and any(int(start) <= end and int(start) + int(elapsed) >= begin
                                          for begin, end in windows):
                overlap += 1
            counts[worker].append(kind)
            latencies[kind].append(int(elapsed) / 1000)

    cow, fallback = latencies['cow'], latencies['fallback']
    all_ms = cow + fallback
    print(f'::notice::PG {sorted(versions)} eligible={len(all_ms)} accelerated={len(cow)} '
          f'fallback={len(fallback)} seal_overlap={overlap} unexplained={len(fallback)-overlap} other_sources={other}')
    # Leave enough GitHub annotations for all four measured runs.
    if os.environ.get('GITHUB_JOB') == 'test-go-pg-17':
        if unmatched or not cow:
            raise SystemExit('missing or unmatched accelerated clones')
        return
    for label, values in [('all', all_ms), *latencies.items()]:
        if values:
            print(f'::notice::CREATE DATABASE {label} ms p50={pct(values,50):.2f} p95={pct(values,95):.2f} '
                  f'p99={pct(values,99):.2f} max={max(values):.2f} sum_s={sum(values)/1000:.2f}')
    print('::notice::Workers accelerated/eligible ' + ' '.join(
        f"{i}={v.count('cow')}/{len(v)}" for i, v in enumerate(counts.values())))
    print(f'::notice::Seals n={len(seal_ms)} MiB={seal_bytes/2**20:.2f} '
          f'retired={retired} unmatched={unmatched} file_span_ms_p50={pct(seal_ms,50):.2f} max={max(seal_ms,default=0):.2f}')
    if private:
        files, sizes = zip(*private)
        print(f'::notice::Private relation sample n={len(private)} mean_files={mean(files):.1f} '
              f'source_KiB_mean={mean(sizes)/1024:.1f} p95={pct(sizes,95)/1024:.1f}')
    results = tmp / 'go-test.json'
    if results.is_file():
        packages = []
        with results.open('rb') as events:
            for line in events:
                if b'"pass"' not in line and b'"fail"' not in line:
                    continue
                try:
                    event = json.loads(line)
                except ValueError:
                    continue
                name = event.get('Package', '').removeprefix('github.com/coder/coder/v2/')
                if (event.get('Test') or event.get('Action') not in ('pass', 'fail')
                        or not re.fullmatch(r'[A-Za-z0-9_./-]{1,120}', name)):
                    continue
                packages.append((event['Action'] == 'fail', event.get('Elapsed', 0), name))
        print('::notice::Package seconds (failures first): ' + ' '.join(
            f"{name}={seconds:.1f}{' FAILED' if failed else ''}"
            for failed, seconds, name in sorted(packages, reverse=True)[:8]))
    if unmatched:
        raise SystemExit('clone does not match a sealed template on its worker')
    if not cow:
        raise SystemExit('no accelerated Coder template clones observed')


if __name__ == '__main__':
    try:
        report()
    except SystemExit as err:
        print(f'::error::Clone report: {err}')
        raise
    except Exception as err:
        print(f'::error::Clone report: {type(err).__name__} at line {err.__traceback__.tb_next.tb_lineno}')
        raise
