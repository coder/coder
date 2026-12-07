import json,datetime as dt,statistics as S
W='/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/'
T=lambda s: dt.datetime.strptime(s,'%Y-%m-%dT%H:%M:%SZ')
prs=json.load(open(W+'merged_checks2.json'))
rows=[]
for p in prs:
    m=T(p['merged_at'])
    suites={r['suite']:r for r in p['head_runs']}
    req=[]
    for c in p['required']:
        r=suites.get(c['suite'])
        req.append((c['completed_at'],c['conclusion'],r['event'] if r else '?'))
    req.sort()
    prgreen=[T(c) for c,concl,ev in req if concl=='success' and ev=='pull_request' and T(c)<=m]
    creategreen=[T(c) for c,concl,ev in req if concl=='success' and ev=='create']
    appr=[T(a) for a in (p['approvals'] or []) if T(a)<=m]
    first=min(prgreen) if prgreen else None
    rows.append(dict(n=p['number'],base=p['base'],merged=m,first_green=first,last_green=max(prgreen) if prgreen else None,create=bool(creategreen),appr=max(appr) if appr else None,req=req))
h=lambda a,b:(b-a).total_seconds()/3600
for label,sel in (('all merged PRs',rows),('base=main',[r for r in rows if r['base']=='main'])):
    g=[r for r in sel if r['first_green']]
    print(label,'n=%d, with a green PR-run required on the merged head SHA before merge: %d'%(len(sel),len(g)))
    a=[h(r['first_green'],r['merged']) for r in g]
    print('  green(head SHA required success) -> merge: median %.2f h, p25 %.2f, p75 %.2f, share under 30 min %.0f%%'%(S.median(a),sorted(a)[len(a)//4],sorted(a)[3*len(a)//4],100*sum(x<0.5 for x in a)/len(a)))
    # was approval already in place when CI went green?
    w=[r for r in g if r['appr']]
    wait_ci=[r for r in w if r['appr']<=r['first_green']]
    print('  approved before CI went green on the merged SHA (CI was the last gate): %d of %d = %.0f%%'%(len(wait_ci),len(w),100*len(wait_ci)/len(w)))
    b=[h(max(r['first_green'],r['appr']),r['merged']) for r in w]
    print('  (green AND approved) -> merge: median %.2f h'%S.median(b))
    c=[h(r['first_green'],r['merged']) for r in wait_ci]
    if c: print('  for those approved-first PRs, green -> merge: median %.2f h (%.0f min)'%(S.median(c),60*S.median(c)))
nog=[r['n'] for r in rows if not r['first_green']]
print('merged with NO successful PR-run required on head SHA before merge:',nog)
for r in rows:
    if not r['first_green']: print(' ',r['n'],r['base'],r['merged'],r['req'])
print('merged PRs whose head SHA carries a create-event required=success:',sum(r['create'] for r in rows),'of',len(rows))
