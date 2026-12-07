exec(open('/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/stats.py').read())
a=[];b=[];c=[]
for rid,js in by.items():
    r=runs[rid]
    if r['event']!='pull_request' or r['conclusion']!='success': continue
    rq=[j for j in js if isreq(j['name']) and j['conclusion']!='skipped']
    end=max(T(j['completed_at']) for j in rq)
    w=(end-T(r['run_started_at'])).total_seconds()/60
    if w<1: continue
    a.append(w)
    if r['run_attempt']==1: b.append(w)
    c.append((end-T(r['created_at'])).total_seconds()/60)
    if r['run_attempt']>1: print('rerun run %d attempt %d: report wall %.1f min ; from first trigger to green %.1f min'%(rid,r['run_attempt'],w,c[-1]))
print('report method           n=%d p50 %.1f p90 %.1f'%(len(a),pct(a,.5),pct(a,.9)))
print('first-attempt only      n=%d p50 %.1f p90 %.1f'%(len(b),pct(b,.5),pct(b,.9)))
print('from first trigger      n=%d p50 %.1f p90 %.1f'%(len(c),pct(c,.5),pct(c,.9)))
