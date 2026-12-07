import json,ast,statistics as st,sys
from datetime import datetime as D
f=lambda s:D.fromisoformat(s.replace('Z','+00:00'))
DD='/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data/'
R={str(json.loads(l)['id']):json.loads(l) for l in open(DD+'runs.jsonl')}
cut=f('2026-12-07T16:15:36Z')
cut2=f('2026-12-07T14:34:59Z') # #33021
res={'before':[],'between':[],'after':[]}
for l in open(DD+'alljobs.jsonl'):
    j=json.loads(l)
    if j['name']!='test-go-race-pg' or j['conclusion']!='success': continue
    r=R.get(str(j['run']))
    S=j['steps'] if isinstance(j['steps'],list) else ast.literal_eval(j['steps'])
    d=[(f(s['completed_at'])-f(s['started_at'])).total_seconds() for s in S if s['name']=='Run Tests' and s.get('completed_at')]
    if not d: continue
    t=f(j['started_at']); ev=r['event'] if r else '?'
    k='before' if t<cut2 else ('between' if t<cut else 'after')
    res[k].append((d[0],ev))
for k,v in res.items():
    a=[x for x,_ in v]; p=[x for x,e in v if e=='pull_request']
    print(k,'all n=%d med=%s'%(len(a),st.median(a) if a else None),'PR n=%d med=%s'%(len(p),st.median(p) if p else None))
b=[x for x,_ in res['before']+res['between']]; print('before-33051 all',len(b),st.median(b))
import collections
for k,v in res.items():
    c=collections.defaultdict(list)
    for x,e in v: c[e].append(x)
    print(k,{e:(len(x),st.median(x)) for e,x in c.items()})
