import json, pathlib, subprocess, re, statistics
from datetime import datetime
from collections import defaultdict

DATA = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data')
ANSI = re.compile(r'\x1b\[[0-9;]*[a-zA-Z]')
def ts(s): return datetime.fromisoformat(s.replace('Z', '+00:00')) if s else None
def fetch_log(jid):
    p = subprocess.run(['gh','api','--allow-escape-sequences',f'repos/coder/coder/actions/jobs/{jid}/logs'], capture_output=True, text=True)
    return ANSI.sub('', p.stdout) if p.returncode == 0 else ""

# 1. Full upload-datadog/action.yaml!
print("=== 1. FULL .github/actions/upload-datadog/action.yaml ===")
print(pathlib.Path('.github/actions/upload-datadog/action.yaml').read_text())

# 2. Check Postgres docker start duration inside test-go-race-pg, test-go-pg-17, test-go-pg (ubuntu-latest) logs!
print("=== 2. POSTGRES START + GO MOD DOWNLOAD IN LINUX GO JOBS (run 47873905930) ===")
jf = json.loads((DATA/'jobs/47873905930.json').read_text())
for jname in ['test-go-race-pg', 'test-go-pg-17', 'test-go-pg (ubuntu-latest)', 'lint-docs', 'gen']:
    j = next((jj for jj in jf['jobs'] if jj['name'] == jname), None)
    if not j: continue
    log = fetch_log(j['id'])
    print(f"\n--- {jname} (jid={j['id']}, conc={j['conclusion']}) ---")
    if jname == 'lint-docs':
        for st in j['steps']:
            if st.get('started_at') and st.get('completed_at'):
                d = (ts(st['completed_at'])-ts(st['started_at'])).total_seconds()
                if d >= 3: print(f"  step {st['name']}: {d:.0f}s")
        for l in log.splitlines():
            if any(k in l for k in ('changed-files', 'git fetch', 'Detect changed', 'Fetching', 'Running git')):
                print(" ", l[:150])
    else:
        for l in log.splitlines():
            if any(k in l for k in ('Start PostgreSQL', 'make test-postgres-docker', 'Downloading', 'Pull complete', 'Status: Downloaded', 'go mod download', 'GOMODCACHE', 'PostgreSQL is ready', 'Start I/O sampler', 'Mount tmpfs', 'Run tests', 'gotestsum --format')):
                if 'Downloading github.com' not in l and 'Downloading golang.org' not in l:
                    print(" ", l[:150])

# 3. Check all 6 runs in the Pixel stacked bar chart!
# HTML: [["PR 07:14",2.44,0.03],["main 09:37",2.11,0.44],["PR 14:46",2.45,1.92],["main 15:38",2.05,4.92],["main 18:15",1.16,6.68],["main 06:21 ✗",1.19,7.09]]
print("\n=== 3. FIND THE 6 STORYBOOK RUNS MATCHING PIXEL CHART ===")
runs = {r['id']: r for r in (json.loads(l) for l in (DATA/'runs.jsonl').read_text().splitlines() if l.strip())}
targets = [('pull_request', '07:1'), ('push', '09:3'), ('pull_request', '14:4'), ('push', '15:3'), ('push', '18:1'), ('push', '06:2')]
for ev, hhmm in targets:
    matches = [(rid, r['created_at'], r['conclusion'], r['head_branch']) for rid, r in runs.items()
               if r['event']==ev and hhmm in r['created_at'][11:16]]
    print(f"  target ({ev}, {hhmm}): {matches[:4]}")

# 4. Check macOS queue > 15 min runs & their UTC timestamps
print("\n=== 4. MACOS QUEUE >= 10 MIN RUNS ===")
mac_slow = []
with open(DATA/'alljobs.jsonl') as f:
    for l in f:
        j = json.loads(l)
        if j['name'] == 'test-go-pg (macos-latest)' and j['created_at'] and j['started_at']:
            q = (ts(j['started_at']) - ts(j['created_at'])).total_seconds()/60
            if q >= 10:
                r = runs[j['run']]
                mac_slow.append((q, j['created_at'], r['event'], j['run'], r['head_branch'][:25]))
for q, cat, ev, rid, br in sorted(mac_slow, reverse=True):
    print(f"  q={q:5.2f}m created={cat} ev={ev[:4]} run={rid} br={br}")

# 5. Check all 27 cards in O: scatter bubble 'runner' vs label/description & tags!
print("\n=== 5. ALL 27 CARDS IN O (index, cat, title, big, cp, runner, tag, where) ===")
html = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/ci-speed-map.html').read_text()
m = re.search(r'const O=\[(.*?)\];', html, re.S)
for i, line in enumerate(m.group(1).strip().splitlines()):
    if line.strip().startswith('['):
        print(f"  {i:2d}: {line.strip()[:170]}")
