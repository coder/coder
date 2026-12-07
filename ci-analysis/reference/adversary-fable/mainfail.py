import json,os,subprocess,re,collections
D='/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data/'
L='/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/logs/'
runs={r['id']:r for r in (json.loads(l) for l in open(D+'runs.jsonl'))}
res=[]
for f in sorted(os.listdir(D+'jobs')):
    d=json.load(open(D+'jobs/'+f))
    for j in d.get('jobs',[]):
        r=runs[j['run_id']]
        if j['conclusion']=='failure' and j['name'].startswith('test-go') and r['event'] in('push','pull_request'):
            p=L+str(j['id'])+'.log'
            if not os.path.exists(p) or os.path.getsize(p)==0:
                with open(p,'wb') as fh: subprocess.run(['gh','api','--allow-escape-sequences','repos/coder/coder/actions/jobs/%d/logs'%j['id']],stdout=fh,stderr=subprocess.DEVNULL)
            t=open(p,errors='replace').read()
            fails=sorted(set(re.findall(r'=== FAIL: (\S+) (\S+)',t)))
            top=sorted(set(n.split('/')[0] for _,n in fails))
            pk=re.search(r'test-parallelism-packages: (\d+)',t); 
            res.append(dict(run=j['run_id'],event=r['event'],branch=r['head_branch'],created=j['created_at'],job=j['name'],tests=top,p=pk.group(1) if pk else None,panic=('panic:' in t),timeout=('test timed out' in t), sz=len(t)))
json.dump(res,open('/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/gofails.json','w'))
for x in sorted(res,key=lambda x:x['created']):
    print(x['created'][5:16],x['event'][:4],x['branch'][:18].ljust(18),x['job'][:26].ljust(26),'p=%s'%x['p'],x['tests'][:4],'timeout' if x['timeout'] else '', 'sz=%d'%x['sz'])
