exec(open('/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/stats.py').read())
dur=lambda j:(T(j['completed_at'])-T(j['started_at'])).total_seconds()/60
q=lambda j:(T(j['started_at'])-T(j['created_at'])).total_seconds()/60
G=json.load(open(D+'gantt.json'))
print('--- gantt check (success jobs, all 210 runs | PR-success runs only)')
for g in G:
    a=[dur(j) for j in jobs if j['name']==g['job'] and j['conclusion']=='success']
    b=[dur(j) for j in jobs if j['name']==g['job'] and j['conclusion']=='success' and runs[j['run']]['event']=='pull_request' and runs[j['run']]['conclusion']=='success']
    print('%-28s theirs %5.2f/%5.2f n=%3d | all n=%3d %5.2f/%5.2f | PRgreen n=%3d %5.2f/%5.2f'%(g['job'],g['p50'],g['p90'],g['n'],len(a),pct(a,.5),pct(a,.9),len(b),pct(b,.5),pct(b,.9)))
print('--- macOS queue (created->started), min')
for label,f in [('all',lambda j:True),('PR',lambda j:runs[j['run']]['event']=='pull_request'),('PRgreen',lambda j:runs[j['run']]['event']=='pull_request' and runs[j['run']]['conclusion']=='success')]:
    a=[q(j) for j in jobs if j['name']=='test-go-pg (macos-latest)' and j['conclusion']!='skipped' and f(j)]
    print(label,len(a),'p50 %.2f p90 %.2f max %.2f'%(pct(a,.5),pct(a,.9),max(a)))
# by hour
h=collections.defaultdict(list)
for j in jobs:
    if j['name']=='test-go-pg (macos-latest)' and j['conclusion']!='skipped': h[T(j['created_at']).hour].append(q(j))
for k in sorted(h): print(k, len(h[k]), 'med %.1f max %.1f'%(pct(h[k],.5),max(h[k])))
