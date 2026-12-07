import json, pathlib, statistics, math
from datetime import datetime
from collections import Counter, defaultdict

DATA = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data')

def parse_ts(s):
    if not s: return None
    return datetime.fromisoformat(s.replace('Z', '+00:00'))

def pct(vals, p):
    # test multiple percentile definitions
    s = sorted(vals)
    if not s: return None
    n = len(s)
    idx_nearest = int(p/100 * n)
    idx_m1 = int(p/100 * (n - 1))
    # linear interpolation
    k = (n - 1) * (p / 100.0)
    f = math.floor(k)
    c = math.ceil(k)
    lin = s[f] if f == c else s[f] + (k - f) * (s[c] - s[f])
    return {'idx_n': s[min(idx_nearest, n-1)], 'idx_n1': s[min(idx_m1, n-1)], 'lin': lin, 'med': statistics.median(s)}

runs = [json.loads(l) for l in (DATA/'runs.jsonl').read_text().splitlines() if l.strip()]
runs_by_id = {r['id']: r for r in runs}

print("=== 1. RUNS.JSONL SUMMARY ===")
print("Total runs:", len(runs))
ts_list = [r['created_at'] for r in runs]
print("Date range:", min(ts_list), "to", max(ts_list))
print("By event:", Counter(r['event'] for r in runs))
print("By (event, conclusion):", Counter((r['event'], r['conclusion']) for r in runs))
print("By conclusion:", Counter(r['conclusion'] for r in runs))

main_runs = [r for r in runs if r['event'] == 'push' and r['head_branch'] == 'main']
print("\nMain push runs:", len(main_runs), Counter(r['conclusion'] for r in main_runs))
push_runs = [r for r in runs if r['event'] == 'push']
print("All push runs:", len(push_runs), Counter((r['head_branch'], r['conclusion']) for r in push_runs))

# Check red rate on main
main_completed = [r for r in main_runs if r['conclusion'] in ('success', 'failure')]
main_non_cancel = [r for r in main_runs if r['conclusion'] not in ('cancelled', 'skipped', None)]
print("Main success+failure:", len(main_completed), "failures:", sum(1 for r in main_completed if r['conclusion']=='failure'))
if main_completed:
    print("  fail/completed:", sum(1 for r in main_completed if r['conclusion']=='failure') / len(main_completed))
print("Main fail / all main:", sum(1 for r in main_runs if r['conclusion']=='failure') / len(main_runs))
print("Main fail / non-cancel:", sum(1 for r in main_non_cancel if r['conclusion']=='failure') / len(main_non_cancel))

# Load alljobs.jsonl
jobs_by_run = defaultdict(list)
all_jobs = []
with open(DATA/'alljobs.jsonl') as f:
    for l in f:
        if not l.strip(): continue
        j = json.loads(l)
        jobs_by_run[j['run']].append(j)
        all_jobs.append(j)

print("\n=== 2. ALLJOBS.JSONL SUMMARY ===")
print("Total job rows:", len(all_jobs), "distinct runs:", len(jobs_by_run))
ev_conc = Counter((runs_by_id[rid]['event'], runs_by_id[rid]['conclusion']) for rid in jobs_by_run if rid in runs_by_id)
print("Runs in alljobs by (event, conclusion):", ev_conc)
missing_in_runs = [rid for rid in jobs_by_run if rid not in runs_by_id]
print("Runs in alljobs not in runs.jsonl:", len(missing_in_runs))

# Check reqwalls.json vs runwalls.json vs walls.json
reqw = json.loads((DATA/'reqwalls.json').read_text())
rw = json.loads((DATA/'runwalls.json').read_text())
walls = json.loads((DATA/'walls.json').read_text())
print("\n=== 3. REQWALLS / RUNWALLS / WALLS ===")
print("reqwalls len:", len(reqw), "p50:", {k: round(v, 3) for k,v in pct(reqw, 50).items()}, "p90:", {k: round(v, 3) for k,v in pct(reqw, 90).items()})
print("walls len:", len(walls), "p50:", {k: round(v, 3) for k,v in pct(walls, 50).items()}, "p90:", {k: round(v, 3) for k,v in pct(walls, 90).items()})
print("runwalls len:", len(rw), "by event:", Counter(r['event'] for r in rw))

# Histogram check vs reqwalls
bins = [0]*25
for v in reqw:
    b = min(24, int(v))
    bins[b] += 1
html_bins = [0,0,3,3,9,1,3,26,19,12,12,6,11,4,9,13,9,4,2,2,1,0,0,0,4]
print("Hist from reqwalls:", bins)
print("Hist in HTML:      ", html_bins)
print("Hist exact match?  ", bins == html_bins)

# Recompute PR green runs & required jobs
green_pr_runs = [rid for rid in jobs_by_run if rid in runs_by_id and runs_by_id[rid]['event']=='pull_request' and runs_by_id[rid]['conclusion']=='success']
green_all_runs = [rid for rid in jobs_by_run if rid in runs_by_id and runs_by_id[rid]['conclusion']=='success']
print("\nGreen runs in alljobs:", len(green_all_runs), "Green PR runs:", len(green_pr_runs))
print("Green runs by event:", Counter(runs_by_id[rid]['event'] for rid in green_all_runs))

# Check distinct job names
print("\nDistinct job names in green PR runs (with success count):")
jnames = Counter()
for rid in green_pr_runs:
    for j in jobs_by_run[rid]:
        if j['conclusion'] == 'success':
            jnames[j['name']] += 1
for k, v in jnames.most_common():
    print(f"  {k}: {v}")
