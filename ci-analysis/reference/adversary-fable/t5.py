exec(open('/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/stats.py').read())
dur=lambda j:(T(j['completed_at'])-T(j['started_at'])).total_seconds()/60
sd=lambda s:(dt.datetime.fromisoformat(s['completed_at'].replace('Z','+00:00'))-dt.datetime.fromisoformat(s['started_at'].replace('Z','+00:00'))).total_seconds()/60
MAIN={'test-go-race-pg':['Run Tests'],'Storybook':['Snapshot','Build'],'test-e2e':['Run pnpm playwright:test --forbid-only --workers 1','make coder','Run pnpm build'],'test-go-pg-17':['Test with PostgreSQL Database'],
'test-go-pg (ubuntu-latest)':['Test with PostgreSQL Database (Linux)'],'test-go-pg (windows-2022)':['Test with PostgreSQL Database (Windows)'],'test-go-pg (macos-latest)':['Test with PostgreSQL Database (macOS)'],
'test-js':['Run pnpm test:ci --max-workers "$(nproc)"'],'offlinedocs':['Build'],'lint':['make lint'],'gen':['make gen'],'check-build':['Build'],'fmt':['make fmt'],'sqlc-vet':['Setup and run sqlc vet'],'lint-docs':['Check docs','Test docs checkers'],'test-go-tailnet-integration':None,'lint-actions':None}
tot=[];over=[];cost=[];bytype=collections.defaultdict(list)
PR={'depot-ubuntu-22.04-4':0.008,'depot-ubuntu-22.04-8':0.016,'depot-ubuntu-24.04-8':0.016,'depot-ubuntu-22.04-16':0.032,'depot-ubuntu-24.04-16':0.032,'depot-windows-2022-16':0.064,'depot-macos-latest':0.08,'ubuntu-latest':0,'':0,'depot-ubuntu-22.04-64':0.128}
names=collections.Counter()
for rid,js in by.items():
    r=runs[rid]
    if r['event']!='pull_request' or r['conclusion']!='success': continue
    t=0;o=0;c=0;bt=collections.Counter()
    for j in js:
        if j['conclusion']=='skipped' or not j['started_at']: continue
        d=dur(j); t+=d
        steps={s['name']:sd(s) for s in j['steps'] if s.get('started_at') and s.get('completed_at')}
        m=MAIN.get(j['name'])
        main=sum(v for k,v in steps.items() if m and k in m) if m else None
        if m is None:
            # treat longest step as main
            main=max(steps.values()) if steps else 0
        o+=d-main
        c+=d*PR.get(j['runner'],0); bt[j['runner']]+=d*PR.get(j['runner'],0)
    tot.append(t);over.append(o);cost.append(c)
    for k,v in bt.items(): bytype[k].append(v)
n=len(tot)
print('n',n)
print('runner-min per PR run: mean %.1f median %.1f'%(sum(tot)/n,pct(tot,.5)))
print('non-main-step min: mean %.1f median %.1f ; share mean-of-totals %.0f%%'%(sum(over)/n,pct(over,.5),100*sum(over)/sum(tot)))
print('cost per PR run at assumed Depot list price: mean $%.2f median $%.2f'%(sum(cost)/n,pct(cost,.5)))
for k,v in sorted(bytype.items(),key=lambda kv:-sum(kv[1])): print('  %-24s mean $%.2f (over all %d runs)'%(k,sum(v)/n,n))
