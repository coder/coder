import subprocess,json
W='/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/'
prs=json.load(open(W+'merged.json'))
def gh(path,jq):
    r=subprocess.run(['gh','api',path,'--jq',jq],capture_output=True,text=True)
    try: return json.loads(r.stdout)
    except Exception: return {'err':(r.stdout+r.stderr)[:200]}
for p in prs:
    p['required']=gh('repos/coder/coder/commits/%s/check-runs?check_name=required&filter=all&per_page=100'%p['head_sha'],'[.check_runs[]|{id,conclusion,started_at,completed_at,suite:.check_suite.id}]')
    if p['base']=='main':
        p['push_runs']=gh('repos/coder/coder/actions/runs?head_sha=%s&per_page=100'%p['merge_sha'],'[.workflow_runs[]|{id,name,path,event,status,conclusion,created_at,run_attempt}]')
json.dump(prs,open(W+'merged_checks.json','w'))
print(len(prs))
