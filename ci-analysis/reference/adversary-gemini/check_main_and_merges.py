import json, pathlib, subprocess, statistics
from datetime import datetime
from collections import Counter, defaultdict

DATA = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data')
def ts(s): return datetime.fromisoformat(s.replace('Z', '+00:00')) if s else None

runs = [json.loads(l) for l in (DATA/'runs.jsonl').read_text().splitlines() if l.strip()]
runs_by_id = {r['id']: r for r in runs}
jobs_by_run = defaultdict(list)
with open(DATA/'alljobs.jsonl') as f:
    for l in f:
        if l.strip():
            j = json.loads(l)
            jobs_by_run[j['run']].append(j)

# 1. Inspect ALL 39 main push runs in runs.jsonl!
main_runs = sorted([r for r in runs if r['event']=='push' and r['head_branch']=='main'], key=lambda x: x['created_at'])
print(f"=== 1. ALL {len(main_runs)} MAIN PUSH RUNS IN runs.jsonl ===")
print("Date window of runs.jsonl:", min(r['created_at'] for r in runs), "to", max(r['created_at'] for r in runs))
for r in main_runs:
    rid = r['id']
    failed_jobs = [j['name'] for j in jobs_by_run.get(rid, []) if j['conclusion']=='failure']
    # also check Storybook failure!
    sb = [j['conclusion'] for j in jobs_by_run.get(rid, []) if j['name']=='Storybook']
    dur_s = int((ts(r['updated_at']) - ts(r['created_at'])).total_seconds())
    print(f"  {r['created_at']} run={rid} conc={r['conclusion']:9s} att={r['run_attempt']} dur={dur_s:4d}s sb={sb} failed={failed_jobs}")

# 2. Check ACTUAL commits on origin/main in the exact runs.jsonl date window!
print("\n=== 2. ACTUAL COMMITS ON origin/main IN WINDOW (2026-12-04T08:40:08Z .. 2026-12-07T17:53:00Z) ===")
git_out = subprocess.check_output([
    'git', 'log', 'origin/main', '--first-parent',
    '--since=2026-12-04T08:40:00Z', '--until=2026-12-07T17:55:00Z',
    '--format=%H %cI %s'
], text=True).splitlines()
print(f"Total commits on origin/main in window: {len(git_out)}")
for line in git_out[:10]:
    print(" ", line[:110])
if len(git_out) > 10:
    print(f"  ... ({len(git_out)-10} more)")

# Check ALL 10 cancelled main runs on GitHub: did they have ANY jobs started, or were they truly dropped while pending?
print("\n=== 3. DETAILS OF THE 10 CANCELLED MAIN RUNS ===")
canc_main = [r for r in main_runs if r['conclusion'] == 'cancelled']
for r in canc_main:
    detail = json.loads(subprocess.check_output(['gh','api',f"repos/coder/coder/actions/runs/{r['id']}"], text=True))
    jdata = json.loads(subprocess.check_output(['gh','api',f"repos/coder/coder/actions/runs/{r['id']}/jobs?per_page=100"], text=True))
    jconc = Counter(j['conclusion'] for j in jdata['jobs'])
    ran_jobs = [(j['name'], j['conclusion']) for j in jdata['jobs'] if j['conclusion'] not in ('cancelled', 'skipped', None)]
    print(f"  {r['created_at']} run={r['id']} sha={detail['head_sha'][:7]} att={r['run_attempt']} jobs={dict(jconc)} ran={ran_jobs} msg={detail['head_commit']['message'].splitlines()[0][:55]}")

# Check if any of those cancelled SHAs EVER got another ci run!
print("\n=== 4. CHECK IF CANCELLED MAIN SHAs GOT ANY OTHER RUN ===")
for r in canc_main:
    detail = json.loads(subprocess.check_output(['gh','api',f"repos/coder/coder/actions/runs/{r['id']}"], text=True))
    sha = detail['head_sha']
    wrs = json.loads(subprocess.check_output(['gh','api',f'repos/coder/coder/actions/runs?head_sha={sha}&per_page=20'], text=True))
    ci_runs = [(w['id'], w['event'], w['conclusion'], w['run_attempt']) for w in wrs['workflow_runs'] if w['name']=='ci']
    print(f"  sha={sha[:7]} ci_runs={ci_runs}")
