import json, pathlib, statistics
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

print("=== run_attempt distribution in 153 green PR runs ===")
print(Counter(runs[rid]['run_attempt'] for rid in pr_rids))
print("=== run_attempt distribution in 20 green push runs ===")
push_rids = [r['run'] for r in rw if r['event']=='push']
print(Counter(runs[rid]['run_attempt'] for rid in push_rids))

print("\n=== Runs with negative (started_at - run_started_at) or (completed_at - run_started_at) ===")
neg_runs = []
for rid in pr_rids + push_rids:
    r = runs[rid]
    r0 = ts(r['run_started_at'])
    rc = ts(r['created_at'])
    negs = []
    for j in jobs_by_run[rid]:
        if j['conclusion'] != 'success': continue
        js, je = ts(j['started_at']), ts(j['completed_at'])
        if js and je:
            e = (je - r0).total_seconds()/60
            s = (js - r0).total_seconds()/60
            if s < 0 or e < 0:
                negs.append((j['name'], round(s,2), round(e,2), round((je-js).total_seconds()/60,2)))
    if negs or r['run_attempt'] > 1:
        neg_runs.append((rid, r['event'], r['run_attempt'], len(negs)))
        if len(neg_runs) <= 15:
            print(f"  run={rid} ev={r['event']} att={r['run_attempt']} created={r['created_at']} started={r['run_started_at']} neg_jobs={len(negs)}")
            for nm, s, e, d in negs[:4]:
                print(f"    {nm}: start={s}m end={e}m dur={d}m")
print(f"Total runs with run_attempt>1 or neg jobs: {len(neg_runs)}")

# Check what happens to reqwalls & last-finisher if we exclude run_attempt>1 vs use created_at vs max(dur)!
REQUIRED = {
    'fmt', 'lint', 'lint-docs', 'lint-actions', 'gen',
    'test-go-pg (ubuntu-latest)', 'test-go-pg (macos-latest)', 'test-go-pg (windows-2022)',
    'test-go-pg-17', 'test-go-race-pg', 'test-js', 'test-e2e',
    'offlinedocs', 'sqlc-vet', 'check-build'
}
def p90(xs):
    s = sorted(xs)
    return s[min(int(len(s)*0.9), len(s)-1)]

for mode in ['all_153_run_started_at', 'attempt1_only', 'all_153_using_min_job_created']:
    walls = []
    lasts = Counter()
    for rid in pr_rids:
        r = runs[rid]
        if mode == 'attempt1_only' and r['run_attempt'] > 1:
            continue
        if mode == 'all_153_run_started_at':
            r0 = ts(r['run_started_at'])
        elif mode == 'attempt1_only':
            r0 = ts(r['run_started_at'])
        else:
            r0 = min(ts(j['created_at']) for j in jobs_by_run[rid] if j['created_at'])
        jmap = {}
        for j in jobs_by_run[rid]:
            if j['name'] in REQUIRED and j['conclusion'] == 'success':
                jmap[j['name']] = (ts(j['completed_at']) - r0).total_seconds()/60
        if jmap:
            mx = max(jmap, key=jmap.get)
            walls.append(jmap[mx])
            lasts[mx] += 1
    print(f"\nMode {mode}: n={len(walls)} p50={statistics.median(walls):.2f} p90={p90(walls):.2f} min={min(walls):.2f}")
    print("  top lasts:", lasts.most_common(6))

# Also inspect the lowest reqwalls (<6 min) to see if they are reruns!
print("\n=== Lowest 20 values in reqwalls (from PR 153) ===")
rows = []
for rid in pr_rids:
    r = runs[rid]
    r0 = ts(r['run_started_at'])
    jmap = {}
    for j in jobs_by_run[rid]:
        if j['name'] in REQUIRED and j['conclusion'] == 'success':
            jmap[j['name']] = (ts(j['completed_at']) - r0).total_seconds()/60
    mx = max(jmap, key=jmap.get)
    rows.append((jmap[mx], rid, r['run_attempt'], mx, len(jmap)))
rows.sort()
for w, rid, att, mx, nj in rows[:20]:
    print(f"  wall={w:5.2f}m run={rid} att={att} last={mx:28s} req_jobs={nj}")
