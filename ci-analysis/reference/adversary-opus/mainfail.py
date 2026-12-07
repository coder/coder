import json,collections
DD='/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data/'
R={str(json.loads(l)['id']):json.loads(l) for l in open(DD+'runs.jsonl')}
J=collections.defaultdict(list)
for l in open(DD+'alljobs.jsonl'):
    j=json.loads(l); J[str(j['run'])].append(j)
c=collections.Counter()
for rid,r in sorted(R.items(),key=lambda x:x[1]['created_at']):
    if r['event']=='push' and r['head_branch']=='main' and r['conclusion']=='failure':
        fj=[j['name'] for j in J[rid] if j['conclusion']=='failure']
        c.update(fj); print(rid,r['created_at'][5:16],fj)
print(c)
