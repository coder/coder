# Natural experiment: merged PRs whose merged head SHA carries a create-event required=success, that were approved
# and had auto-merge enabled BEFORE the PR run's own required went green. If the create-event check satisfied the
# gate, auto-merge would have merged them at approval time, not after the PR run's required.
import json,datetime as dt,subprocess
W='/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/'
T=lambda s: dt.datetime.strptime(s,'%Y-%m-%dT%H:%M:%SZ')
prs=json.load(open(W+'merged_checks2.json'))
for p in prs:
    suites={r['suite']:r for r in p['head_runs']}
    cr=[c for c in p['required'] if suites.get(c['suite'],{}).get('event')=='create' and c['conclusion']=='success']
    pg=sorted(T(c['completed_at']) for c in p['required'] if suites.get(c['suite'],{}).get('event')=='pull_request' and c['conclusion']=='success')
    if not cr or not pg: continue
    r=subprocess.run(['gh','api','repos/coder/coder/issues/%d/timeline?per_page=100'%p['number'],'--jq','[.[]|select(.event=="auto_merge_enabled" or .event=="auto_merge_disabled" or .event=="reviewed" or .event=="merged" or .event=="ready_for_review" or .event=="head_ref_force_pushed")|{event,t:(.created_at//.submitted_at),state}]'],capture_output=True,text=True)
    ev=json.loads(r.stdout)
    am=[T(e['t']) for e in ev if e['event']=='auto_merge_enabled']
    ap=[T(e['t']) for e in ev if e['event']=='reviewed' and e.get('state')=='approved']
    if not am or not ap: continue
    ready=max(min(am),min(ap))
    createdone=T(cr[0]['completed_at'])
    if createdone<ready<pg[0]:
        print('#%d base=%s create-required green %s | approved %s | auto-merge on %s | PR-run required green %s | merged %s  -> waited %.1f min after approval+auto-merge with a green create-event required on the SHA'%(p['number'],p['base'],createdone.time(),min(ap).time(),min(am).time(),pg[0].time(),T(p['merged_at']).time(),(T(p['merged_at'])-ready).total_seconds()/60))
print('done')
