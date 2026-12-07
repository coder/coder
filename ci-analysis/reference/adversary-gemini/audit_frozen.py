import json, pathlib, statistics, math
from datetime import datetime
from collections import Counter, defaultdict

DATA = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data')

def ts(s):
    if not s: return None
    return datetime.fromisoformat(s.replace('Z', '+00:00'))

def pval(xs, p):
    s = sorted(xs)
    if not s: return None
    return s[min(int(len(s)*p/100), len(s)-1)]

def med(xs):
    return statistics.median(xs) if xs else None

runs = {r['id']: r for r in (json.loads(l) for l in (DATA/'runs.jsonl').read_text().splitlines() if l.strip())}
jobs_by_run = defaultdict(list)
with open(DATA/'alljobs.jsonl') as f:
    for l in f:
        if l.strip():
            j = json.loads(l)
            jobs_by_run[j['run']].append(j)

# 1. Why 153 vs 154 green PR runs?
green_pr = [rid for rid in jobs_by_run if runs[rid]['event']=='pull_request' and runs[rid]['conclusion']=='success']
green_push = [rid for rid in jobs_by_run if runs[rid]['event']=='push' and runs[rid]['conclusion']=='success']
rw = json.loads((DATA/'runwalls.json').read_text())
rw_ids = {r['run'] for r in rw}
print("=== 153 vs 154 green PR runs ===")
print("green_pr in alljobs:", len(green_pr), "green_push in alljobs:", len(green_push))
print("green_pr NOT in runwalls:", [rid for rid in green_pr if rid not in rw_ids])
for rid in green_pr:
    if rid not in rw_ids:
        print("  excluded run:", rid, runs[rid])
        print("  its jobs:", [(j['name'], j['conclusion']) for j in jobs_by_run[rid]])

# 2. Check Gantt: PR-only vs PR+push (all 173)!
REQUIRED_JOBS = {
    'fmt', 'lint', 'lint-docs', 'lint-actions', 'gen',
    'test-go-pg (ubuntu-latest)', 'test-go-pg (macos-latest)', 'test-go-pg (windows-2022)',
    'test-go-pg-17', 'test-go-race-pg', 'test-js', 'test-e2e',
    'offlinedocs', 'sqlc-vet', 'check-build'
}
# Note: is 'changes' in REQUIRED_JOBS? Check!
print("\n=== GANTT: ALL GREEN (PR+PUSH) vs PR-ONLY ===")
gantt_file = {g['job']: g for g in json.loads((DATA/'gantt.json').read_text())}
for label, rids in [("ALL 173 (in runwalls)", [r['run'] for r in rw]),
                    ("PR ONLY 153", [r['run'] for r in rw if r['event']=='pull_request']),
                    ("PUSH ONLY 20", [r['run'] for r in rw if r['event']=='push'])]:
    print(f"\n--- {label} (n_runs={len(rids)}) ---")
    durs = defaultdict(list)
    starts = defaultdict(list)
    ends = defaultdict(list)
    queues = defaultdict(list)
    for rid in rids:
        r0 = ts(runs[rid]['run_started_at'] or runs[rid]['created_at'])
        for j in jobs_by_run[rid]:
            if j['conclusion'] != 'success': continue
            jc, js, je = ts(j['created_at']), ts(j['started_at']), ts(j['completed_at'])
            if js and je:
                durs[j['name']].append((je - js).total_seconds()/60)
                starts[j['name']].append((js - r0).total_seconds()/60)
                ends[j['name']].append((je - r0).total_seconds()/60)
            if jc and js:
                queues[j['name']].append((js - jc).total_seconds()/60)
    for jn in ['test-go-race-pg', 'Storybook', 'test-e2e', 'test-go-pg-17',
               'test-go-pg (ubuntu-latest)', 'test-go-pg (windows-2022)', 'test-go-pg (macos-latest)',
               'test-js', 'offlinedocs', 'lint', 'gen', 'check-build', 'test-go-tailnet-integration']:
        if not durs[jn]: continue
        g = gantt_file.get(jn, {})
        print(f"  {jn:28s} n={len(durs[jn]):3d} (gantt n={g.get('n')}) | "
              f"dur p50={med(durs[jn]):5.2f} p90={pval(durs[jn],90):5.2f} (gantt {g.get('p50')}/{g.get('p90')}) | "
              f"end p50={med(ends[jn]):5.2f} p90={pval(ends[jn],90):5.2f} | "
              f"q p50={med(queues[jn]):5.2f} p90={pval(queues[jn],90):5.2f} max={max(queues[jn]):5.2f}")

# 3. Check PR wait for required & last finisher
print("\n=== PR WAIT FOR REQUIRED & LAST FINISHER ===")
pr_rids = [r['run'] for r in rw if r['event']=='pull_request']
req_ends = []
last_fin = Counter()
run_job_ends = [] # list of dict {job: end_min_from_run_start}
for rid in pr_rids:
    r0 = ts(runs[rid]['run_started_at'] or runs[rid]['created_at'])
    jmap = {}
    for j in jobs_by_run[rid]:
        if j['name'] in REQUIRED_JOBS and j['conclusion'] == 'success':
            je = ts(j['completed_at'])
            if je:
                jmap[j['name']] = (je - r0).total_seconds()/60
    if jmap:
        mx_job = max(jmap, key=jmap.get)
        req_ends.append(jmap[mx_job])
        last_fin[mx_job] += 1
        run_job_ends.append((rid, jmap))

reqw_file = json.loads((DATA/'reqwalls.json').read_text())
print("Recomputed req_ends len:", len(req_ends), "p50:", round(med(req_ends),3), "p90(idx_n):", round(pval(req_ends,90),3))
print("Exact match with reqwalls.json (rounded 6dp)?",
      [round(x,6) for x in sorted(req_ends)] == [round(x,6) for x in sorted(reqw_file)])
# Also check 'required' job's OWN completion time!
actual_req_job_end = []
for rid in pr_rids:
    r0 = ts(runs[rid]['run_started_at'] or runs[rid]['created_at'])
    for j in jobs_by_run[rid]:
        if j['name'] == 'required' and j['conclusion'] == 'success':
            actual_req_job_end.append((ts(j['completed_at']) - r0).total_seconds()/60)
print("Actual 'required' job completion time: n=", len(actual_req_job_end),
      "p50:", round(med(actual_req_job_end),3), "p90:", round(pval(actual_req_job_end,90),3))
print("Last finishers (recomputed):")
for k, v in last_fin.most_common():
    print(f"  {k:30s}: {v:3d} ({v/len(pr_rids)*100:.1f}%)")

# Compare with HTML G[4]
G_counts = {"test-go-race-pg":57,"Storybook":0,"test-e2e":56,"test-go-pg-17":2,"test-go-pg (ubuntu-latest)":3,"test-go-pg (windows-2022)":2,"test-go-pg (macos-latest)":21,"test-js":1,"offlinedocs":7,"lint":2,"gen":2,"check-build":0,"test-go-tailnet-integration":0,"lint-docs":0,"sqlc-vet":0,"lint-actions":0,"fmt":0}
print("Matches HTML G[4] exactly?", all(last_fin.get(k,0)==v for k,v in G_counts.items()))
