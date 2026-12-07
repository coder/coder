import subprocess,json,datetime as dt
T=lambda s: dt.datetime.strptime(s,'%Y-%m-%dT%H:%M:%SZ')
Q='''query($q:String!,$c:String){search(query:$q,type:ISSUE,first:50,after:$c){pageInfo{hasNextPage endCursor} nodes{... on PullRequest{number createdAt mergedAt headRefOid baseRefName isCrossRepository author{login}
 timelineItems(first:30,itemTypes:[AUTO_MERGE_ENABLED_EVENT,PULL_REQUEST_REVIEW,READY_FOR_REVIEW_EVENT]){nodes{__typename ... on AutoMergeEnabledEvent{createdAt} ... on PullRequestReview{state submittedAt} ... on ReadyForReviewEvent{createdAt}}}}}}}'''
cands=[];tot=0
for rng in ('2026-11-20..2026-12-07','2026-11-01..2026-11-19','2026-10-12..2026-10-31'):
    cur=None
    while True:
        a=['gh','api','graphql','-f','query='+Q,'-f','q=repo:coder/coder is:pr is:merged base:main merged:'+rng]
        if cur: a+=['-f','c='+cur]
        r=subprocess.run(a,capture_output=True,text=True)
        d=json.loads(r.stdout)['data']['search']
        for n in d['nodes']:
            if not n: continue
            tot+=1
            if n['isCrossRepository']: continue
            am=[T(e['createdAt']) for e in n['timelineItems']['nodes'] if e['__typename']=='AutoMergeEnabledEvent']
            ap=[T(e['submittedAt']) for e in n['timelineItems']['nodes'] if e['__typename']=='PullRequestReview' and e['state']=='APPROVED' and e['submittedAt']]
            if not am or not ap: continue
            c=T(n['createdAt']); ready=max(min(am),min(ap)); m=T(n['mergedAt'])
            if (ready-c).total_seconds()<=9*60 and (m-ready).total_seconds()>=120:
                cands.append(dict(n=n['number'],created=n['createdAt'],ready=ready.strftime('%Y-%m-%dT%H:%M:%SZ'),merged=n['mergedAt'],sha=n['headRefOid'],author=n['author']['login'] if n['author'] else None))
        if not d['pageInfo']['hasNextPage']: break
        cur=d['pageInfo']['endCursor']
print('merged-to-main PRs scanned',tot,'candidates (approved + auto-merge on within 9 min of opening, merged >=2 min later):',len(cands))
json.dump(cands,open('/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/hole_cands.json','w'))
for c in cands: print(c)
