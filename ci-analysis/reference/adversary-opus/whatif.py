import json,collections
from datetime import datetime as D
f=lambda s:D.fromisoformat(s.replace('Z','+00:00'))
DD='/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data/'
R={str(json.loads(l)['id']):json.loads(l) for l in open(DD+'runs.jsonl')}
J=collections.defaultdict(list)
for l in open(DD+'alljobs.jsonl'):
    j=json.loads(l); J[str(j['run'])].append(j)
REQ=('fmt','lint','lint-docs','lint-actions','gen','test-go-pg-17','test-go-race-pg','test-js','test-e2e','offlinedocs','sqlc-vet','check-build')
def isreq(n): return n in REQ or n.startswith('test-go-pg (')
def q(a,p):
    a=sorted(a); k=(len(a)-1)*p; i=int(k); return a[i]+(a[min(i+1,len(a)-1)]-a[i])*(k-i)
runs=[]
for rid,js in J.items():
    r=R.get(rid)
    if not r or r['event']!='pull_request' or r['conclusion']!='success': continue
    st0=f(r['run_started_at'])
    e={j['name']:(f(j['completed_at'])-st0).total_seconds()/60 for j in js if isreq(j['name']) and j['conclusion']=='success' and j['completed_at']}
    if e: runs.append(e)
def model(adj):
    w=[]
    for e in runs:
        v=[]
        for n,t in e.items():
            a=adj.get(n,0)
            if a is None: continue
            v.append(max(0.1,t-a))
        w.append(max(v))
    return round(q(w,.5),2),round(q(w,.9),2)
print(len(runs),'today',model({}))
s1={'test-go-race-pg':3}; print('race -3',model(s1))
s2=dict(s1,**{'test-e2e':1}); print('+e2e -1',model(s2))
s3=dict(s2,**{'test-go-pg (macos-latest)':None}); print('+macOS off',model(s3))
print('race -1.6 only',model({'test-go-race-pg':1.6}))
print('race +1.5 only (revert slower)',model({'test-go-race-pg':-1.5}))
print('macOS off alone',model({'test-go-pg (macos-latest)':None}))
qq=[]
for rid,js in J.items():
    r=R.get(rid)
    if not r or r['event']!='pull_request' or r['conclusion']!='success': continue
    for j in js:
        if j['name']=='test-go-pg (macos-latest)' and j['started_at'] and j['created_at']:
            qq.append((f(j['started_at'])-f(j['created_at'])).total_seconds()/60)
print('macOS queue n',len(qq),'p50 %.1f p90 %.1f max %.1f'%(q(qq,.5),q(qq,.9),max(qq)))
cut=f('2026-12-07T16:15:36Z')
n8=sum(1 for rid,js in J.items() if R.get(rid) and R[rid]['event']=='pull_request' and R[rid]['conclusion']=='success' and f(R[rid]['run_started_at'])>=cut)
print('PR green runs started after #33051 merge:',n8)
w=[]
for rid,js in J.items():
    r=R.get(rid)
    if not r or r['event']!='pull_request' or r['conclusion']!='success': continue
    st0=f(r['run_started_at']); post=st0>=cut
    v=[max(0.1,(f(j['completed_at'])-st0).total_seconds()/60-(3 if (post and j['name']=='test-go-race-pg') else 0)) for j in js if isreq(j['name']) and j['conclusion']=='success' and j['completed_at']]
    if v: w.append(max(v))
print('race -3 only on post-#33051 runs: p50 %.2f p90 %.2f'%(q(w,.5),q(w,.9)))
