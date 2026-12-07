import json, pathlib, statistics, subprocess, re, time
from datetime import datetime
from collections import defaultdict, Counter

DATA = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data')
def ts(s): return datetime.fromisoformat(s.replace('Z', '+00:00')) if s else None

runs = {r['id']: r for r in (json.loads(l) for l in (DATA/'runs.jsonl').read_text().splitlines() if l.strip())}
jobs_by_run = defaultdict(list)
with open(DATA/'alljobs.jsonl') as f:
    for l in f:
        if l.strip():
            j = json.loads(l)
            jobs_by_run[j['run']].append(j)
rw = json.loads((DATA/'runwalls.json').read_text())
pr_rids = [r['run'] for r in rw if r['event']=='pull_request']

# 1. Exact cost breakdown at Depot list prices!
# Depot list prices (publicly documented):
# Linux: $0.004/vCPU-min? Wait let's test what per-minute rate reproduces HTML cost bars!
# HTML bars:
#   linux-8: 0.56
#   linux-16: 0.42
#   windows-16: 0.28
#   24.04-16 Storybook: 0.26
#   macOS: 0.25
#   linux-4 e2e: 0.09
#   sum = 1.86!
mins_by_runner = defaultdict(float)
for rid in pr_rids:
    for j in jobs_by_run[rid]:
        if j['conclusion'] != 'success': continue
        if j['started_at'] and j['completed_at']:
            d = (ts(j['completed_at'])-ts(j['started_at'])).total_seconds()/60
            mins_by_runner[j.get('runner') or 'unknown'] += d

print("=== 1. COST CHECK (153 green PR runs) ===")
# Also check ALL 173 green runs AND all 178 PR runs (incl failures)
for label, rids in [("153 green PR", pr_rids), ("173 all green", [r['run'] for r in rw])]:
    m = defaultdict(float)
    for rid in rids:
        for j in jobs_by_run[rid]:
            if j['conclusion'] != 'success': continue
            if j['started_at'] and j['completed_at']:
                m[j.get('runner') or 'unknown'] += (ts(j['completed_at'])-ts(j['started_at'])).total_seconds()/60
    print(f"\n  {label}:")
    # Check implied rate = html_val / (total_m / len(rids))
    # Depot published pricing (standard 2025/2026):
    # Linux: $0.004/vCPU-min? No: 23.91 * 0.024 = 0.574; 23.67 * 0.024 = 0.568; 23.67 * 0.0236 = 0.56
    # Wait: GitHub Actions standard is $0.008/min for 2-core ($0.004/vCPU-min), Depot is 50% of GitHub or $0.003/vCPU-min?
    # Let's check exact ratios!
    rates = {
        'depot-ubuntu-22.04-4': 0.012, # or 0.016? 7.27*0.012 = 0.087 -> 0.09!
        'depot-ubuntu-22.04-8': 0.024, # 23.67*0.024 = 0.568 -> 0.57! Wait 23.67*0.0236?
        'depot-ubuntu-24.04-8': 0.024,
        'depot-ubuntu-22.04-16': 0.048, # 8.35*0.048 = 0.401! Wait why HTML says 0.42?!
        'depot-ubuntu-24.04-16': 0.048, # 5.28*0.048 = 0.253! Wait why HTML says 0.26?!
        'depot-windows-2022-16': 0.064, # 4.31*0.064 = 0.276 -> 0.28!
        'depot-macos-latest': 0.080,    # 3.09*0.080 = 0.247 -> 0.25!
        'depot-ubuntu-22.04-64': 0.192,
        'ubuntu-latest': 0.008,
    }
    # Check at $0.003/vCPU-min vs $0.004/vCPU-min vs Depot actual rates!
    # Wait: 5.28 * 0.048 = 0.253; 5.28 * 0.0492 = 0.26; 8.35 * 0.050 = 0.42!
    # Wait: what if Depot list price is: Linux 4=$0.012, 8=$0.024, 16=$0.048 OR GitHub/2: 4=$0.016, 8=$0.032, 16=$0.064?
    # No! 7.27 * 0.012 = 0.087; 23.91 * 0.024 = 0.574; wait what if rounded up to whole minutes (GitHub/Depot bills per-minute ceiling!)?!
    m_ceil = defaultdict(float)
    import math
    for rid in rids:
        for j in jobs_by_run[rid]:
            if j['conclusion'] != 'success': continue
            if j['started_at'] and j['completed_at']:
                d = (ts(j['completed_at'])-ts(j['started_at'])).total_seconds()/60
                m_ceil[j.get('runner') or 'unknown'] += math.ceil(d)
    tot_exact = tot_ceil = 0.0
    for k in sorted(m, key=lambda x: -m[x]):
        r = rates.get(k, 0)
        avg = m[k]/len(rids)
        avg_c = m_ceil[k]/len(rids)
        tot_exact += avg*r
        tot_ceil += avg_c*r
        print(f"    {k:24s}: avg={avg:5.2f}m (${avg*r:.3f}) | ceil_avg={avg_c:5.2f}m (${avg_c*r:.3f}) @${r}")
    print(f"    TOTAL: exact=${tot_exact:.3f}, ceil=${tot_ceil:.3f}")

# Check cost AFTER #33021 (when test-go-pg linux and test-go-pg-17 moved from 8-core to 16-core!)
t_33021 = ts("2026-12-07T14:34:59Z")
post_pr = [rid for rid in pr_rids if ts(runs[rid]['created_at']) >= t_33021]
pre_pr = [rid for rid in pr_rids if ts(runs[rid]['created_at']) < t_33021]
print(f"\n  Pre-#33021 green PRs: n={len(pre_pr)}, Post-#33021 green PRs: n={len(post_pr)}")
for lbl, rids in [("Pre-#33021 PRs", pre_pr), ("Post-#33021 PRs (with Go jobs on 16c)", post_pr)]:
    m = defaultdict(float)
    for rid in rids:
        for j in jobs_by_run[rid]:
            if j['conclusion'] != 'success': continue
            if j['started_at'] and j['completed_at']:
                m[j.get('runner') or 'unknown'] += (ts(j['completed_at'])-ts(j['started_at'])).total_seconds()/60
    rates = {'depot-ubuntu-22.04-4':0.012,'depot-ubuntu-22.04-8':0.024,'depot-ubuntu-24.04-8':0.024,'depot-ubuntu-22.04-16':0.048,'depot-ubuntu-24.04-16':0.048,'depot-windows-2022-16':0.064,'depot-macos-latest':0.080,'depot-ubuntu-22.04-64':0.192,'ubuntu-latest':0.008}
    tot = sum(m[k]/len(rids)*rates.get(k,0) for k in m)
    tot_m = sum(m.values())/len(rids)
    print(f"    {lbl:40s}: total_min={tot_m:5.2f}m est_cost=${tot:.3f} | 8c={m['depot-ubuntu-22.04-8']/len(rids):.2f}m 16c={m['depot-ubuntu-22.04-16']/len(rids):.2f}m")

# 2. Setup overhead % of 54 runner-min
print("\n=== 2. SETUP OVERHEAD IN 153 GREEN PR RUNS ===")
total_step_s = 0.0
setup_step_s = 0.0
by_step = Counter()
WORK_KEYWORDS = ['Run Tests', 'Test with PostgreSQL', 'playwright:test', 'make coder', 'pnpm build', 'Snapshot', 'Build', 'test:ci', 'make lint', 'make gen', 'make fmt', 'sqlc vet', 'Check docs', 'Test docs', 'actionlint', 'Check for typos', 'Format', 'Test', 'Lint']
SETUP_KEYWORDS = ['Set up job', 'Complete job', 'Harden Runner', 'Checkout', 'Set up mise', 'Setup Go', 'Setup Node', 'Setup sqlc', 'Install', 'Download', 'Restore', 'Save ', 'Upload', 'Normalize', 'Mount', 'Start ', 'Stop ', 'Disable Spotlight', 'RAM Disk', 'GNU tools', 'Setup Embedded', 'Verify PostgreSQL', 'Detect changed', 'Configure', 'Check Go version', 'Verify helm', 'Get golangci-lint', 'Post ', 'Pre ']
for rid in pr_rids:
    for j in jobs_by_run[rid]:
        if j['conclusion'] != 'success': continue
        for st in j.get('steps', []):
            if st.get('started_at') and st.get('completed_at'):
                d = (ts(st['completed_at'])-ts(st['started_at'])).total_seconds()
                total_step_s += d
                by_step[st['name']] += d
                if any(k.lower() in st['name'].lower() for k in SETUP_KEYWORDS) and st['name'] not in ('Test with PostgreSQL Database', 'Test with PostgreSQL Database (Linux)', 'Test with PostgreSQL Database (macOS)', 'Test with PostgreSQL Database (Windows)', 'Setup and run sqlc vet'):
                    setup_step_s += d
print(f"Total step-min/run: {total_step_s/60/153:.2f}, Setup step-min/run: {setup_step_s/60/153:.2f} ({setup_step_s/total_step_s*100:.1f}%)")
print("Top 20 steps by total runner-min across 153 green PR runs:")
for k, v in by_step.most_common(20):
    print(f"  {k:55s}: {v/60/153:5.2f} min/run ({v/total_step_s*100:4.1f}%)")

# 3. Cancelled runs: "Cancelled runs use 5% of job-minutes and die in about 0.3 min."
print("\n=== 3. CANCELLED RUNS IN runs.jsonl ===")
canc_runs = [r for r in runs.values() if r['conclusion'] == 'cancelled']
canc_durs = [(ts(r['updated_at']) - ts(r['run_started_at'] or r['created_at'])).total_seconds()/60 for r in canc_runs]
pr_canc_runs = [r for r in canc_runs if r['event'] == 'pull_request']
pr_canc_durs = [(ts(r['updated_at']) - ts(r['run_started_at'] or r['created_at'])).total_seconds()/60 for r in pr_canc_runs]
print(f"All cancelled runs: n={len(canc_runs)} med={statistics.median(canc_durs):.2f}m mean={statistics.mean(canc_durs):.2f}m max={max(canc_durs):.2f}m")
print(f"PR cancelled runs:  n={len(pr_canc_runs)} med={statistics.median(pr_canc_durs):.2f}m mean={statistics.mean(pr_canc_durs):.2f}m max={max(pr_canc_durs):.2f}m")
print(f"Note: how many cancelled runs are in alljobs.jsonl? {sum(1 for rid in jobs_by_run if runs[rid]['conclusion']=='cancelled')}")

# 4. Harden Runner overhead across 153 green PR runs
print("\n=== 4. HARDEN RUNNER OVERHEAD ===")
hr_durs = []
hr_per_run = 0.0
hr_jobs = 0
for rid in pr_rids:
    for j in jobs_by_run[rid]:
        if j['conclusion'] != 'success': continue
        s_sum = 0
        has_hr = False
        for st in j.get('steps', []):
            if 'Harden Runner' in st['name'] and st.get('started_at') and st.get('completed_at'):
                has_hr = True
                s_sum += (ts(st['completed_at']) - ts(st['started_at'])).total_seconds()
        if has_hr:
            hr_durs.append(s_sum)
            hr_per_run += s_sum
            hr_jobs += 1
print(f"Harden Runner (Pre+Run+Post) per job: n={hr_jobs} med={statistics.median(hr_durs):.1f}s mean={statistics.mean(hr_durs):.1f}s | per PR run: {hr_per_run/60/153:.2f} runner-min")
