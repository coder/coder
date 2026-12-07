import json, pathlib, statistics, re
from datetime import datetime
from collections import defaultdict, Counter

DATA = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data')
def ts(s): return datetime.fromisoformat(s.replace('Z', '+00:00')) if s else None

# 1. Check upload-datadog action!
print("=== 1. .github/actions/upload-datadog ===")
for p in sorted(pathlib.Path('.github/actions/upload-datadog').rglob('*')):
    if p.is_file():
        print(f"--- {p} ---")
        print(p.read_text()[:1500])

# 2. Check which jobs in ci.yaml have Harden Runner!
print("\n=== 2. Which jobs in ci.yaml have Harden Runner? ===")
ci = pathlib.Path('.github/workflows/ci.yaml').read_text().splitlines()
cur_job = None
job_hr = {}
in_jobs = False
for i, l in enumerate(ci, 1):
    if l == 'jobs:': in_jobs = True; continue
    if not in_jobs: continue
    m = re.match(r'^  ([a-zA-Z0-9_-]+):\s*$', l)
    if m:
        cur_job = m.group(1)
        job_hr[cur_job] = []
    if cur_job and 'harden-runner' in l:
        job_hr[cur_job].append(i)
for j, ls in job_hr.items():
    print(f"  {j:30s}: harden-runner lines={ls}")

# 3. Check nightly-gauntlet schedule
print("\n=== 3. nightly-gauntlet.yaml trigger ===")
ng = pathlib.Path('.github/workflows/nightly-gauntlet.yaml')
if ng.exists():
    print('\n'.join(ng.read_text().splitlines()[:40]))

# 4. Check setup overhead definition on 153 green PR runs!
print("\n=== 4. SETUP OVERHEAD BREAKDOWN ===")
runs = {r['id']: r for r in (json.loads(l) for l in (DATA/'runs.jsonl').read_text().splitlines() if l.strip())}
jobs_by_run = defaultdict(list)
with open(DATA/'alljobs.jsonl') as f:
    for l in f:
        j = json.loads(l)
        jobs_by_run[j['run']].append(j)
rw = json.loads((DATA/'runwalls.json').read_text())
pr_rids = [r['run'] for r in rw if r['event']=='pull_request']

job_total_s = 0.0
step_total_s = 0.0
step_by_name = Counter()
for rid in pr_rids:
    for j in jobs_by_run[rid]:
        if j['conclusion'] != 'success': continue
        if j['started_at'] and j['completed_at']:
            job_total_s += (ts(j['completed_at'])-ts(j['started_at'])).total_seconds()
        for st in j.get('steps', []):
            if st.get('started_at') and st.get('completed_at'):
                d = (ts(st['completed_at'])-ts(st['started_at'])).total_seconds()
                step_total_s += d
                step_by_name[st['name']] += d

print(f"Job total min/run:  {job_total_s/60/153:.2f}")
print(f"Step total min/run: {step_total_s/60/153:.2f} (gap = {(job_total_s-step_total_s)/60/153:.2f} min/run)")
# Check which job contributes to the gap!
gap_by_job = Counter()
for rid in pr_rids:
    for j in jobs_by_run[rid]:
        if j['conclusion'] != 'success' or not (j['started_at'] and j['completed_at']): continue
        jd = (ts(j['completed_at'])-ts(j['started_at'])).total_seconds()
        sd = sum((ts(st['completed_at'])-ts(st['started_at'])).total_seconds() for st in j.get('steps',[]) if st.get('started_at') and st.get('completed_at'))
        gap_by_job[j['name']] += (jd - sd)
print("Top jobs by (job_dur - sum_of_step_durs) min/run:")
for k, v in gap_by_job.most_common(10):
    print(f"  {k:30s}: {v/60/153:5.2f} min/run")

# Check how "main work step" vs "everything else" gives setup %!
MAIN_WORK = {
    'Run Tests', 'Test with PostgreSQL Database', 'Test with PostgreSQL Database (Linux)',
    'Test with PostgreSQL Database (Windows)', 'Test with PostgreSQL Database (macOS)',
    'Snapshot', 'Build', 'Run pnpm playwright:test --forbid-only --workers 1',
    'make coder', 'Run pnpm build', 'Run pnpm test:ci --max-workers "$(nproc)"',
    'make lint', 'make gen', 'make fmt', 'Setup and run sqlc vet',
    'Check docs', 'Test docs checkers', 'Check for typos', 'Format', 'Test', 'Lint',
    'Check workflow files', 'Run zizmor', 'Check for unstaged files',
    'Run tailnet integration tests', 'Test tailnet integration',
}
work_s = sum(v for k, v in step_by_name.items() if k in MAIN_WORK)
print(f"Strict MAIN_WORK steps: {work_s/60/153:.2f} min/run => non-work / job_total = {(job_total_s - work_s)/job_total_s*100:.1f}%, non-work / step_total = {(step_total_s - work_s)/step_total_s*100:.1f}%")
# Print all steps >= 0.1 min/run not in MAIN_WORK
print("Steps >= 0.1 min/run NOT in MAIN_WORK:")
for k, v in step_by_name.most_common():
    if k not in MAIN_WORK and v/60/153 >= 0.1:
        print(f"  {k:50s}: {v/60/153:5.2f} min/run")

# 5. Check exact What-If reproduction AND what happens WITHOUT phantom Step 1 (-3m) AND with attempt-1 only!
print("\n=== 5. WHAT-IF SENSITIVITY & BUG CHECK ===")
REQUIRED = {
    'fmt', 'lint', 'lint-docs', 'lint-actions', 'gen',
    'test-go-pg (ubuntu-latest)', 'test-go-pg (macos-latest)', 'test-go-pg (windows-2022)',
    'test-go-pg-17', 'test-go-race-pg', 'test-js', 'test-e2e',
    'offlinedocs', 'sqlc-vet', 'check-build'
}
def pval(xs, p):
    s = sorted(xs)
    return s[min(int(len(s)*p/100), len(s)-1)]

run_maps_all = []
run_maps_att1 = []
for rid in pr_rids:
    r0 = ts(runs[rid]['run_started_at'])
    m = {}
    for j in jobs_by_run[rid]:
        if j['name'] in REQUIRED and j['conclusion'] == 'success':
            m[j['name']] = (ts(j['completed_at']) - r0).total_seconds()/60
    run_maps_all.append((rid, m))
    if runs[rid]['run_attempt'] == 1:
        run_maps_att1.append((rid, m))

def sim(rmaps, mods, drop=set()):
    vals = []
    for rid, m in rmaps:
        adj = [max(0.5, v - mods.get(k, 0.0)) for k, v in m.items() if k not in drop]
        if adj: vals.append(max(adj))
    return round(statistics.median(vals), 2), round(pval(vals, 90), 2)

# Find what Step 4 and Step 5 deltas reproduce exact (7.5, 11.8) and (6.7, 10.0)!
# Notice whatif.json label for Step 4: "+ offlinedocs mark-fresh, PG overlap, harden (−0.3..1.7)"
m4_exact = {
    'test-go-race-pg': 3.0 + 0.37 + 0.25, # -3 - PG(22s=0.37) - harden(15s=0.25) = 3.62
    'test-e2e': 1.0 + 0.25,
    'offlinedocs': 1.7 + 0.25,
    'test-go-pg (ubuntu-latest)': 0.37 + 0.25,
    'test-go-pg-17': 0.37 + 0.25,
    'test-go-pg (windows-2022)': 0.25,
    'lint': 0.25, 'gen': 0.37 + 0.25, 'check-build': 0.57 + 0.25, 'test-js': 0.25,
    'fmt': 0.25, 'lint-docs': 0.25, 'sqlc-vet': 0.25, 'lint-actions': 0.25
}
print("Step 4 test A (PG=0.37, harden=0.25, off=1.95):", sim(run_maps_all, m4_exact, {'test-go-pg (macos-latest)'}))
# Test without harden on e2e / with exact deltas from whatif description
for d_race_4, d_e2e_4 in [(3.6, 1.25), (3.5, 1.25), (3.6, 1.0), (3.37, 1.25)]:
    m = dict(m4_exact); m['test-go-race-pg'] = d_race_4; m['test-e2e'] = d_e2e_4
    print(f"  Step 4 (race=-{d_race_4}, e2e=-{d_e2e_4}):", sim(run_maps_all, m, {'test-go-pg (macos-latest)'}))

# Now test Step 5: "+ coderd own runner, e2e 3 workers"
# If Step 5 subtracts coderd (-2.5 or -3.0 or -4.5) ON TOP OF Step 4's -3.62 vs replacing Step 1!
for d_race_5 in [4.5, 5.0, 5.5, 5.6, 6.0, 6.5, 7.5, 8.1]:
    for d_e2e_5 in [3.0, 3.25]:
        m = dict(m4_exact); m['test-go-race-pg'] = d_race_5; m['test-e2e'] = d_e2e_5
        res = sim(run_maps_all, m, {'test-go-pg (macos-latest)'})
        if abs(res[1] - 10.0) <= 0.6:
            print(f"  Step 5 MATCH? (race=-{d_race_5}, e2e=-{d_e2e_5}): {res}")

print("\n--- Compare WITH vs WITHOUT Step 1 phantom -3.0 min on race! ---")
print("Today (all 153 / att1 142):                  ", sim(run_maps_all, {}), "/", sim(run_maps_att1, {}))
print("macOS off gate ALONE (all 153 / att1 142):   ", sim(run_maps_all, {}, {'test-go-pg (macos-latest)'}), "/", sim(run_maps_att1, {}, {'test-go-pg (macos-latest)'}))
print("e2e -1m ALONE (all 153 / att1 142):          ", sim(run_maps_all, {'test-e2e': 1.0}), "/", sim(run_maps_att1, {'test-e2e': 1.0}))
print("e2e -1m + macOS off (NO phantom race -3m):   ", sim(run_maps_all, {'test-e2e': 1.0}, {'test-go-pg (macos-latest)'}), "/", sim(run_maps_att1, {'test-e2e': 1.0}, {'test-go-pg (macos-latest)'}))
print("Step 4 WITHOUT phantom race -3m (only -0.62):", sim(run_maps_all, {**m4_exact, 'test-go-race-pg': 0.62}, {'test-go-pg (macos-latest)'}), "/", sim(run_maps_att1, {**m4_exact, 'test-go-race-pg': 0.62}, {'test-go-pg (macos-latest)'}))
