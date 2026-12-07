import json, pathlib, subprocess, re, statistics
from datetime import datetime
from collections import defaultdict, Counter

DATA = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data')
ANSI = re.compile(r'\x1b\[[0-9;]*[a-zA-Z]')
def ts(s): return datetime.fromisoformat(s.replace('Z', '+00:00')) if s else None
def fetch_log(jid):
    p = subprocess.run(['gh','api','--allow-escape-sequences',f'repos/coder/coder/actions/jobs/{jid}/logs'], capture_output=True, text=True)
    return ANSI.sub('', p.stdout) if p.returncode == 0 else ""

runs = {r['id']: r for r in (json.loads(l) for l in (DATA/'runs.jsonl').read_text().splitlines() if l.strip())}
jobs_by_run = defaultdict(list)
with open(DATA/'alljobs.jsonl') as f:
    for l in f:
        j = json.loads(l)
        jobs_by_run[j['run']].append(j)

# 1. Check Upload test stats to Datadog in green test-go-race-pg AND test-go-pg-17 (run 47873905930)!
print("=== 1. UPLOAD TEST STATS TO DATADOG ON GREEN RUNS (47873905930) ===")
jf = json.loads((DATA/'jobs/47873905930.json').read_text())
for jname in ['test-go-race-pg', 'test-go-pg-17', 'test-go-pg (ubuntu-latest)']:
    j = next(jj for jj in jf['jobs'] if jj['name'] == jname)
    log = fetch_log(j['id'])
    lines = log.splitlines()
    idx = next((i for i, l in enumerate(lines) if 'Upload test stats to Datadog' in l or 'Downloading DataDog CI binary' in l), None)
    print(f"--- {jname} (jid={j['id']}) ---")
    if idx is not None:
        for l in lines[max(0,idx-1):idx+20]:
            if 'Post ' in l: break
            print(" ", l[:150])
    else:
        print("  (not found)")

# 2. Check main run 47654564903 Go failures (TestCopilot_CreateInterceptor & TestTemplatePush) — flake or real break?
print("\n=== 2. MAIN RUN 47654564903 GO FAILURES DETAIL ===")
jf_m = json.loads((DATA/'jobs/47654564903.json').read_text())
r_det = json.loads(subprocess.check_output(['gh','api','repos/coder/coder/actions/runs/47654564903'], text=True))
print("  Commit:", r_det['head_sha'][:10], r_det['head_commit']['message'].splitlines()[0])
for jname in ['test-go-pg-17', 'test-go-pg (ubuntu-latest)']:
    j = next(jj for jj in jf_m['jobs'] if jj['name'] == jname)
    log = fetch_log(j['id'])
    lines = log.splitlines()
    idx = next((i for i, l in enumerate(lines) if '=== Failed' in l or '=== FAIL:' in l), None)
    print(f"--- {jname} ---")
    if idx is not None:
        for l in lines[idx:idx+25]:
            print(" ", l[:150])

# 3. Check cost repriced with TODAY'S (origin/main post-#33021) runners!
print("\n=== 3. COST REPRICED TO TODAY'S origin/main RUNNERS ===")
rw = json.loads((DATA/'runwalls.json').read_text())
pr_rids = [r['run'] for r in rw if r['event']=='pull_request']
RATES = {
    'depot-ubuntu-22.04-4': 0.012,
    'depot-ubuntu-22.04-8': 0.024,
    'depot-ubuntu-24.04-8': 0.024,
    'depot-ubuntu-22.04-16': 0.048,
    'depot-ubuntu-24.04-16': 0.048,
    'depot-ubuntu-22.04-64': 0.192,
    'depot-windows-2022-16': 0.064,
    'depot-macos-latest': 0.080,
    'ubuntu-latest': 0.008,
}
# Check ONLY runs after #33021 whose Go jobs actually used 16-core!
true_post_pr = []
for rid in pr_rids:
    if runs[rid]['created_at'] < '2026-12-07T14:34:59Z': continue
    # exclude stacked PRs that still ran test-go-pg-17 on 8-core
    pg17 = [j for j in jobs_by_run[rid] if j['name']=='test-go-pg-17' and j['conclusion']=='success']
    if pg17 and pg17[0].get('runner') == 'depot-ubuntu-22.04-8': continue
    true_post_pr.append(rid)

print(f"True post-#33021 green PR runs (using 16-core Go jobs or non-Go PRs): n={len(true_post_pr)}")
m_post = defaultdict(float)
for rid in true_post_pr:
    for j in jobs_by_run[rid]:
        if j['conclusion'] != 'success' or not (j['started_at'] and j['completed_at']): continue
        m_post[j.get('runner') or 'unknown'] += (ts(j['completed_at'])-ts(j['started_at'])).total_seconds()/60
tot_post = sum(m_post[k]/len(true_post_pr)*RATES.get(k,0) for k in m_post)
print(f"  Post-#33021 PR cost (exact-sec, n={len(true_post_pr)}): ${tot_post:.3f}")
for k, v in sorted(m_post.items(), key=lambda x: -x[1]*RATES.get(x[0],0)):
    print(f"    {k:24s}: avg={v/len(true_post_pr):5.2f}m -> ${v/len(true_post_pr)*RATES.get(k,0):.3f}")

# Also check Go-PR-only cost (where test-go-pg actually ran, n=109 pre+post vs true post Go PRs)!
post_go = [rid for rid in true_post_pr if any(j['name']=='test-go-pg-17' and j['conclusion']=='success' for j in jobs_by_run[rid])]
pre_go = [rid for rid in pr_rids if runs[rid]['created_at'] < '2026-12-07T14:34:59Z' and any(j['name']=='test-go-pg-17' and j['conclusion']=='success' for j in jobs_by_run[rid])]
for lbl, rids in [("Pre-#33021 Go PRs", pre_go), ("Post-#33021 Go PRs (16c)", post_go)]:
    tot = 0.0
    m = defaultdict(float)
    for rid in rids:
        for j in jobs_by_run[rid]:
            if j['conclusion'] != 'success' or not (j['started_at'] and j['completed_at']): continue
            d = (ts(j['completed_at'])-ts(j['started_at'])).total_seconds()/60
            m[j.get('runner') or 'unknown'] += d
            tot += d * RATES.get(j.get('runner') or 'unknown', 0)
    print(f"  {lbl:28s} (n={len(rids):2d}): ${tot/len(rids):.3f} | 8c=${m['depot-ubuntu-22.04-8']/len(rids)*0.024:.2f} 16c=${m['depot-ubuntu-22.04-16']/len(rids)*0.048:.2f}")

# 4. Check ALL green PR runs in runs.jsonl (156) vs alljobs.jsonl (154) vs runwalls.json (153)!
print("\n=== 4. WHY 156 GREEN PR IN runs.jsonl vs 154 IN alljobs vs 153 IN runwalls ===")
gr_runs_jsonl = {r['id'] for r in runs.values() if r['event']=='pull_request' and r['conclusion']=='success'}
gr_alljobs = {rid for rid in jobs_by_run if runs[rid]['event']=='pull_request' and runs[rid]['conclusion']=='success'}
print("In runs.jsonl but NOT alljobs:", gr_runs_jsonl - gr_alljobs)
for rid in sorted(gr_runs_jsonl - gr_alljobs):
    print(" ", runs[rid])

# 5. Check lint-docs Detect changed Markdown in a run where lint-docs actually ran!
print("\n=== 5. lint-docs Detect changed Markdown log ===")
for p in sorted((DATA/'jobs').glob('*.json'), reverse=True):
    jfd = json.loads(p.read_text())
    ld = next((j for j in jfd.get('jobs', []) if j['name']=='lint-docs' and j['conclusion']=='success'), None)
    if ld:
        log = fetch_log(ld['id'])
        print(f"  run={p.stem} jid={ld['id']}:")
        for st in ld['steps']:
            if st.get('started_at') and st.get('completed_at'):
                d = (ts(st['completed_at'])-ts(st['started_at'])).total_seconds()
                if d >= 5: print(f"    step {st['name']}: {d:.0f}s")
        for l in log.splitlines():
            if any(k in l for k in ('Detect changed Markdown', 'tj-actions', 'git fetch', 'changed_files', 'all_changed_files', 'Fetching remote')):
                print("    LOG:", l[:145])
        break

# 6. Check Pixel 6 runs timestamps in jobs/
print("\n=== 6. PIXEL STACKED BAR CHART RUNS ===")
# Check runs with Storybook around 07:14, 09:37, 14:46, 15:38, 18:15, 06:21
for rid, r in sorted(runs.items(), key=lambda x: x[1]['created_at']):
    if any(t in r['created_at'][11:16] for t in ('07:13','07:14','09:36','09:37','14:46','15:36','15:38','18:15','18:09','06:21')):
        sb = [j for j in jobs_by_run.get(rid, []) if j['name']=='Storybook' and j['conclusion'] in ('success','failure')]
        if sb:
            j = sb[0]
            dur = (ts(j['completed_at'])-ts(j['started_at'])).total_seconds()/60
            print(f"  {r['created_at']} {rid} {r['event'][:4]} {j['conclusion']:7s} dur={dur:5.2f}m br={r['head_branch'][:25]}")
