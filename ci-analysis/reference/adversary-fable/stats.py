import json,collections,datetime as dt
D='/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data/'
T=lambda s: dt.datetime.strptime(s,'%Y-%m-%dT%H:%M:%SZ')
jobs=[json.loads(l) for l in open(D+'alljobs.jsonl')]
runs={r['id']:r for r in (json.loads(l) for l in open(D+'runs.jsonl'))}
by=collections.defaultdict(list)
for j in jobs: by[j['run']].append(j)
REQ=['changes','fmt','lint','lint-docs','lint-actions','gen','test-go-pg','test-go-pg-17','test-go-race-pg','test-js','test-e2e','offlinedocs','sqlc-vet','check-build']
def isreq(n): return n in REQ or n.startswith('test-go-pg (')
def pct(a,p):
    a=sorted(a); k=(len(a)-1)*p; f=int(k); c=min(f+1,len(a)-1); return a[f]+(a[c]-a[f])*(k-f)
