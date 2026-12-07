import json, pathlib, statistics
from datetime import datetime
from collections import defaultdict, Counter

DATA = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data')
def ts(s): return datetime.fromisoformat(s.replace('Z', '+00:00')) if s else None
def pval(xs, p):
    s = sorted(xs)
    return s[min(int(len(s)*p/100), len(s)-1)] if s else None

runs = {r['id']: r for r in (json.loads(l) for l in (DATA/'runs.jsonl').read_text().splitlines() if l.strip())}
jobs_by_run = defaultdict(list)
all_jobs = []
with open(DATA/'alljobs.jsonl') as f:
    for l in f:
        if l.strip():
            j = json.loads(l)
            jobs_by_run[j['run']].append(j)
            all_jobs.append(j)

rw = json.loads((DATA/'runwalls.json').read_text())
pr_rids = [r['run'] for r in rw if r['event']=='pull_request']

REQUIRED = {
    'fmt', 'lint', 'lint-docs', 'lint-actions', 'gen',
    'test-go-pg (ubuntu-latest)', 'test-go-pg (macos-latest)', 'test-go-pg (windows-2022)',
    'test-go-pg-17', 'test-go-race-pg', 'test-js', 'test-e2e',
    'offlinedocs', 'sqlc-vet', 'check-build'
}

# 1. What-if reproduction!
print("=== 1. WHAT-IF REPRODUCTION ===")
# Build per-run required job end times
run_maps = []
for rid in pr_rids:
    r0 = ts(runs[rid]['run_started_at'])
    m = {}
    for j in jobs_by_run[rid]:
        if j['name'] in REQUIRED and j['conclusion'] == 'success':
            m[j['name']] = (ts(j['completed_at']) - r0).total_seconds()/60
    run_maps.append((rid, m))

def eval_wf(mods, drop=set()):
    vals = []
    for rid, m in run_maps:
        adj = []
        for k, v in m.items():
            if k in drop: continue
            d = mods.get(k, 0.0)
            adj.append(max(0.5, v - d))
        if adj:
            vals.append(max(adj))
    return round(statistics.median(vals), 2), round(pval(vals, 90), 2), round(sorted(vals)[int(len(vals)*0.5)], 2)

print("Today:                          ", eval_wf({}))
print("Step 1 (race -3):               ", eval_wf({'test-go-race-pg': 3.0}))
print("Step 2 (+ e2e -1):              ", eval_wf({'test-go-race-pg': 3.0, 'test-e2e': 1.0}))
print("Step 3 (+ drop macOS):          ", eval_wf({'test-go-race-pg': 3.0, 'test-e2e': 1.0}, {'test-go-pg (macos-latest)'}))
# Try step 4 variations
for off_d in [1.7, 1.9, 2.0]:
    m4 = {
        'test-go-race-pg': 3.0 + 0.5,
        'test-e2e': 1.0 + 0.25,
        'offlinedocs': off_d,
        'test-go-pg (ubuntu-latest)': 0.6,
        'test-go-pg-17': 0.6,
        'test-go-pg (windows-2022)': 0.25,
        'lint': 0.5, 'gen': 0.5, 'check-build': 0.8, 'test-js': 0.25
    }
    print(f"Step 4 (off={off_d}):             ", eval_wf(m4, {'test-go-pg (macos-latest)'}))

# Step 5: "+ coderd own runner, e2e 3 workers"
# Test both additive (-3 - 4.5 = -7.5 on race!!) and non-additive (-4.5 total on race)!
for race_tot in [4.5, 5.0, 7.5, 8.0]:
    for e2e_tot in [3.0, 3.25]:
        m5 = {
            'test-go-race-pg': race_tot,
            'test-e2e': e2e_tot,
            'offlinedocs': 1.9,
            'test-go-pg (ubuntu-latest)': 0.6,
            'test-go-pg-17': 0.6,
            'test-go-pg (windows-2022)': 0.25,
            'lint': 0.5, 'gen': 0.5, 'check-build': 0.8, 'test-js': 0.25
        }
        print(f"Step 5 (race=-{race_tot}, e2e=-{e2e_tot}):", eval_wf(m5, {'test-go-pg (macos-latest)'}))
# What if test-go-race-pg is completely dropped AND e2e -3?
m5_check = {
    'test-go-race-pg': 5.5,
    'test-e2e': 3.25,
    'offlinedocs': 1.9,
    'test-go-pg (ubuntu-latest)': 0.6,
    'test-go-pg-17': 0.6,
    'test-go-pg (windows-2022)': 0.25,
    'lint': 0.5, 'gen': 0.5, 'check-build': 0.8, 'test-js': 0.25
}
# Also inspect which jobs limit at Step 5!
for race_tot in [5.0, 6.0, 7.5]:
    m5 = dict(m5_check); m5['test-go-race-pg'] = race_tot
    lasts = Counter()
    vals = []
    for rid, m in run_maps:
        adj = {k: max(0.5, v - m5.get(k,0)) for k,v in m.items() if k != 'test-go-pg (macos-latest)'}
        mx = max(adj, key=adj.get)
        lasts[mx] += 1
        vals.append(adj[mx])
    print(f"  race=-{race_tot} => p50={statistics.median(vals):.2f} p90={pval(vals,90):.2f} top_last={lasts.most_common(5)}")

# 2. Check #33051 (merged 2026-12-07T16:15:36Z) and #33021 (merged 2026-12-07T14:34:59Z)
print("\n=== 2. #33051 & #33021 BEFORE/AFTER ===")
t_33021 = ts("2026-12-07T14:34:59Z")
t_33051 = ts("2026-12-07T16:15:36Z")
for jname in ['test-go-race-pg', 'test-go-pg-17', 'test-go-pg (ubuntu-latest)']:
    print(f"\n--- {jname} ---")
    for label, cond in [
        ("before #33021 (<14:35Z)", lambda r: ts(r['created_at']) < t_33021),
        ("between #33021 and #33051", lambda r: t_33021 <= ts(r['created_at']) < t_33051),
        ("after #33051 (>=16:15:36Z)", lambda r: ts(r['created_at']) >= t_33051),
        ("after 12:00Z Dec 7", lambda r: ts(r['created_at']) >= ts("2026-12-07T12:00:00Z")),
    ]:
        step_durs = []
        job_durs = []
        concs = Counter()
        for rid, js in jobs_by_run.items():
            r = runs[rid]
            if not cond(r): continue
            for j in js:
                if j['name'] == jname and j['conclusion'] in ('success', 'failure'):
                    concs[j['conclusion']] += 1
                    if j['conclusion'] == 'success':
                        job_durs.append((ts(j['completed_at']) - ts(j['started_at'])).total_seconds())
                        for st in j.get('steps', []):
                            if st['name'] in ('Run Tests', 'Test with PostgreSQL Database', 'Test with PostgreSQL Database (Linux)'):
                                if st.get('started_at') and st.get('completed_at'):
                                    step_durs.append((ts(st['completed_at']) - ts(st['started_at'])).total_seconds())
        med_step = round(statistics.median(step_durs), 1) if step_durs else None
        med_job = round(statistics.median(job_durs), 1) if job_durs else None
        print(f"  {label:30s}: concs={dict(concs)} n_ok={len(step_durs)} step_med={med_step}s job_med={med_job}s")

# 3. Check macOS queue time & hour of day
print("\n=== 3. MACOS QUEUE TIME ===")
mac_q_all, mac_q_pr = [], []
by_hour = defaultdict(list)
for rid, js in jobs_by_run.items():
    r = runs[rid]
    for j in js:
        if j['name'] == 'test-go-pg (macos-latest)' and j['created_at'] and j['started_at'] and j['conclusion'] in ('success','failure'):
            q = (ts(j['started_at']) - ts(j['created_at'])).total_seconds()/60
            mac_q_all.append(q)
            if r['event'] == 'pull_request':
                mac_q_pr.append(q)
            by_hour[ts(j['created_at']).hour].append(q)
print(f"macOS queue ALL (ok+fail, n={len(mac_q_all)}): p50={statistics.median(mac_q_all):.2f} p90={pval(mac_q_all,90):.2f} max={max(mac_q_all):.2f}")
print(f"macOS queue PR  (ok+fail, n={len(mac_q_pr)}): p50={statistics.median(mac_q_pr):.2f} p90={pval(mac_q_pr,90):.2f} max={max(mac_q_pr):.2f}")
print("By UTC hour (top 6 by p90/max):")
hr_stats = [(max(qs), statistics.median(qs), len(qs), h) for h, qs in by_hour.items()]
for mx, md, n, h in sorted(hr_stats, reverse=True)[:8]:
    print(f"  {h:02d} UTC: n={n:2d} med={md:5.2f}m max={mx:5.2f}m")

# 4. Runner minutes & setup overhead per green PR run
print("\n=== 4. RUNNER MINUTES & SETUP OVERHEAD (153 green PR runs) ===")
tot_job_mins = []
runner_mins_by_label = defaultdict(list)
step_cats = Counter()
for rid in pr_rids:
    run_tot = 0.0
    by_lbl = defaultdict(float)
    for j in jobs_by_run[rid]:
        if j['conclusion'] != 'success': continue
        if j['started_at'] and j['completed_at']:
            d = (ts(j['completed_at']) - ts(j['started_at'])).total_seconds()/60
            run_tot += d
            by_lbl[j.get('runner') or 'unknown'] += d
    tot_job_mins.append(run_tot)
    for lbl, d in by_lbl.items():
        runner_mins_by_label[lbl].append(d)
print(f"Total runner-min per green PR run: mean={statistics.mean(tot_job_mins):.2f} median={statistics.median(tot_job_mins):.2f}")
print("Mean runner-min per PR run by runner label (divided by 153 runs):")
for lbl, ds in sorted(runner_mins_by_label.items(), key=lambda x: -sum(x[1])):
    print(f"  {lbl:30s}: total={sum(ds):7.1f}m, mean/153={sum(ds)/153:5.2f}m, n_runs={len(ds)}")
