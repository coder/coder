import re,sys,datetime
ts_re=re.compile(r'(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d+)Z')
def ts(s): return datetime.datetime.fromisoformat(s[:26])
f=sys.argv[1]; N=int(sys.argv[2]) if len(sys.argv)>2 else 12
rows=[];start=None
for line in open(f,errors='replace'):
    p=line.rstrip('\n').split('\t',2)
    if len(p)<3: continue
    b=re.sub(r'(\x1b|\^\[)\[[0-9;]*m','',p[2]).lstrip('\ufeff')
    m=ts_re.match(b)
    if not m: continue
    t=ts(m.group(1)); r=b[m.end():].strip()
    if start is None and 'display=Run tests' in r: start=t
    f2=re.split(r'\s+',r)
    if len(f2)>=3 and f2[0] in('ok','FAIL') and f2[1].startswith('github.com'):
        dur=0 if 'cached' in r else float(f2[2][:-1])
        rows.append(((t-start).total_seconds(),dur,f2[1].replace('github.com/coder/coder/v2/','')))
rows.sort()
print("==",f)
for e,d,n in rows[-N:]:
    if d>3: print("  end@%5.0f start@%5.0f dur %6.1f %s"%(e,e-d,d,n))
