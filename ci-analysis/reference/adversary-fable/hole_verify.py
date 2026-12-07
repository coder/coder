# For merged-to-main PRs flagged by hole_scan.py: list every check run named "required" on the merged head SHA,
# with the event of the ci run that produced it, against the merge time.
import subprocess,json,sys
def gh(path,jq):
    r=subprocess.run(['gh','api',path,'--jq',jq],capture_output=True,text=True); return json.loads(r.stdout)
for n in [32882,32876,32841,32833,32832,32783,32779,32724,32307,31929,31927,30883]:
    p=gh('repos/coder/coder/pulls/%d'%n,'{m:.merged_at,sha:.head.sha,by:.merged_by.login,base:.base.ref}')
    runs=gh('repos/coder/coder/actions/runs?head_sha=%s&per_page=100'%p['sha'],'[.workflow_runs[]|select(.path|endswith("ci.yaml"))|{suite:.check_suite_id,event,conclusion,attempt:.run_attempt}]')
    ev={r['suite']:r for r in runs}
    req=gh('repos/coder/coder/commits/%s/check-runs?check_name=required&filter=all&per_page=100'%p['sha'],'[.check_runs[]|{c:.conclusion,done:.completed_at,suite:.check_suite.id}]')
    req.sort(key=lambda c:c['done'] or '')
    desc=['%s:%s@%s'%(ev.get(c['suite'],{}).get('event','?'),c['c'],(c['done'] or '')[5:19]) for c in req]
    prgreen=[c for c in req if ev.get(c['suite'],{}).get('event')=='pull_request' and c['c']=='success' and c['done']<=p['m']]
    print('#%d merged %s | required checks on head SHA: %s | PR-run required green before merge: %s'%(n,p['m'][5:19],' , '.join(desc),'yes' if prgreen else 'NO'))
