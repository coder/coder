import subprocess,json,datetime as dt,collections
T=lambda s: dt.datetime.strptime(s,'%Y-%m-%dT%H:%M:%SZ')
Q='''query($q:String!,$c:String){search(query:$q,type:ISSUE,first:25,after:$c){pageInfo{hasNextPage endCursor} nodes{... on PullRequest{number createdAt mergedAt headRefOid isCrossRepository
 commits(last:1){nodes{commit{checkSuites(first:40){nodes{conclusion status updatedAt workflowRun{event createdAt workflow{name}}}}}}}}}}}'''
tot=0;withcreate=0;early=[];noprgreen=[]
for rng in ('2026-11-20..2026-12-07','2026-11-01..2026-11-19','2026-10-12..2026-10-31'):
    cur=None
    while True:
        a=['gh','api','graphql','-f','query='+Q,'-f','q=repo:coder/coder is:pr is:merged base:main merged:'+rng]
        if cur: a+=['-f','c='+cur]
        r=subprocess.run(a,capture_output=True,text=True)
        try: d=json.loads(r.stdout)['data']['search']
        except Exception as e: print('ERR',r.stdout[:200],r.stderr[:200]); break
        for n in d['nodes']:
            if not n or n['isCrossRepository']: continue
            tot+=1
            cs=[s for s in n['commits']['nodes'][0]['commit']['checkSuites']['nodes'] if s['workflowRun'] and s['workflowRun']['workflow']['name']=='ci']
            cr=[s for s in cs if s['workflowRun']['event']=='create' and s['conclusion']=='SUCCESS']
            pr=[s for s in cs if s['workflowRun']['event']=='pull_request']
            if not cr: continue
            withcreate+=1
            m=T(n['mergedAt'])
            ok=[s for s in pr if s['conclusion']=='SUCCESS' and T(s['updatedAt'])<=m+dt.timedelta(seconds=5)]
            if not ok:
                early.append((n['number'],n['mergedAt'],[(s['conclusion'],s['workflowRun']['createdAt'],s['updatedAt']) for s in pr]))
        if not d['pageInfo']['hasNextPage']: break
        cur=d['pageInfo']['endCursor']
print('same-repo PRs merged to main scanned:',tot)
print('with a create-event ci success on the merged head SHA:',withcreate)
print('of those, merged with no successful pull_request ci run finished by merge time:',len(early))
for e in early[:20]: print(' ',e)
