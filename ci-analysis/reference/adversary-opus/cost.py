import json,collections,statistics as st
from datetime import datetime as D
f=lambda s:D.fromisoformat(s.replace('Z','+00:00'))
DD='/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data/'
R={str(json.loads(l)['id']):json.loads(l) for l in open(DD+'runs.jsonl')}
J=collections.defaultdict(list)
for l in open(DD+'alljobs.jsonl'):
    j=json.loads(l); J[str(j['run'])].append(j)
rc=collections.Counter(); 
per=collections.defaultdict(list); tot=[]
for rid,js in J.items():
    r=R.get(rid)
    if not r or r['event']!='pull_request' or r['conclusion']!='success': continue
    m=collections.Counter()
    for j in js:
        if not j['started_at'] or not j['completed_at']: continue
        d=(f(j['completed_at'])-f(j['started_at'])).total_seconds()/60
        if d<0: continue
        m[j['runner']]+=d; rc[(j['name'],j['runner'])]+=1
    for k in set(list(m)+list(per)): per[k].append(m.get(k,0))
    tot.append(sum(m.values()))
print('runs',len(tot),'mean runner-min %.1f median %.1f'%(st.mean(tot),st.median(tot)))
for k,v in per.items(): print(k, 'mean %.1f'%st.mean(v))
import itertools
for (n,ru),c in sorted(rc.items()): print(n[:28],ru,c)
