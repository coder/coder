import json,collections,datetime as dt,statistics as S
W='/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/'
T=lambda s: dt.datetime.strptime(s,'%Y-%m-%dT%H:%M:%SZ')
prs=json.load(open(W+'merged_checks.json'))
main=[p for p in prs if p['base']=='main']
print('merges to main in window:',len(main))
noci=[];
for p in sorted(main,key=lambda p:p['merged_at']):
    ci=[r for r in p['push_runs'] if r['path'].endswith('ci.yaml') and r['event']=='push'] if isinstance(p['push_runs'],list) else None
    st=','.join('%s/%s'%(r['status'],r['conclusion']) for r in ci) if ci is not None else 'ERR'
    if ci is not None and not ci: noci.append(p)
    print(p['merged_at'][5:16],'#%d'%p['number'],p['merge_sha'][:8],'ci push runs:',len(ci) if ci is not None else p['push_runs'],st)
print('main merges with NO ci.yaml push run: %d of %d = %.0f%%'%(len(noci),len(main),100*len(noci)/len(main)))
canc=[p for p in main if isinstance(p['push_runs'],list) and any(r['path'].endswith('ci.yaml') and r['event']=='push' and r['conclusion']=='cancelled' for r in p['push_runs'])]
print('main merges whose ci push run exists but was cancelled:',len(canc))
