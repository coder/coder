exec(open('/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/stats.py').read())
out=[]
for rid,js in by.items():
    r=runs[rid]
    if r['event']!='pull_request' or r['conclusion']!='success': continue
    st=T(r['run_started_at'])
    rq=[j for j in js if isreq(j['name']) and j['conclusion']!='skipped' and j['completed_at']]
    last=max(rq,key=lambda j:T(j['completed_at']))
    req=[j for j in js if j['name']=='required'][0]
    out.append(dict(run=rid,wall=(T(last['completed_at'])-st).total_seconds()/60,last=last['name'],attempt=r['run_attempt'],
      reqdone=(T(req['completed_at'])-st).total_seconds()/60, created=r['created_at'], startdiff=(st-T(r['created_at'])).total_seconds()))
print('n',len(out))
w=[o['wall'] for o in out]
print('last-required-job end: p50 %.2f p90 %.2f'%(pct(w,.5),pct(w,.9)))
w2=[o['reqdone'] for o in out]
print('required job completed: p50 %.2f p90 %.2f'%(pct(w2,.5),pct(w2,.9)))
c=collections.Counter(o['last'] for o in out)
for k,v in c.most_common(): print('%-28s %3d %4.1f%%'%(k,v,100*v/len(out)))
print('attempts',collections.Counter(o['attempt'] for o in out))
print('startdiff',collections.Counter(o['startdiff'] for o in out).most_common(5))
json.dump(out,open('/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/myreq.json','w'))
rw=sorted(json.load(open(D+'reqwalls.json')))
mine=sorted(w)
print('max abs diff vs reqwalls (sorted, first 153):',max(abs(a-b) for a,b in zip(rw,mine)) if len(mine)>=153 else 'len')
print('mine not in theirs:',[round(x,2) for x in mine if not any(abs(x-y)<0.01 for y in rw)][:10])
