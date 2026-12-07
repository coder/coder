# Which tests failed in every failed Go job on main and on PRs, split by the -p value the job ran with.
import json,re,os,collections
W='/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/'
D='/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data/'
res=json.load(open(W+'gofails.json'))
ids={}
for f in os.listdir(D+'jobs'):
    d=json.load(open(D+'jobs/'+f))
    for j in d.get('jobs',[]): ids[(j['run_id'],j['name'])]=j['id']
ansi=re.compile(r'\x1b\[[0-9;]*m')
c=collections.Counter()
for x in sorted(res,key=lambda x:x['created']):
    t=ansi.sub('',open(W+'logs/'+str(ids[(x['run'],x['job'])])+'.log',errors='replace').read())
    top=sorted(set(m.split('/')[0] for m in re.findall(r'=== FAIL: \S+ (\S+)',t)))
    x['top']=top
    print(x['created'][5:16],x['event'][:4],x['branch'][:20].ljust(20),x['job'][:26].ljust(26),'-p',x['p'],top[:3])
m=[x for x in res if x['branch']=='main']
print('main: failed Go jobs',len(m),'in',len(set(x['run'] for x in m)),'runs')
print('main failed Go runs before #33021 (-p 8):',len(set(x['run'] for x in m if x['p']=='8')),' after (-p 16):',len(set(x['run'] for x in m if x['p']=='16')))
