exec(open('/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/stats.py').read())
import os
cut=T('2026-12-07T16:15:36Z')
rows=[]
for f in os.listdir(D+'jobs'):
    d=json.load(open(D+'jobs/'+f))
    for j in d.get('jobs',[]):
        if j['name']!='test-go-race-pg' or j['conclusion'] not in('success','failure'): continue
        for s in j['steps']:
            if s['name']=='Run Tests' and s['completed_at'] and s['started_at']:
                dur=(dt.datetime.fromisoformat(s['completed_at'].replace('Z','+00:00'))-dt.datetime.fromisoformat(s['started_at'].replace('Z','+00:00'))).total_seconds()
                r=runs[j['run_id']]
                rows.append((j['created_at'],dur,r['event'],j['conclusion'],s['conclusion'],j['id'],j['run_id'],j['labels'][0],j['head_sha'][:8]))
rows.sort()
print(len(rows))
for label,f in [('all',lambda r:True),('step success',lambda r:r[4]=='success'),('PR step success',lambda r:r[4]=='success' and r[2]=='pull_request')]:
    b=[r[1] for r in rows if T(r[0])<cut and f(r)]; a=[r[1] for r in rows if T(r[0])>=cut and f(r)]
    print(label,'before n=%d p50=%.0f | after n=%d p50=%.0f'%(len(b),pct(b,.5),len(a),pct(a,.5)))
# Dec 7 only before
b=[r[1] for r in rows if T('2026-12-07T00:00:00Z')<=T(r[0])<cut and r[4]=='success']; print('Dec7 before cut n=%d p50=%.0f'%(len(b),pct(b,.5)))
c33021=T('2026-12-07T14:34:59Z')
b=[r[1] for r in rows if c33021<=T(r[0])<cut and r[4]=='success']; print('between #33021 and #33051 n=%d p50=%.0f'%(len(b),pct(b,.5) if b else 0))
print('after rows:')
for r in rows:
    if T(r[0])>=cut: print(r)
