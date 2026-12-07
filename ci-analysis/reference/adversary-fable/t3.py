exec(open('/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/stats.py').read())
R=[]
for rid,js in by.items():
    r=runs[rid]
    if r['event']!='pull_request' or r['conclusion']!='success': continue
    st=T(r['run_started_at'])
    e={j['name']:(T(j['completed_at'])-st).total_seconds()/60 for j in js if isreq(j['name']) and j['conclusion']!='skipped'}
    if max(e.values())<1: continue
    R.append(e)
print(len(R))
def model(adj,drop=()):
    w=[]
    for e in R:
        v=[max(0,t-adj.get(n,0)) for n,t in e.items() if n not in drop]
        w.append(max(v))
    return round(pct(w,.5),1),round(pct(w,.9),1)
M='test-go-pg (macos-latest)'
print('today',model({}))
print('race-3',model({'test-go-race-pg':3}))
print('+e2e-1',model({'test-go-race-pg':3,'test-e2e':1}))
print('+mac off',model({'test-go-race-pg':3,'test-e2e':1},drop=(M,)))
for od in (1.7,2.0):
  for pg in (0.3,0.37):
    a={'test-go-race-pg':3+pg,'test-e2e':1+pg,'offlinedocs':od,'test-go-pg-17':pg,'test-go-pg (ubuntu-latest)':pg,'gen':pg}
    print('+small od',od,'pg',pg,model(a,drop=(M,)))
a={'test-go-race-pg':3.3,'test-e2e':1.3,'offlinedocs':1.7,'test-go-pg-17':.3,'test-go-pg (ubuntu-latest)':.3,'gen':.3}
for race,e2e in ((4.5,2),(4.8,3.3),(5,3),(7.5,3),(4.5,3)):
    b=dict(a); b['test-go-race-pg']=race+.3; b['test-e2e']=e2e+.3
    print('final race',race,'e2e',e2e,model(b,drop=(M,)))
# macOS off gate alone
print('mac off alone',model({},drop=(M,)))
print('race-3 alone p50/p90',model({'test-go-race-pg':3}))
