import json,collections,statistics as st
from datetime import datetime as D
f=lambda s:D.fromisoformat(s.replace('Z','+00:00'))
DD='/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data/'
R={str(json.loads(l)['id']):json.loads(l) for l in open(DD+'runs.jsonl')}
J=collections.defaultdict(list)
for l in open(DD+'alljobs.jsonl'):
    j=json.loads(l); J[str(j['run'])].append(j)
REQ=('fmt','lint','lint-docs','lint-actions','gen','test-go-pg','test-go-pg-17','test-go-race-pg','test-js','test-e2e','offlinedocs','sqlc-vet','check-build')
def isreq(n): return n in REQ or n.startswith('test-go-pg (')
def q(a,p):
    a=sorted(a); k=(len(a)-1)*p; i=int(k); return a[i]+(a[min(i+1,len(a)-1)]-a[i])*(k-i)
walls=[];last=collections.Counter();wc=[];reqend=[]
ev=collections.Counter()
for rid,js in J.items():
    r=R.get(rid)
    if not r: ev['norun']+=1; continue
    ev[(r['event'],r['conclusion'])]+=1
    if r['event']!='pull_request' or r['conclusion']!='success': continue
    rq=[j for j in js if isreq(j['name']) and j['conclusion']=='success' and j['completed_at']]
    if not rq: continue
    st0=f(r['run_started_at']); cr=f(r['created_at'])
    lj=max(rq,key=lambda j:f(j['completed_at']))
    walls.append((f(lj['completed_at'])-st0).total_seconds()/60)
    last[lj['name']]+=1
    rj=[j for j in js if j['name']=='required']
    if rj and rj[0]['completed_at']: reqend.append((f(rj[0]['completed_at'])-cr).total_seconds()/60)
print(ev)
print('n',len(walls),'p50 %.2f p90 %.2f'%(q(walls,.5),q(walls,.9)))
print('required job end from created: n',len(reqend),'p50 %.2f p90 %.2f'%(q(reqend,.5),q(reqend,.9)))
print(last.most_common())
d1=[];d2=[];d3=[]
for rid,js in J.items():
    r=R.get(rid)
    if not r or r['event']!='pull_request' or r['conclusion']!='success': continue
    rq=[j for j in js if isreq(j['name']) and j['conclusion']=='success' and j['completed_at']]
    rj=[j for j in js if j['name']=='required']
    if not rq or not rj: continue
    le=max(f(j['completed_at']) for j in rq)
    d1.append((f(r['run_started_at'])-f(r['created_at'])).total_seconds()/60)
    d2.append((f(rj[0]['completed_at'])-le).total_seconds()/60)
    d3.append((f(rj[0]['completed_at'])-f(r['run_started_at'])).total_seconds()/60)
    if d1[-1]>1: print('start lag',rid,r['run_attempt'],round(d1[-1],1))
print('start-created p50 %.2f max %.2f'%(q(d1,.5),max(d1)),'required-after-last p50 %.2f p90 %.2f max %.2f'%(q(d2,.5),q(d2,.9),max(d2)))
print('required end from run_started p50 %.2f p90 %.2f'%(q(d3,.5),q(d3,.9)))
