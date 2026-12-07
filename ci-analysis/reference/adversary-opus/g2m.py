import statistics as st
from datetime import datetime as D
f=lambda s:D.fromisoformat(s.replace('Z','+00:00'))
S='/home/coder/.xum/sessions/9c481d0810/scratch/'
ev={l.split()[0]:l.split()[1] for l in open(S+'g2m-ev.txt')}
g=[];gl=[];hole=[]
for l in open(S+'g2m.txt'):
    p=l.split(); n,b,m,sha=p[:4]; m=f(m)
    crs=[c.split('@') for c in (p[4].split(',') if len(p)>4 else [])]
    prs=[(f(t),c) for c,t,r in crs if ev.get(r)=='pull_request' and t!='null' and c=='success' and f(t)<=m]
    cre=[(f(t),c) for c,t,r in crs if ev.get(r)=='create' and c=='success' and f(t)<=m]
    if prs:
        g.append((m-min(prs)[0]).total_seconds()/3600); gl.append((m-max(prs)[0]).total_seconds()/3600)
    else:
        hole.append((n,b,str(m),[(c,t,ev.get(r)) for c,t,r in crs]))
print('merged',sum(1 for _ in open(S+'g2m.txt')),'with PR-run green before merge',len(g))
print('green->merge median from first green %.2f h, from last green %.2f h'%(st.median(g),st.median(gl)))
for h in hole: print('NO PR GREEN BEFORE MERGE',h)
