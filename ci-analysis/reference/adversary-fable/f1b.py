# How many of the 153 runs behind the what-if already ran the race job at 4x4 (the config the first what-if row "goes back" to)?
exec(open('/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/stats.py').read())
o={x['run']:x for x in json.load(open('/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/race_logs.json'))}
n=0;p8=0;p4=0;other=0;pre=0
for rid,js in by.items():
    r=runs[rid]
    if r['event']!='pull_request' or r['conclusion']!='success': continue
    rj=[j for j in js if j['name']=='test-go-race-pg' and j['conclusion']=='success']
    if not rj: continue
    n+=1
    if rj[0]['created_at']<'2026-12-07T00:00:00Z': pre+=1; p4+=1   # #33051 merged 2026-12-07T16:15:36Z; before that main was 4x4
    elif o.get(rid,{}).get('p')=='8': p8+=1
    elif o.get(rid,{}).get('p')=='4': p4+=1
    else: other+=1
print('green PR runs with a race job: %d ; ran -p 4: %d (of which %d before Dec 7, by date) ; ran -p 8: %d ; other/unknown: %d'%(n,p4,pre,p8,other))
