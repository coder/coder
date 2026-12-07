import json, pathlib, subprocess
from collections import Counter

DATA = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data')
runs = [json.loads(l) for l in (DATA/'runs.jsonl').read_text().splitlines() if l.strip()]

create_runs = [r for r in runs if r['event'] == 'create']
print("create runs in runs.jsonl:", len(create_runs), Counter(r['conclusion'] for r in create_runs))

# Check SHA 7c89ef4 on GitHub!
print("\n=== Check commit 7c89ef4 ===")
c = json.loads(subprocess.check_output(['gh','api','repos/coder/coder/commits/7c89ef4'], text=True))
full_sha = c['sha']
print("Full SHA:", full_sha, "date:", c['commit']['committer']['date'], "msg:", c['commit']['message'].splitlines()[0][:100])

prs = json.loads(subprocess.check_output(['gh','api',f'repos/coder/coder/commits/{full_sha}/pulls'], text=True))
print("PRs for 7c89ef4:", [(p['number'], p['state'], p['merged_at'], p['head']['ref'], p['head']['sha'][:10]) for p in prs])

crs = json.loads(subprocess.check_output(['gh','api',f'repos/coder/coder/commits/{full_sha}/check-runs?per_page=100'], text=True))
print(f"Check runs on {full_sha[:10]} (total={crs['total_count']}):")
for cr in sorted(crs['check_runs'], key=lambda x: x['started_at'] or ''):
    if cr['name'] in ('required', 'changes') or 'ci' in (cr['app']['slug'] or ''):
        print(f"  id={cr['id']} name={cr['name']:20s} status={cr['status']:10s} conc={str(cr['conclusion']):10s} started={cr['started_at']} completed={cr['completed_at']} suite={cr['check_suite']['id']}")

suites = json.loads(subprocess.check_output(['gh','api',f'repos/coder/coder/commits/{full_sha}/check-suites?per_page=100'], text=True))
print(f"Check suites on {full_sha[:10]}:")
for su in suites['check_suites']:
    if su['app']['slug'] == 'github-actions':
        print(f"  suite={su['id']} head_branch={su['head_branch']} status={su['status']} conc={su['conclusion']} created={su['created_at']} updated={su['updated_at']}")

# Also check workflow runs for full_sha
wrs = json.loads(subprocess.check_output(['gh','api',f'repos/coder/coder/actions/runs?head_sha={full_sha}&per_page=50'], text=True))
print(f"Workflow runs on {full_sha[:10]} (ci.yaml):")
for wr in wrs['workflow_runs']:
    if wr['name'] == 'ci':
        print(f"  run={wr['id']} event={wr['event']:14s} branch={wr['head_branch'][:30]:30s} status={wr['status']} conc={wr['conclusion']} created={wr['created_at']} updated={wr['updated_at']}")

# Now sample 10 'create' runs with conclusion='success' from runs.jsonl to check if their SHA ALSO had a pull_request run!
print("\n=== Sample 10 create/success runs from runs.jsonl ===")
ok_creates = [r for r in create_runs if r['conclusion']=='success'][:12]
for r in ok_creates:
    detail = json.loads(subprocess.check_output(['gh','api',f"repos/coder/coder/actions/runs/{r['id']}"], text=True))
    sha = detail['head_sha']
    br = detail['head_branch']
    wrs2 = json.loads(subprocess.check_output(['gh','api',f'repos/coder/coder/actions/runs?head_sha={sha}&per_page=20'], text=True))
    ci_wrs = [(w['id'], w['event'], w['conclusion'], w['created_at'][11:19], w['updated_at'][11:19]) for w in wrs2['workflow_runs'] if w['name']=='ci']
    crs2 = json.loads(subprocess.check_output(['gh','api',f'repos/coder/coder/commits/{sha}/check-runs?check_name=required&per_page=20'], text=True))
    req_crs = [(cr['conclusion'], cr['started_at'][11:19] if cr['started_at'] else '-', cr['completed_at'][11:19] if cr['completed_at'] else '-') for cr in crs2['check_runs']]
    print(f"  create_run={r['id']} sha={sha[:7]} br={br[:24]:24s} ci_runs={ci_wrs} req_checks={req_crs}")
