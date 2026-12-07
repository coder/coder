exec(open('/home/coder/.xum/sessions/8ecb67cd7c/scratch/w/stats.py').read())
cut=T('2026-12-07T14:35:00Z')
for name in ('test-go-pg-17','test-go-pg (ubuntu-latest)'):
    for lab,f in (('before #33021',lambda j:T(j['created_at'])<cut),('after #33021',lambda j:T(j['created_at'])>=cut)):
        a=[j for j in jobs if j['name']==name and j['conclusion'] in('success','failure') and f(j)]
        n=sum(j['conclusion']=='failure' for j in a)
        print('%-28s %-14s fail %d of %d = %.0f%%'%(name,lab,n,len(a),100*n/len(a)))
q=lambda j:(T(j['started_at'])-T(j['created_at'])).total_seconds()/60
m=[j for j in jobs if j['name']=='test-go-pg (macos-latest)' and j['conclusion']!='skipped']
for j in sorted(m,key=q)[-6:]: print('macOS queue %.1f min, job created %s'%(q(j),j['created_at']))
