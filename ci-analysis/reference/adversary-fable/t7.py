exec(open('/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/stats.py').read())
import re
sd=lambda s:(dt.datetime.fromisoformat(s['completed_at'].replace('Z','+00:00'))-dt.datetime.fromisoformat(s['started_at'].replace('Z','+00:00'))).total_seconds()/60
dur=lambda j:(T(j['completed_at'])-T(j['started_at'])).total_seconds()/60
pat=re.compile(r'^(Set up job|Pre |Post |Harden Runner|Checkout|Set up mise|Setup |Install |Download |Complete job|Normalize|Upload |Restore |Save |Start PostgreSQL|Log runner|Mount|Disable Spotlight|Cache )',re.I)
tot=0;ov=0;stepsum=0;c=collections.Counter()
for rid,js in by.items():
    r=runs[rid]
    if r['event']!='pull_request' or r['conclusion']!='success': continue
    for j in js:
        if j['conclusion']=='skipped' or not j['started_at'] or j['runner'] in('ubuntu-latest',''): continue
        tot+=dur(j)
        for s in j['steps']:
            if s.get('started_at') and s.get('completed_at'):
                d=sd(s); stepsum+=d
                if pat.match(s['name']): ov+=d; c[s['name']]+=d
print('depot job-min total %.0f, setup-pattern steps %.0f = %.0f%%'%(tot,ov,100*ov/tot))
for k,v in c.most_common(8): print('  %-40s %.0f min'%(k,v))
