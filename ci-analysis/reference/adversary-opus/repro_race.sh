#!/bin/bash
# Race job: classify Dec 7 PR runs by the -p value the log actually used, not by start time.
S=/home/coder/.xum/sessions/9c481d0810/scratch
python3 $S/racelist.py > $S/racelist.txt
awk '$1!="before"||$3>"2026-12-07T13:00"{print $2}' $S/racelist.txt | xargs -P6 -n1 $S/racecfg.sh > $S/racecfg.txt
join <(awk '{print $2,$1,$3,$4}' $S/racelist.txt | sort) <(sort $S/racecfg.txt) > $S/racejoin.txt
echo "runs split by start time vs #33051 merge (16:15:36Z) whose log shows the other -p:"
awk '($2=="after"&&$5=="P=4")||($2!="after"&&$5=="P=8"){print "  ",$1,$2,$3,"step="$4"s",$5,$6}' $S/racejoin.txt
python3 - <<'PY'
import statistics as st
rows=[l.split() for l in open('/home/coder/.xum/sessions/9c481d0810/scratch/racejoin.txt')]
for P in ('P=4','P=8'):
    a=[float(r[3]) for r in rows if r[4]==P]
    w=[float(r[3]) for r in rows if r[4]==P and r[5]!='coderd=']
    c=[float(r[5][7:-1]) for r in rows if r[4]==P and r[5]!='coderd=']
    print(P,'Run Tests step: all n=%d median %.0f s | runs where coderd ran n=%d median %.0f s, coderd pkg median %.0f s'%(len(a),st.median(a),len(w),st.median(w),st.median(c)))
PY
