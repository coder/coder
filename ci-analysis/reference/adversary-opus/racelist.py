import json,ast
from datetime import datetime as D
f=lambda s:D.fromisoformat(s.replace('Z','+00:00'))
DD='/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data/'
R={str(json.loads(l)['id']):json.loads(l) for l in open(DD+'runs.jsonl')}
cut=f('2026-12-07T16:15:36Z'); cut2=f('2026-12-07T14:34:59Z')
for l in open(DD+'alljobs.jsonl'):
    j=json.loads(l)
    if j['name']!='test-go-race-pg' or j['conclusion']!='success': continue
    r=R.get(str(j['run']))
    if not r or r['event']!='pull_request': continue
    t=f(j['started_at'])
    if t<cut2- (cut-cut2): continue
    k='before' if t<cut2 else ('between' if t<cut else 'after')
    S=ast.literal_eval(j['steps']) if isinstance(j['steps'],str) else j['steps']
    d=[(f(s['completed_at'])-f(s['started_at'])).total_seconds() for s in S if s['name']=='Run Tests']
    print(k,j['run'],j['started_at'],d[0] if d else '')
