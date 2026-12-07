# Each fix applied ALONE to the same 153 runs with the report's own method (subtract the estimate from the job's end
# time, take the last required job). Compares with the "merge-gating minutes saved" the cards/scatter claim.
exec(open('/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/stats.py').read())
R=[]
for rid,js in by.items():
    r=runs[rid]
    if r['event']!='pull_request' or r['conclusion']!='success': continue
    st=T(r['run_started_at'])
    e={j['name']:(T(j['completed_at'])-st).total_seconds()/60 for j in js if isreq(j['name']) and j['conclusion']!='skipped'}
    if max(e.values())<1: continue
    R.append(e)
def model(adj,drop=()):
    w=[max(max(0,t-adj.get(n,0)) for n,t in e.items() if n not in drop) for e in R]
    return pct(w,.5),pct(w,.9)
M='test-go-pg (macos-latest)'
b50,b90=model({})
print('n=%d baseline p50 %.1f p90 %.1f'%(len(R),b50,b90))
rows=[('Race -3 min (card: 3 gating min, chat: "save about 3 min")',{'test-go-race-pg':3},()),
      ('coderd own runner, race -5 min (card: 4.5)',{'test-go-race-pg':5},()),
      ('e2e mark-fresh -1 min (card: 1)',{'test-e2e':1},()),
      ('Playwright workers, e2e -2 min (card: 2)',{'test-e2e':2},()),
      ('macOS off the gate (card/chat: p90 -3 min)',{},(M,)),
      ('Race -3 and e2e -1 together',{'test-go-race-pg':3,'test-e2e':1},()),
      ('Race -3, e2e -1, macOS off (report row 4: 8.0 / 12.4)',{'test-go-race-pg':3,'test-e2e':1},(M,))]
for name,adj,drop in rows:
    a,b=model(adj,drop); print('%-62s p50 %.1f (%+.1f)  p90 %.1f (%+.1f)'%(name,a,a-b50,b,b-b90))
