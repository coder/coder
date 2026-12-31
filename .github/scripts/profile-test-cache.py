"""Temporary Linux PG13 probe. Keep raw graphs and verbose logs on the runner."""

import datetime
import hashlib
import json
import os
from pathlib import Path
import re
import resource
import subprocess
import sys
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
    metrics = Path(env['CACHE_PROFILE_GRAPH']).parent / 'lookups.txt' if 'CACHE_PROFILE_GRAPH' in env else None
    if metrics and metrics.exists():
        rows = [list(map(int, line.split())) for line in metrics.read_text().splitlines()]
        count, ns, slow, peak, dup, write, stat, read, saved, sent, hit, used, duration, *groups = max(rows)
        summary.append(f'predictions={saved} speculative={sent} hits={hit} readyBeforeDemand={used} duration={duration/1e9:.2f}s')
        summary.append(f'cacheGets={count} cumulative={ns/1e9:.2f}s over10ms={slow} peak={peak} dup={dup} '
                       f'send={write/1e9:.3f}s stat={stat/1e9:.3f}s read+hash={read/1e9:.3f}s')
        for i, name in enumerate(('miss', '<4KiB', '4KiB-1MiB', '>=1MiB')):
            n, duration, size = groups[3*i:3*i+3]
            summary.append(f'{name} replies={n} wait={duration/1e9:.2f}s size={size/2**20:.1f}MiB')
        metrics.unlink()
    if label == 'driver build':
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
    summary.append('results=' + hashlib.sha256(json.dumps(sorted(results)).encode()).hexdigest()[:16])
    print('::notice::' + '; '.join(summary), flush=True)
    summary.clear()

    return sorted(results)


def probe_driver(tmp):
    # Only the experimental driver reads this namespace. Stock Go never
    # consults these entries, and the installed toolchain is unchanged.
    root = Path(subprocess.check_output(['go', 'env', 'GOROOT'], text=True).strip())
    src = root / 'src/cmd/go/internal/test/test.go'
    code = src.read_text()
    old = 'return c.tryCacheWithID(b, a, linkAction.BuildActionID())'
    if code.count(old) != 1:
        raise RuntimeError('unexpected cmd/go version')
    second = 'r.c.tryCacheWithID(b, a, buildAction.BuildContentID())'
    if code.count(second) != 1:
        raise RuntimeError('unexpected content lookup')
    code = code.replace(second, '''
        content := buildAction.BuildContentID()
        if r.c.tryCacheWithID(b, a, content) && r.c.id2 != (cache.ActionID{}) && !cfg.BuildCover {
            key := cache.Subkey(r.c.id1, "coder-33801-content-v1")
            _ = cache.PutBytes(cache.Default(), key, []byte(content))
        }''')
    # Go still validates the test arguments, current file/env inputs and expiry.
    # On a miss, leave the original run cache intact and let Go link as usual.
    replacement = '''
    id := linkAction.BuildActionID()
    if c.tryCacheWithID(b, a, id) { return true }
    if c.disableCache || c.id1 == (cache.ActionID{}) || cfg.BuildCover { return false }
    key := cache.Subkey(c.id1, "coder-33801-content-v1")
    content, _, err := cache.GetBytes(cache.Default(), key)
    if err != nil || len(content) != 20 { return false }
    candidate := *c
    if !candidate.tryCacheWithID(b, a, string(content)) { return false }
    *c = candidate
    return true'''
    patched = tmp / 'test.go'
    patched.write_text(code.replace(old, replacement))
    overlay = tmp / 'overlay.json'
    # Only aggregate counts and latencies, never cache keys, paths or contents.
    provider = root / 'src/cmd/go/internal/cache/prog.go'
    get = 'func (c *ProgCache) Get(a ActionID) (Entry, error) {'
    close = 'func (c *ProgCache) Close() error {'
    provider_code = provider.read_text()
    if provider_code.count(get) != 1 or provider_code.count(close) != 1:
        raise RuntimeError('unexpected cache provider version')
    provider_code = provider_code.replace(get, '''
var gets, elapsedNS, over10ms, pending, peak atomic.Int64
// Speculation only warms the helper. Never return speculative entries to Go.
var seenIDs, readyIDs sync.Map
var predicted, issued, hits, useful, durationNS atomic.Int64
var mode = os.Getenv("PROFILE_PREDICT")
var hintKey = Subkey(ActionID{}, "coder-33801-go1.26.12-linux-amd64-pg13-small-v1")
var hintMu sync.Mutex
var hints []byte
const hintLimit = 18000 * HashSize
var done atomic.Bool
var workers sync.WaitGroup

func (c *ProgCache) predict() {
    defer workers.Done()
    start := time.Now()
    defer func() { durationNS.Store(int64(time.Since(start))) }()
    path, entry, err := GetFile(c, hintKey)
    if err != nil || entry.Size <= 0 || entry.Size > hintLimit || entry.Size%HashSize != 0 { return }
    f, err := os.Open(path)
    if err != nil { return }
    defer f.Close()
    data, err := io.ReadAll(io.LimitReader(f, hintLimit+1))
    if err != nil || int64(len(data)) != entry.Size || sha256.Sum256(data) != entry.OutputID { return }
    predicted.Store(entry.Size/HashSize)
    var next, volume atomic.Int64
    var wg sync.WaitGroup
    for range 16 {
        wg.Go(func() {
            for !done.Load() && volume.Load() < 16<<20 {
                end := next.Add(HashSize)
                if end > int64(len(data)) { return }
                id := ActionID(data[end-HashSize:end])
                if _, ok := seenIDs.Load(id); ok { continue }
                issued.Add(1)
                res, err := c.exchange(c.ctx, &cacheprog.Request{Command:cacheprog.CmdGet, ActionID:id[:]}, false)
                if err == nil && !res.Miss {
                    volume.Add(res.Size)
                    hits.Add(1)
                    readyIDs.Store(id, true)
                }
            }
        })
    }
    wg.Wait()
}
var duplicates, sendNS, statNS, readNS atomic.Int64
var buckets [4]struct { n, ns, bytes atomic.Int64 }
''' + get + '''
    start := time.Now()
    if _, seen := seenIDs.LoadOrStore(a, true); seen {
        duplicates.Add(1)
    } else if _, ready := readyIDs.Load(a); ready { useful.Add(1) }
    n := pending.Add(1)
    for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {}
    defer func() {
        d := time.Since(start)
        pending.Add(-1)
        gets.Add(1)
        elapsedNS.Add(int64(d))
        if d >= 10*time.Millisecond { over10ms.Add(1) }
    }()
''')
    def insert(code, marker, extra):
        if code.count(marker) != 1:
            raise RuntimeError('unexpected Go cache source: ' + marker)
        return code.replace(marker, marker + extra)

    provider_code = insert(provider_code, 'pc.can = can', '''
        if mode == "read" && can[cacheprog.CmdGet] {
            workers.Add(1)
            go pc.predict()
        }''')
    provider_code = insert(provider_code, 'c.noteOutputFile(e.OutputID, res.DiskPath)', '''
        if mode == "seed" && res.Size < 4096 {
            hintMu.Lock()
            if len(hints) < hintLimit { hints = append(hints, a[:]...) }
            hintMu.Unlock()
        }''')
    provider_code = insert(provider_code, 'func (c *ProgCache) send(ctx context.Context, req *cacheprog.Request) (*cacheprog.Response, error) {', '''
        return c.exchange(ctx, req, true)
    }
    func (c *ProgCache) exchange(ctx context.Context, req *cacheprog.Request, demand bool) (*cacheprog.Response, error) {''')
    provider_code = insert(provider_code, 'resc := make(chan *cacheprog.Response, 1)', '''
        started := time.Now()''')
    provider_code = insert(provider_code, 'if err := c.writeToChild(req, resc); err != nil {\n\t\treturn nil, err\n\t}', '''
        sent := time.Now()
        if demand && req.Command == cacheprog.CmdGet { sendNS.Add(int64(sent.Sub(started))) }''')
    provider_code = insert(provider_code, 'case res := <-resc:', '''
        if demand && res != nil && req.Command == cacheprog.CmdGet {
            i := 0
            if !res.Miss {
                i = 1
                if res.Size >= 4096 { i++ }
                if res.Size >= 1<<20 { i++ }
            }
            buckets[i].n.Add(1)
            buckets[i].ns.Add(int64(time.Since(sent)))
            buckets[i].bytes.Add(res.Size)
        }''')
    provider_code = provider_code.replace(close, close + r'''
    done.Store(true)
    workers.Wait()
    if mode == "seed" && len(hints) > 10000*HashSize && PutBytes(c, hintKey, hints) == nil {
        predicted.Store(int64(len(hints)/HashSize))
    }
    if f, err := os.OpenFile(os.Getenv("PROFILE_LOOKUPS"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600); err == nil {
        row := fmt.Sprintf("%d %d %d %d %d %d %d %d", gets.Load(), elapsedNS.Load(), over10ms.Load(), peak.Load(), duplicates.Load(), sendNS.Load(), statNS.Load(), readNS.Load())
        row += fmt.Sprintf(" %d %d %d %d %d", predicted.Load(), issued.Load(), hits.Load(), useful.Load(), durationNS.Load())
        for i := range buckets {
            b := &buckets[i]
            row += fmt.Sprintf(" %d %d %d", b.n.Load(), b.ns.Load(), b.bytes.Load())
        }
        fmt.Fprintln(f, row)
        f.Close()
    }
''')
    counters = tmp / 'prog.go'
    counters.write_text(provider_code)
    local = provider.with_name('cache.go')
    local_code = local.read_text()
    for marker, counter in [('file = c.OutputFile(entry.OutputID)', 'statNS'),
                            ('data, _ := os.ReadFile(c.OutputFile(entry.OutputID))', 'readNS')]:
        if local_code.count(marker) != 1:
            raise RuntimeError('unexpected cache access')
        local_code = local_code.replace(marker, 'started := time.Now()\n defer func() { ' + counter +
                                       '.Add(int64(time.Since(started))) }()\n' + marker)
    files = tmp / 'cache.go'
    files.write_text(local_code)
    overlay.write_text(json.dumps({'Replace': {str(src): str(patched), str(provider): str(counters),
                                               str(local): str(files)}}))
    driver = tmp / 'go-probe'
    measure('driver build', ['go', 'build', '-overlay=' + str(overlay), '-o', str(driver), 'cmd/go'], os.environ)
    return driver


def main(tmp):
    graph = tmp / 'graph.json'
    trial = os.environ['CACHE_TRIAL']
    probe = trial.startswith('probe')
    parallel = '16'
    driver = str(Path(os.environ['RUNNER_TEMP']) / 'driver/go-probe') if probe else 'go'
    print(f'::notice::custom cache provider={bool(os.getenv("GOCACHEPROG"))}')
    reference = None
    for i, (label, go) in enumerate([('initial', driver), ('warm', driver), ('stock', 'go')]):
        if i == 2 and not probe:
            break
        log = tmp / 'compare.json' if i else Path(os.environ['GOTESTSUM_JSONFILE'])
        env = dict(os.environ, CACHE_PROFILE_GRAPH=str(graph), GOTESTSUM_JSONFILE=str(log),
                   TEST_NUM_PARALLEL_PACKAGES=parallel, PROFILE_DRIVER=go, PROFILE_LOOKUPS=str(tmp / 'lookups.txt'))
        # The previous revision seeded the hint list. Bracket the two
        # prefetch trials with two identical drivers doing demand reads only.
        if i == 0 and trial in ('probe2', 'probe3'):
            env['PROFILE_PREDICT'] = 'read'
        if go != 'go':
            env['GOROOT'] = subprocess.check_output(['go', 'env', 'GOROOT'], text=True).strip()
        start, end = measure(label, ['make', 'profile-test-driver'], env)
        results = report(label, graph, log, start, end)
        if reference is not None and results != reference:
            raise RuntimeError('named test results changed')
        reference = results


if __name__ == '__main__':
    with tempfile.TemporaryDirectory(dir=os.environ['RUNNER_TEMP']) as directory:
        if sys.argv[1:] == ['--build']:
            probe_driver(Path(directory)).replace(Path(os.environ['RUNNER_TEMP']) / 'go-probe')
        elif len(sys.argv) == 1:
            main(Path(directory))
        else:
            raise SystemExit('expected no arguments or --build')
