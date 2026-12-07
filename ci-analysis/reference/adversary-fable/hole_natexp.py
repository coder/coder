# Natural experiment: PRs whose head SHA already carried the create-event required=success, that were approved and had
# auto-merge switched on BEFORE the PR run's own required finished. If the create-event check satisfied the gate,
# GitHub auto-merge would have merged at that moment. It merged only seconds after the PR run's required went green.
import subprocess,json
def gh(path,jq):
    r=subprocess.run(['gh','api',path,'--jq',jq],capture_output=True,text=True); return json.loads(r.stdout)
import re
rows=[l for l in open('/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/hole_verify.out')]
for l in rows:
    n=int(re.match(r'#(\d+)',l).group(1))
    p=gh('repos/coder/coder/pulls/%d'%n,'{m:.merged_at,sha:.head.sha,c:.created_at}')
    tl=gh('repos/coder/coder/issues/%d/timeline?per_page=100'%n,'[.[]|select(.event=="auto_merge_enabled" or .event=="reviewed" or .event=="ready_for_review" or .event=="committed" or .event=="head_ref_force_pushed")|{e:.event,t:(.created_at//.submitted_at//.committer.date),s:.state}]')
    am=sorted(e['t'] for e in tl if e['e']=='auto_merge_enabled'); ap=sorted(e['t'] for e in tl if e['e']=='reviewed' and e['s']=='approved')
    cr=re.search(r'create:success@(\S+)',l).group(1); pg=re.findall(r'pull_request:success@(\S+)',l)[0]
    if am and ap:
        ready=max(am[0],ap[0])[5:19]
        verdict='HELD by gate %s -> %s despite green create-event required'%(ready,pg) if cr<ready<pg else 'not a test (ready %s outside window)'%ready
        print('#%d create-required green %s | approved %s | auto-merge on %s | PR-run required green %s | merged %s | %s'%(n,cr,ap[0][5:19],am[0][5:19],pg,p['m'][5:19],verdict))
    else:
        print('#%d no auto-merge event (approved %s)'%(n,ap[0][5:19] if ap else None))
