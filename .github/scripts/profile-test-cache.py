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


# Actions caps annotations per step. Emit one compact notice per run.
summary = []


def measure(label, command, env):
    before = resource.getrusage(resource.RUSAGE_CHILDREN)
    start = time.time()
    subprocess.run(command, env=env, check=True)
    end = time.time()
    after = resource.getrusage(resource.RUSAGE_CHILDREN)
    summary.append(f'{label} wall={end-start:.2f}s user={after.ru_utime-before.ru_utime:.2f}s '
          f'sys={after.ru_stime-before.ru_stime:.2f}s read={(after.ru_inblock-before.ru_inblock)/2048:.1f}MiB '
          f'write={(after.ru_oublock-before.ru_oublock)/2048:.1f}MiB')
    if label == 'replay only':
        print('::notice::' + summary.pop(), flush=True)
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
    if label in ('initial', 'warm'):
        summary.append(f'preGraph={first-start:.2f}s postGraph={end-last:.2f}s ' + '; '.join(stats))

    cached = set()
    sizes = {}
    pattern = re.compile(rb'"Package":"([\w./-]+)"')
    passed = {}
    tests = 0
    results = []
    with log.open('rb') as events:
        for line in events:
            match = pattern.search(line, 0, 512)
            if match:
                sizes[match[1]] = sizes.get(match[1], 0) + len(line)
            if b'(cached)' not in line and b'"Action":"pass"' not in line and b'"Action":"skip"' not in line:
                continue
            event = json.loads(line)
            if event['Action'] in ('pass', 'skip'):
                results.append((event['Package'], event.get('Test', ''), event['Action']))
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
    summary.append(f'links={len(linked)} hitCPU={hit_cpu:.1f}s hitSpan={span(hits):.1f}s')
    if label == 'initial':
        summary.append(f'largest JSON: {sizes_text}')
    fresh = sorted(((v, k) for k, v in passed.items() if k not in cached), reverse=True)
    slow = ', '.join(f'{k.removeprefix("github.com/coder/coder/v2/")}={v:.2f}s'
                     for v, k in fresh[:12] if re.fullmatch(r'[\w./-]+', k))
    summary.append(f'cached={len(cached)}/{len(passed)} fresh={len(fresh)} cachedAfterLink={len(hits)} '
                   f'passedTests={tests} json={log.stat().st_size/2**20:.1f}MiB slowest fresh: {slow}')
    print('::notice::' + '; '.join(summary), flush=True)
    summary.clear()

    return {a['ActionID']: a['BuildID'].split('/')[-1] for a in hits}, sorted(results)


def probe_driver(tmp, identities):
    # Use only this runner's just-observed linker outputs. Never publish the
    # mapping, edit GOROOT, or write synthetic entries into the shared cache.
    root = Path(subprocess.check_output(['go', 'env', 'GOROOT'], text=True).strip())
    src = root / 'src/cmd/go/internal/test/test.go'
    code = src.read_text()
    old = 'return c.tryCacheWithID(b, a, linkAction.BuildActionID())'
    if code.count(old) != 1:
        raise RuntimeError('unexpected cmd/go version')
    cases = []
    for key, value in sorted(identities.items()):
        if not all(re.fullmatch(r'[A-Za-z0-9_-]{20}', x) for x in (key, value)):
            raise ValueError('unexpected build ID')
        cases.append(f'case "{key}": content = "{value}"')
    # Go still validates the test arguments, current file/env inputs and expiry.
    # On a miss, leave the original run cache intact and let Go link as usual.
    replacement = '''
    id := linkAction.BuildActionID()
    if c.tryCacheWithID(b, a, id) { return true }
    var content string
    switch id {
    ''' + '\n'.join(cases) + '''
    default: return false
    }
    candidate := *c
    if !candidate.tryCacheWithID(b, a, content) { return false }
    *c = candidate
    return true'''
    patched = tmp / 'test.go'
    patched.write_text(code.replace(old, replacement))
    overlay = tmp / 'overlay.json'
    overlay.write_text(json.dumps({'Replace': {str(src): str(patched)}}))
    driver = tmp / 'go-probe'
    measure('driver build', ['go', 'build', '-overlay=' + str(overlay), '-o', str(driver), 'cmd/go'], os.environ)
    return driver


with tempfile.TemporaryDirectory(dir=os.environ['RUNNER_TEMP']) as tmp:
    graph = Path(tmp) / 'graph.json'
    warm = Path(tmp) / 'warm.json'
    for label, log in [('initial', Path(os.environ['GOTESTSUM_JSONFILE'])), ('warm', warm)]:
        env = dict(os.environ, CACHE_PROFILE_GRAPH=str(graph), GOTESTSUM_JSONFILE=str(log))
        start, end = measure(label, ['make', 'test'], env)
        try:
            identities, reference = report(label, graph, log, start, end)
        except Exception as exc:
            print(f'::error::{label} report {type(exc).__name__} on line {exc.__traceback__.tb_next.tb_lineno}')
            raise
    driver = probe_driver(Path(tmp), identities)
    for label, go in [('probe1', str(driver)), ('stock1', 'go'), ('stock2', 'go'), ('probe2', str(driver))]:
        log = Path(tmp) / 'compare.json'
        env = dict(os.environ, CACHE_PROFILE_GRAPH=str(graph), GOTESTSUM_JSONFILE=str(log), PROFILE_DRIVER=go)
        start, end = measure(label, ['make', 'profile-test-driver'], env)
        _, results = report(label, graph, log, start, end)
        if results != reference:
            raise RuntimeError('named test results changed')
    env = dict(os.environ, GOTESTSUM_JSONFILE=str(Path(tmp) / 'replay.json'))
    measure('replay only', ['gotestsum', '--format', 'standard-quiet', '--raw-command', '--', 'cat', str(warm)], env)
