import json,os,subprocess,re,collections
D='/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data/'
L='/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/logs/'
runs={r['id']:r for r in (json.loads(l) for l in open(D+'runs.jsonl'))}
ansi=re.compile(r'\x1b\[[0-9;]*m')
for f in sorted(os.listdir(D+'jobs')):
    d=json.load(open(D+'jobs/'+f))
    for j in d.get('jobs',[]):
        r=runs[j['run_id']]
        if j['conclusion']=='failure' and j['name']=='Storybook':
            p=L+str(j['id'])+'.log'
            if not os.path.exists(p) or os.path.getsize(p)==0:
                with open(p,'wb') as fh: subprocess.run(['gh','api','--allow-escape-sequences','repos/coder/coder/actions/jobs/%d/logs'%j['id']],stdout=fh,stderr=subprocess.DEVNULL)
            t=ansi.sub('',open(p,errors='replace').read())
            n500=len(re.findall(r'HTTP 500|status(?: code)? 500|500 Internal',t))
            nerd=len(re.findall(r'nerd-font-glyph-chart',t,re.I))
            st=re.findall(r'pixel: build finished with status (\S+)',t)
            errs=[l[29:200] for l in t.split('\n') if re.search(r'pixel:.*(error|fail)|##\[error\]',l,re.I)][:3]
            print(j['created_at'][5:16],r['event'][:4],r['head_branch'][:14].ljust(14),'http500=%d nerd-font=%d status=%s'%(n500,nerd,st),errs[:2])
