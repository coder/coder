import sys,re,datetime
ts_re=re.compile(r'(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d+)Z')
def ts(s): return datetime.datetime.fromisoformat(s[:26])
for f in sys.argv[1:]:
    pk=[];start=None;done=None;first=None
    for line in open(f,errors='replace'):
        parts=line.rstrip('\n').split('\t',2)
        if len(parts)<3: continue
        body=re.sub(r'(\x1b|\^\[)\[[0-9;]*m','',parts[2]).lstrip('\ufeff')
        m=ts_re.match(body)
        if not m: continue
        t=ts(m.group(1)); rest=body[m.end():].strip()
        if start is None and 'display=Run tests' in rest: start=t
        mm=re.match(r'^(ok|FAIL|---)\s+(\S+)\s+(\S+)(.*)',rest)
        if rest.startswith('ok') or rest.startswith('FAIL\t') :
            f2=re.split(r'\s+',rest)
            if len(f2)>=3 and f2[1].startswith('github.com'):
                if first is None: first=t
                pk.append((f2[0],f2[1],f2[2],t,rest))
        if 'DONE' in rest and 'tests' in rest: done=(t,rest)
    print("==",f, "start",start, "first-pkg",first, "done",done)
    if start and first: print("  time to first package result: %.0fs"%(first-start).total_seconds())
    cached=sum(1 for p in pk if '(cached)' in p[4])
    print("  pkgs",len(pk),"cached",cached)
    rows=[]
    for st,name,d,t,rest in pk:
        if d.endswith('s') and '(cached)' not in rest:
            try: rows.append((float(d[:-1]),name.replace('github.com/coder/coder/v2/',''),(t-start).total_seconds() if start else 0))
            except: pass
    rows.sort(reverse=True)
    print("  sum of pkg test secs (non-cached): %.0f"%sum(r[0] for r in rows))
    for d,n,end in rows[:25]: print("   %7.1fs  ends@%5.0fs  %s"%(d,end,n))
