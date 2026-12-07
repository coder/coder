import json, pathlib, subprocess, re, statistics
from datetime import datetime
from collections import Counter, defaultdict

DATA = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data')
ANSI = re.compile(r'\x1b\[[0-9;]*[a-zA-Z]')
def ts(s): return datetime.fromisoformat(s.replace('Z', '+00:00')) if s else None
def fetch_log(jid):
    p = subprocess.run(['gh','api','--allow-escape-sequences',f'repos/coder/coder/actions/jobs/{jid}/logs'], capture_output=True, text=True)
    return ANSI.sub('', p.stdout) if p.returncode == 0 else ""

# 1. Actual stdout AFTER ##[endgroup] of Upload test stats to Datadog in 47873905930 (PR) AND 47873371823 (main)!
print("=== 1. ACTUAL STDOUT OF UPLOAD TEST STATS TO DATADOG ===")
for rid, lbl in [(47873905930, 'PR'), (47873371823, 'main')]:
    jf = json.loads((DATA/'jobs'/f'{rid}.json').read_text())
    for jname in ['test-go-race-pg', 'test-go-pg-17']:
        j = next(jj for jj in jf['jobs'] if jj['name'] == jname)
        log = fetch_log(j['id'])
        lines = log.splitlines()
        # Find the line with '##[endgroup]' right after DATADOG_API_KEY
        idxs = [i for i, l in enumerate(lines) if 'DATADOG_API_KEY:' in l]
        print(f"--- {lbl} {rid} {jname} (jid={j['id']}) ---")
        if idxs:
            start = idxs[-1]
            for l in lines[start:start+25]:
                if 'Post ' in l or 'Complete job' in l: break
                print(" ", l[:150])

# 2. Which jobs in ci.yaml run 'go mod download' vs call 'setup-go-paths'?
print("\n=== 2. JOBS RUNNING go mod download / test-go-pg vs setup-go-paths ===")
ci = pathlib.Path('.github/workflows/ci.yaml').read_text().splitlines()
cur = None
in_j = False
mod_jobs = defaultdict(list)
for i, l in enumerate(ci, 1):
    if l == 'jobs:': in_j = True; continue
    if not in_j: continue
    m = re.match(r'^  ([a-zA-Z0-9_-]+):\s*$', l)
    if m: cur = m.group(1)
    if cur and ('go mod download' in l or 'go mod tidy' in l or 'test-go-pg' in l and 'uses:' in l or 'setup-go-paths' in l):
        mod_jobs[cur].append((i, l.strip()))
for j, items in mod_jobs.items():
    print(f"  {j:30s}: {items}")

# 3. Check all run_attempt > 1 PR runs' earlier attempts to verify flakes chart!
print("\n=== 3. EARLIER FAILED ATTEMPTS OF run_attempt > 1 PR RUNS ===")
runs = {r['id']: r for r in (json.loads(l) for l in (DATA/'runs.jsonl').read_text().splitlines() if l.strip())}
rerun_pr = [r for r in runs.values() if r['event']=='pull_request' and r['run_attempt'] > 1]
print(f"Total PR runs with run_attempt > 1 in runs.jsonl: {len(rerun_pr)}")
for r in rerun_pr[:15]:
    for att in range(1, r['run_attempt']):
        jdata = json.loads(subprocess.check_output(['gh','api',f"repos/coder/coder/actions/runs/{r['id']}/attempts/{att}/jobs?per_page=100"], text=True))
        fjobs = [(j['name'], j['id']) for j in jdata.get('jobs', []) if j['conclusion']=='failure' and j['name']!='required']
        print(f"  run={r['id']} att={att}/{r['run_attempt']} conc={r['conclusion']} failed_jobs={[x[0] for x in fjobs]}")

# 4. Exact What-If check: verify Step 5 double-counting & exact numbers with/without Step 1!
print("\n=== 4. EXACT WHAT-IF CHECK ===")
jobs_by_run = defaultdict(list)
with open(DATA/'alljobs.jsonl') as f:
    for l in f:
        j = json.loads(l)
        jobs_by_run[j['run']].append(j)
rw = json.loads((DATA/'runwalls.json').read_text())
pr_rids = [r['run'] for r in rw if r['event']=='pull_request']
REQUIRED = {
    'fmt', 'lint', 'lint-docs', 'lint-actions', 'gen',
    'test-go-pg (ubuntu-latest)', 'test-go-pg (macos-latest)', 'test-go-pg (windows-2022)',
    'test-go-pg-17', 'test-go-race-pg', 'test-js', 'test-e2e',
    'offlinedocs', 'sqlc-vet', 'check-build'
}
def pval(xs, p):
    s = sorted(xs)
    return s[min(int(len(s)*p/100), len(s)-1)]

run_maps = []
for rid in pr_rids:
    r0 = ts(runs[rid]['run_started_at'])
    m = {j['name']: (ts(j['completed_at'])-r0).total_seconds()/60
         for j in jobs_by_run[rid] if j['name'] in REQUIRED and j['conclusion']=='success'}
    run_maps.append((rid, m))

# Also count how many of the 153 PR runs ACTUALLY ran 4x4 vs 8x4!
n_race_pre33051 = sum(1 for rid in pr_rids if runs[rid]['created_at'] < '2026-12-07T16:15:36Z' and any(j['name']=='test-go-race-pg' and j['conclusion']=='success' for j in jobs_by_run[rid]))
n_race_post33051 = sum(1 for rid in pr_rids if runs[rid]['created_at'] >= '2026-12-07T16:15:36Z' and any(j['name']=='test-go-race-pg' and j['conclusion']=='success' for j in jobs_by_run[rid]))
print(f"In the 153 green PR runs: test-go-race-pg ran in {n_race_pre33051+n_race_post33051} runs: {n_race_pre33051} BEFORE #33051 (100% 4x4, plus 1 PR #33051 itself) and {n_race_post33051} AFTER #33051 (of which 2 still ran 4x4!)")

# Test Step 5 WITHOUT Step 1 (-3m): suppose coderd own runner saves 2.5m (from cli/ent finishing 2.5m earlier) + PG/harden 0.62m = 3.12m, OR 4.5m + 0.62m = 5.12m
for race_d in [3.12, 4.5, 5.12, 5.5, 6.0]:
    m5 = {
        'test-go-race-pg': race_d,
        'test-e2e': 3.25,
        'offlinedocs': 1.95,
        'test-go-pg (ubuntu-latest)': 0.62,
        'test-go-pg-17': 0.62,
        'test-go-pg (windows-2022)': 0.25,
        'lint': 0.25, 'gen': 0.62, 'check-build': 0.82, 'test-js': 0.25,
    }
    vals = [max(max(0.5, v - m5.get(k,0)) for k,v in m.items() if k != 'test-go-pg (macos-latest)') for _, m in run_maps]
    print(f"  Step 5 with race=-{race_d:.2f}m, e2e=-3.25m: p50={statistics.median(vals):.2f} p90={pval(vals,90):.2f}")
