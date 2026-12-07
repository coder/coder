import json, pathlib, subprocess, statistics
from datetime import datetime
from concurrent.futures import ThreadPoolExecutor

DATA = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data')
def ts(s): return datetime.fromisoformat(s.replace('Z', '+00:00')) if s else None
def gh_json(path):
    return json.loads(subprocess.check_output(['gh', 'api', path], text=True))

runs = [json.loads(l) for l in (DATA/'runs.jsonl').read_text().splitlines() if l.strip()]
canc_runs = [r for r in runs if r['conclusion'] == 'cancelled']
print(f"Fetching jobs for all {len(canc_runs)} cancelled runs...")

def fetch_run_job_mins(r):
    rid = r['id']
    jdata = gh_json(f'repos/coder/coder/actions/runs/{rid}/jobs?per_page=100')
    tot_s = 0.0
    ran_jobs = 0
    for j in jdata.get('jobs', []):
        js, je = ts(j.get('started_at')), ts(j.get('completed_at'))
        if js and je and je >= js and j.get('conclusion') != 'skipped':
            # Note: GitHub sometimes sets started_at == completed_at for never-started cancelled jobs
            d = (je - js).total_seconds()
            if d > 0:
                tot_s += d
                ran_jobs += 1
    wall_m = (ts(r['updated_at']) - ts(r['run_started_at'] or r['created_at'])).total_seconds()/60
    return (rid, r['event'], r['head_branch'], wall_m, tot_s/60, ran_jobs)

with ThreadPoolExecutor(max_workers=8) as ex:
    results = list(ex.map(fetch_run_job_mins, canc_runs))

tot_canc_jmin = sum(x[4] for x in results)
pr_canc_jmin = sum(x[4] for x in results if x[1] == 'pull_request')
wd_canc_jmin = sum(x[4] for x in results if x[1] == 'workflow_dispatch')
push_canc_jmin = sum(x[4] for x in results if x[1] == 'push')

# Compare against ALL non-cancelled runs in alljobs.jsonl!
all_noncanc_jmin = 0.0
pr_noncanc_jmin = 0.0
runs_by_id = {r['id']: r for r in runs}
with open(DATA/'alljobs.jsonl') as f:
    for l in f:
        j = json.loads(l)
        if j['conclusion'] in ('success', 'failure') and j['started_at'] and j['completed_at']:
            d = (ts(j['completed_at']) - ts(j['started_at'])).total_seconds()/60
            all_noncanc_jmin += d
            if runs_by_id[j['run']]['event'] == 'pull_request':
                pr_noncanc_jmin += d

print(f"\nCancelled job-minutes total (all 68): {tot_canc_jmin:.1f} min")
print(f"  pull_request (n={sum(1 for x in results if x[1]=='pull_request')}): {pr_canc_jmin:.1f} min")
print(f"  workflow_dispatch (n={sum(1 for x in results if x[1]=='workflow_dispatch')}): {wd_canc_jmin:.1f} min")
print(f"  push (n={sum(1 for x in results if x[1]=='push')}): {push_canc_jmin:.1f} min")
print(f"Non-cancelled job-minutes in alljobs.jsonl (210 PR+push runs): {all_noncanc_jmin:.1f} min (PR only: {pr_noncanc_jmin:.1f} min)")
print(f"Cancelled / (Cancelled + Non-cancelled alljobs): {tot_canc_jmin / (tot_canc_jmin + all_noncanc_jmin) * 100:.2f}%")
print(f"PR Cancelled / (PR Cancelled + PR Non-cancelled): {pr_canc_jmin / (pr_canc_jmin + pr_noncanc_jmin) * 100:.2f}%")
print("\nTop 10 largest cancelled runs by job-minutes:")
for x in sorted(results, key=lambda r: -r[4])[:10]:
    print(f"  run={x[0]} ev={x[1]:17s} wall={x[3]:5.2f}m jmin={x[4]:6.1f}m jobs={x[5]:2d} br={x[2][:30]}")
print(f"PR cancelled wall time: med={statistics.median(x[3] for x in results if x[1]=='pull_request'):.2f}m mean={statistics.mean(x[3] for x in results if x[1]=='pull_request'):.2f}m")
