# Finding 1: like-for-like race job timing, 4x4 vs 8x4, from the CI logs of every green test-go-race-pg job on Dec 7.
# Needs race_logs.json (built by fetch_race.py from gh api .../actions/jobs/<id>/logs).
import json,statistics as S
o=json.load(open('/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/race_logs.json'))
full=[x for x in o if x['coderd'] and '(' not in x['coderd'] and '(' not in x['ent'] and '(' not in x['cli'] and x['p'] in('4','8') and x['par']=='4']
f=lambda s: float(s.rstrip('s'))
print('jobs where coderd, enterprise/coderd and cli all really ran (not cached):')
for p in ('4','8'):
    g=[x for x in full if x['p']==p]
    print(' -p %s x -parallel 4: n=%2d  coderd pkg median %.0fs  gotestsum DONE median %.0fs (min %.0f max %.0f)'%(p,len(g),S.median(f(x['coderd']) for x in g),S.median(float(x['done']) for x in g),min(float(x['done']) for x in g),max(float(x['done']) for x in g)))
print('matched on how much was cached (count of "(cached)" package lines):')
for lo,hi in ((80,120),(160,205),(206,275)):
    for p in ('4','8'):
        g=[float(x['done']) for x in full if x['p']==p and lo<=x['cached']<=hi]
        print('  cached %3d-%3d  -p %s: n=%2d DONE median %s'%(lo,hi,p,len(g),'%.0fs'%S.median(g) if g else '-'))
after=[x for x in o if x['created']>='2026-12-07T16:15:36Z']
print('jobs created after #33051 merged (16:15:36Z): n=%d, of which still ran -p 4: %d'%(len(after),sum(x['p']=='4' for x in after)))
