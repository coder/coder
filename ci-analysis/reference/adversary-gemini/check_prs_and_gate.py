import json, subprocess, statistics
from datetime import datetime
from concurrent.futures import ThreadPoolExecutor

def ts(s): return datetime.fromisoformat(s.replace('Z', '+00:00')) if s else None
def gh_json(path):
    return json.loads(subprocess.check_output(['gh', 'api', path], text=True))

# 1. Check live in-progress PR runs on GitHub!
print("=== 1. LIVE IN-PROGRESS PR RUNS ON GITHUB ===")
inprog = gh_json('repos/coder/coder/actions/workflows/ci.yaml/runs?status=in_progress&event=pull_request&per_page=10')
print("In-progress PR ci.yaml runs:", len(inprog['workflow_runs']))
for wr in inprog['workflow_runs'][:4]:
    sha = wr['head_sha']
    crs = gh_json(f'repos/coder/coder/commits/{sha}/check-runs?check_name=required&per_page=20')
    wrs_all = gh_json(f'repos/coder/coder/actions/runs?head_sha={sha}&per_page=20')
    ci_ev = [(w['id'], w['event'], w['status'], w['conclusion']) for w in wrs_all['workflow_runs'] if w['name']=='ci']
    req_list = [(c['id'], c['status'], c['conclusion'], c['started_at'], c['completed_at']) for c in crs['check_runs']]
    pr_num = wr['pull_requests'][0]['number'] if wr['pull_requests'] else None
    ms = None
    if pr_num:
        prd = gh_json(f'repos/coder/coder/pulls/{pr_num}')
        ms = (prd.get('mergeable'), prd.get('mergeable_state'), prd.get('draft'))
    print(f"  run={wr['id']} pr=#{pr_num} sha={sha[:7]} pr_state={ms}")
    print(f"    ci runs: {ci_ev}")
    print(f"    'required' check-runs: {req_list}")

# 2. Fetch all merged PRs in Dec 4 08:40 .. Dec 7 17:53 UTC
print("\n=== 2. MERGED PRs IN DEC 4-7 WINDOW ===")
prs_all_base = []
seen = set()
for page in range(1, 5):
    batch = gh_json(f'repos/coder/coder/pulls?state=closed&sort=updated&direction=desc&per_page=100&page={page}')
    if not batch: break
    for p in batch:
        if p['number'] in seen: continue
        seen.add(p['number'])
        ma = p.get('merged_at')
        if ma and '2026-12-04T08:40:00Z' <= ma <= '2026-12-07T17:53:00Z':
            prs_all_base.append(p)
print(f"Merged PRs (any base) in 2026-12-04T08:40Z..2026-12-07T17:53Z: {len(prs_all_base)}")
print(f"Merged PRs (base=main) in window: {sum(1 for p in prs_all_base if p['base']['ref']=='main')}")

def inspect_pr(p):
    sha = p['head']['sha']
    ma = ts(p['merged_at'])
    wrs = gh_json(f'repos/coder/coder/actions/runs?head_sha={sha}&per_page=30')['workflow_runs']
    crs = gh_json(f'repos/coder/coder/commits/{sha}/check-runs?check_name=required&per_page=30')['check_runs']
    pr_ci = [w for w in wrs if w['name']=='ci' and w['event']=='pull_request']
    cr_ci = [w for w in wrs if w['name']=='ci' and w['event']=='create']
    ok_pr_runs = sorted([ts(w['updated_at']) for w in pr_ci if w['conclusion']=='success' and ts(w['updated_at']) <= ma])
    # Distinguish required check runs from pull_request vs create by matching suite or completed_at > created+60s
    ok_reqs = sorted([ts(c['completed_at']) for c in crs if c['conclusion']=='success' and c['completed_at'] and ts(c['completed_at']) <= ma])
    # Also match exact pull_request required check runs via check_suite_id
    pr_suites = {w['check_suite_id'] for w in pr_ci}
    ok_pr_reqs = sorted([ts(c['completed_at']) for c in crs if c['conclusion']=='success' and c['completed_at'] and ts(c['completed_at']) <= ma and c['check_suite']['id'] in pr_suites])
    return {
        'num': p['number'], 'base': p['base']['ref'], 'merged_at': ma, 'created_at': ts(p['created_at']),
        'ok_pr_runs': ok_pr_runs, 'ok_reqs': ok_reqs, 'ok_pr_reqs': ok_pr_reqs,
        'pr_ci_summary': [(w['event'], w['conclusion'], w['created_at'][11:19], w['updated_at'][11:19]) for w in pr_ci+cr_ci]
    }

with ThreadPoolExecutor(max_workers=8) as ex:
    res = list(ex.map(inspect_pr, sorted(prs_all_base, key=lambda x: x['merged_at'])))

for label, filt in [("ALL BASES", lambda r: True), ("MAIN ONLY", lambda r: r['base']=='main')]:
    sub = [r for r in res if filt(r)]
    d_last_pr_req = [(r['merged_at'] - r['ok_pr_reqs'][-1]).total_seconds()/3600 for r in sub if r['ok_pr_reqs']]
    d_first_pr_req = [(r['merged_at'] - r['ok_pr_reqs'][0]).total_seconds()/3600 for r in sub if r['ok_pr_reqs']]
    d_last_any_req = [(r['merged_at'] - r['ok_reqs'][-1]).total_seconds()/3600 for r in sub if r['ok_reqs']]
    d_first_any_req = [(r['merged_at'] - r['ok_reqs'][0]).total_seconds()/3600 for r in sub if r['ok_reqs']]
    d_pr_run = [(r['merged_at'] - r['ok_pr_runs'][-1]).total_seconds()/3600 for r in sub if r['ok_pr_runs']]
    print(f"\n--- {label} (total={len(sub)}) ---")
    if d_last_pr_req:  print(f"  last PR required -> merge (n={len(d_last_pr_req)}): med={statistics.median(d_last_pr_req):.2f}h mean={statistics.mean(d_last_pr_req):.2f}h")
    if d_first_pr_req: print(f"  first PR required -> merge (n={len(d_first_pr_req)}): med={statistics.median(d_first_pr_req):.2f}h")
    if d_last_any_req: print(f"  last ANY required -> merge (n={len(d_last_any_req)}): med={statistics.median(d_last_any_req):.2f}h")
    if d_first_any_req:print(f"  first ANY required -> merge (n={len(d_first_any_req)}): med={statistics.median(d_first_any_req):.2f}h")
    if d_pr_run:       print(f"  last green PR ci run -> merge (n={len(d_pr_run)}): med={statistics.median(d_pr_run):.2f}h")

no_pr_req = [r for r in res if not r['ok_pr_reqs']]
print(f"\nMerged PRs with NO green PR 'required' check before merge: {len(no_pr_req)}")
for r in no_pr_req:
    print(f"  PR #{r['num']} base={r['base']} merged={r['merged_at'].isoformat()} runs={r['pr_ci_summary']}")
