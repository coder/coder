import collections
import datetime
import json
import os
import pathlib
import resource
import subprocess
import sys
import time


def stamp(value):
    if value.startswith('0001-'):
        return -1
    return datetime.datetime.fromisoformat(value[:19]).timestamp() + (float(value[19:-1]) if value[19] == '.' else 0)


def report(path):
    groups = collections.defaultdict(list)
    for a in json.loads(path.read_text()):
        start, end = stamp(a['TimeStart']), stamp(a['TimeDone'])
        if start < 0 or end <= start:
            continue
        cpu = (a.get('CmdUser', 0) + a.get('CmdSys', 0)) / 1e9
        name = a['Package'].removeprefix('github.com/coder/coder/v2/')
        groups[a['Mode']].append((end - start, name, start, end, cpu))
    base = min(x[2] for rows in groups.values() for x in rows)
    for kind in ('build', 'vet', 'link', 'test run'):
        rows = [x for x in groups[kind] if x[0] > 0.01]
        if not rows:
            continue
        print(f'::notice::{kind}: n={len(rows)} slot_s={sum(x[0] for x in rows):.1f} tool_cpu_s={sum(x[4] for x in rows):.1f} first={min(x[2] for x in rows)-base:.1f} last={max(x[3] for x in rows)-base:.1f}')
        if kind == 'test run':
            for label, key in [('longest', 0), ('last', 3)]:
                print(f'::notice::{label} seconds@start: ' + ' '.join(f'{n}={d:.1f}@{s-base:.1f}' for d, n, s, _, _ in sorted(rows, key=lambda x: x[key], reverse=True)[:8]))
            print(f'::notice::test runs <1.2s: {sum(x[0]<1.2 for x in rows)}')


if __name__ == '__main__':
    graph = pathlib.Path(os.environ['RUNNER_TEMP']) / 'linux-cost.json'
    started = time.monotonic()
    result = subprocess.run(['make', sys.argv[1]], env=dict(os.environ, TEST_COUNT='1', COST_GRAPH=str(graph)))
    used = resource.getrusage(resource.RUSAGE_CHILDREN)
    print(f'::notice::make wall={time.monotonic()-started:.2f} user={used.ru_utime:.1f} sys={used.ru_stime:.1f}')
    if graph.exists():
        report(graph)
    sys.exit(result.returncode)
