exec(open('/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/stats.py').read())
import os,subprocess,re
L='/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/logs/'
rows=[]
for f in os.listdir(D+'jobs'):
    d=json.load(open(D+'jobs/'+f))
    for j in d.get('jobs',[]):
        if j['name']=='test-go-race-pg' and j['conclusion']=='success' and j['created_at']>='2026-12-07T00:00:00Z':
            rows.append(j)
rows.sort(key=lambda j:j['created_at'])
out=[]
for j in rows:
    p=L+str(j['id'])+'.log'
    if not os.path.exists(p) or os.path.getsize(p)==0:
        with open(p,'wb') as fh:
            subprocess.run(['gh','api','--allow-escape-sequences','repos/coder/coder/actions/jobs/%d/logs'%j['id']],stdout=fh,stderr=subprocess.DEVNULL)
    t=open(p,errors='replace').read()
    def g(rx):
        m=re.search(rx,t); return m.group(1) if m else None
    pk=g(r'test-parallelism-packages: (\d+)'); pt=g(r'test-parallelism-tests: (\d+)')
    def pkg(n):
        m=re.search(r'ok  \tgithub.com/coder/coder/v2/'+n+r'\t(\S+)',t); return m.group(1) if m else None
    done=g(r'DONE \d+ tests.* in ([\d.]+)s')
    out.append(dict(id=j['id'],run=j['run_id'],created=j['created_at'],event=runs[j['run_id']]['event'],p=pk,par=pt,coderd=pkg('coderd'),ent=pkg('enterprise/coderd'),cli=pkg('cli'),done=done,cached=t.count('(cached)'),runner=j['labels'][0]))
json.dump(out,open('/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/race_logs.json','w'))
for o in out: print(o['created'][11:19],o['event'][:4],o['id'],'p=%s par=%s coderd=%s ent=%s cli=%s done=%s cached=%s'%(o['p'],o['par'],o['coderd'],o['ent'],o['cli'],o['done'],o['cached']))
