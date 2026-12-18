"""Temporary Linux PG13 probe. Keep raw graphs and verbose logs on the runner."""

import datetime
import json
import os
from pathlib import Path
import re
import resource
import subprocess
import tempfile
import time


def stamp(value):
    # Python 3.10 only accepts three or six fractional digits, not Go's RFC3339Nano.
    value = re.sub(r'\.(\d+)', lambda m: '.' + m[1][:6].ljust(6, '0'), value)
    return datetime.datetime.fromisoformat(value.replace('Z', '+00:00')).timestamp()


def measure(label, command, env):
    before = resource.getrusage(resource.RUSAGE_CHILDREN)
    start = time.time()
    subprocess.run(command, env=env, check=True)
    end = time.time()
    after = resource.getrusage(resource.RUSAGE_CHILDREN)
    print(f'::notice::{label} wall={end-start:.2f}s user={after.ru_utime-before.ru_utime:.2f}s '
          f'sys={after.ru_stime-before.ru_stime:.2f}s read={(after.ru_inblock-before.ru_inblock)/2048:.1f}MiB '
          f'write={(after.ru_oublock-before.ru_oublock)/2048:.1f}MiB', flush=True)
    return start, end


def report(label, graph, log, start, end):
    actions = json.loads(graph.read_bytes())
    active = [a for a in actions if not a['TimeStart'].startswith('0001')]
    first = min(stamp(a['TimeStart']) for a in active)
    last = max(stamp(a['TimeDone']) for a in active)
    # Union intervals, rather than adding overlapping wall times from parallel workers.
    def span(group):
        total = 0
        right = start
        for left, done in sorted((stamp(a['TimeStart']), stamp(a['TimeDone'])) for a in group):
            total += max(0, done - max(left, right))
            right = max(done, right)
        return total

    stats = []
    for mode in ('build', 'vet', 'link', 'test run'):
        group = [a for a in active if a['Mode'] == mode]
        if not group:
            continue
        cpu = sum(a.get('CmdUser', 0) + a.get('CmdSys', 0) for a in group) / 1e9
        finish = max(stamp(a['TimeDone']) for a in group) - start
        busy = sum(stamp(a['TimeDone']) - stamp(a['TimeStart']) for a in group)
        if mode == 'test run':
            stats.append(f'test actions: sumWall={busy:.1f}s last=+{finish:.1f}s')
            continue
        stats.append(f'{mode}: span={span(group):.1f}s commands={sum(bool(a.get("Cmd")) for a in group)}/{len(group)} '
                     f'cpu={cpu:.1f}s sumWall={busy:.1f}s last=+{finish:.1f}s')
    print(f'::notice::{label} preGraph={first-start:.2f}s postGraph={end-last:.2f}s ' + '; '.join(stats))

    cached = set()
    sizes = {}
    pattern = re.compile(rb'"Package":"([\w./-]+)"')
    passed = {}
    tests = 0
    with log.open('rb') as events:
        for line in events:
            match = pattern.search(line, 0, 512)
            if match:
                sizes[match[1]] = sizes.get(match[1], 0) + len(line)
            if b'(cached)' not in line and b'"Action":"pass"' not in line:
                continue
            event = json.loads(line)
            if 'Test' in event:
                tests += event['Action'] == 'pass'
                continue
            package = event['Package']
            if event.get('Output', '').startswith('ok  \t') and '(cached)' in event['Output']:
                cached.add(package)
            if event['Action'] == 'pass':
                passed[package] = event.get('Elapsed', 0)
    linked = [a for a in active if a['Mode'] == 'link' and a.get('Cmd')]
    hits = [a for a in linked if a['Package'].removesuffix('.test') in cached]
    hit_cpu = sum(a.get('CmdUser', 0) + a.get('CmdSys', 0) for a in hits) / 1e9
    sizes_text = ', '.join(f'{k.decode().removeprefix("github.com/coder/coder/v2/")}={v/2**20:.1f}MiB'
                           for k, v in sorted(sizes.items(), key=lambda row: -row[1])[:6])
    print(f'::notice::{label} linked hits CPU={hit_cpu:.1f}s span={span(hits):.1f}s '
          f'first link=+{min((stamp(a["TimeStart"]) for a in linked), default=end)-start:.1f}s '
          f'largest JSON: {sizes_text}')
    fresh = sorted(((v, k) for k, v in passed.items() if k not in cached), reverse=True)
    slow = ', '.join(f'{k.removeprefix("github.com/coder/coder/v2/")}={v:.2f}s'
                     for v, k in fresh[:12] if re.fullmatch(r'[\w./-]+', k))
    print(f'::notice::{label} cached={len(cached)}/{len(passed)} fresh={len(fresh)} cachedAfterLink={len(hits)} '
          f'passedTests={tests} json={log.stat().st_size/2**20:.1f}MiB slowest fresh: {slow}', flush=True)


with tempfile.TemporaryDirectory(dir=os.environ['RUNNER_TEMP']) as tmp:
    graph = Path(tmp) / 'graph.json'
    warm = Path(tmp) / 'warm.json'
    for label, log in [('initial', Path(os.environ['GOTESTSUM_JSONFILE'])), ('warm', warm)]:
        env = dict(os.environ, CACHE_PROFILE_GRAPH=str(graph), GOTESTSUM_JSONFILE=str(log))
        start, end = measure(label, ['make', 'test'], env)
        try:
            report(label, graph, log, start, end)
        except Exception as exc:
            print(f'::error::{label} report {type(exc).__name__} on line {exc.__traceback__.tb_next.tb_lineno}')
            raise
    env = dict(os.environ, GOTESTSUM_JSONFILE=str(Path(tmp) / 'replay.json'))
    measure('replay only', ['gotestsum', '--format', 'standard-quiet', '--raw-command', '--', 'cat', str(warm)], env)
