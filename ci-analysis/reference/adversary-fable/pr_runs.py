import subprocess,json
W='/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/'
prs=json.load(open(W+'merged_checks.json'))
for p in prs:
    r=subprocess.run(['gh','api','repos/coder/coder/actions/runs?head_sha=%s&per_page=100'%p['head_sha'],'--jq','[.workflow_runs[]|select(.path|endswith("ci.yaml"))|{id,event,status,conclusion,created_at,updated_at,run_started_at,run_attempt,suite:.check_suite_id}]'],capture_output=True,text=True)
    try: p['head_runs']=json.loads(r.stdout)
    except Exception: p['head_runs']=None
    r=subprocess.run(['gh','api','repos/coder/coder/pulls/%d/reviews?per_page=100'%p['number'],'--jq','[.[]|select(.state=="APPROVED")|.submitted_at]'],capture_output=True,text=True)
    try: p['approvals']=json.loads(r.stdout)
    except Exception: p['approvals']=None
json.dump(prs,open(W+'merged_checks2.json','w'))
print(len(prs), sum(1 for p in prs if p['head_runs'] is None))
