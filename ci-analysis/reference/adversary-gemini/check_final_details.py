import json, pathlib, subprocess, re, statistics
from datetime import datetime

DATA = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data')
ANSI = re.compile(r'\x1b\[[0-9;]*[a-zA-Z]')
def fetch_log(jid):
    p = subprocess.run(['gh','api','--allow-escape-sequences',f'repos/coder/coder/actions/jobs/{jid}/logs'], capture_output=True, text=True)
    return ANSI.sub('', p.stdout) if p.returncode == 0 else ""

# 1. Actual stdout of Upload test stats to Datadog in green test-go-race-pg AND test-go-pg-17 (47873905930)!
print("=== 1. ACTUAL STDOUT OF UPLOAD TEST STATS TO DATADOG ===")
jf = json.loads((DATA/'jobs/47873905930.json').read_text())
for jname in ['test-go-race-pg', 'test-go-pg-17', 'test-go-pg (ubuntu-latest)']:
    j = next(jj for jj in jf['jobs'] if jj['name'] == jname)
    log = fetch_log(j['id'])
    lines = log.splitlines()
    idx = next((i for i, l in enumerate(lines) if 'owner: coder' in l or 'Downloading DataDog CI binary' in l), None)
    # search for the SECOND occurrence (execution output, after the script echo)
    occ = [i for i, l in enumerate(lines) if 'Downloading DataDog CI binary' in l]
    print(f"--- {jname} (occurrences={len(occ)}) ---")
    if occ:
        start = occ[-1]
        for l in lines[max(0,start-2):start+25]:
            if 'Post ' in l or 'Complete job' in l: break
            print(" ", l[:150])

# 2. Check why test-go-pg-17 has 'Upload test stats to Datadog' AND check if gotests.xml is even created!
print("\n=== 2. Check gotests.xml in Makefile and workflows ===")
for p in [pathlib.Path('Makefile'), pathlib.Path('.github/actions/test-go-pg/action.yaml'), pathlib.Path('.github/workflows/ci.yaml')]:
    for i, l in enumerate(p.read_text().splitlines(), 1):
        if 'gotests.xml' in l or 'junitfile' in l or 'upload-datadog' in l:
            print(f"  {p}:{i}: {l.strip()[:120]}")

# 3. Check ALL 6 Pixel stacked bar chart runs!
# HTML: [["PR 07:14",2.44,0.03],["main 09:37",2.11,0.44],["PR 14:46",2.45,1.92],["main 15:38",2.05,4.92],["main 18:15",1.16,6.68],["main 06:21 ✗",1.19,7.09]]
# Note: 07:14 = 47770054431 (created 07:13:14, sb starts ~07:14), 09:37 = 47791746742, 14:46 = 47357435638, 15:38 = 47856191258, 18:15 = 47394660079 (created 18:09), 06:21 = 47488521766
print("\n=== 3. PIXEL STACKED BARS (screenshot time vs total/slot time) ===")
pix_runs = [
    ("PR 07:14", 47770054431, 2.44, 0.03),
    ("main 09:37", 47791746742, 2.11, 0.44),
    ("PR 14:46", 47357435638, 2.45, 1.92),
    ("main 15:38", 47856191258, 2.05, 4.92),
    ("main 18:15", 47394660079, 1.16, 6.68),
    ("main 06:21 ✗", 47488521766, 1.19, 7.09),
]
for lbl, rid, h_shot, h_wait in pix_runs:
    jfd = json.loads((DATA/'jobs'/f'{rid}.json').read_text())
    sb = next(j for j in jfd['jobs'] if j['name']=='Storybook')
    log = fetch_log(sb['id'])
    # Parse "Screenshot of '...' taken in X.XXXs" and total Snapshot step duration & story count
    shot_ts = [float(m.group(1)) for m in re.finditer(r'Screenshot of .+ taken in ([\d.]+)s', log)]
    # get first and last timestamp of screenshot phase
    snap_lines = [l for l in log.splitlines() if 'Screenshot of ' in l or 'Taking screenshot of ' in l]
    if snap_lines:
        t0 = datetime.fromisoformat(snap_lines[0].split()[0].replace('Z','+00:00'))
        t1 = datetime.fromisoformat(snap_lines[-1].split()[0].replace('Z','+00:00'))
        wall_s = (t1 - t0).total_seconds()
    else:
        wall_s = 0
    # concurrency? look for "concurrency" or "browser" or slots in log
    m_conc = re.search(r'(?:concurrency|workers|slots|pages)[^\n]{0,40}', log, re.I)
    n_shots = len(shot_ts)
    mean_shot = statistics.mean(shot_ts) if shot_ts else 0
    # If concurrency C (say 32?): slot_time = wall_s * C / n_shots
    print(f"  {lbl:14s} run={rid}: n_shots={n_shots} wall={wall_s:6.1f}s mean_shot={mean_shot:.2f}s (HTML {h_shot}+{h_wait}={h_shot+h_wait:.2f}s) implied_C={(h_shot+h_wait)*n_shots/wall_s if wall_s else 0:.1f}")

# 4. Check Gantt macOS bar rendering math in ci-speed-map.html lines 106-116!
print("\n=== 4. GANTT MACOS BAR COORDS & OVERLAP CHECK ===")
# line 106: ["test-go-pg macOS",4.32,5.12,1,21,11.5]
# line 110-114:
#   let s0=st (0.38);
#   if(g[5]){ rect(x(0.38), width=x(0.38+11.5)-x(0.38), fill='#7f1d1d') }  -> from 0.38m to 11.88m!
#   rect(x(0.38), width=x(0.38+4.32)-x(0.38), fill='#e4e4e7')              -> from 0.38m to 4.70m, ON TOP OF THE RED BAR!
#   whisker from 0.38+4.32=4.70m to 0.38+5.12=5.50m, ALSO ON TOP OF THE RED BAR!
# Meanwhile actual macOS p90 END time from run start = 16.23m (PR) / 16.40m (all), NOT 11.88m or 5.50m!
print("  In HTML SVG: red queue bar spans [0.38m, 11.88m]; white exec bar spans [0.38m, 4.70m] OVERLAPPING the red bar; whisker spans [4.70m, 5.50m] INSIDE the red bar!")
print("  Actual macOS p90 completion time from run start (PR n=109): 16.23m (queue 11.78m + exec ~4.4m), p50 completion time: 5.82m (start 1.2m in gantt.json, NOT 0.38m!)")

# 5. Check O[] scatter bubble 'runner(min/run)' units!
print("\n=== 5. SCATTER BUBBLE SIZE 'runner(min/run)' IN O[] ===")
html = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/ci-speed-map.html').read_text()
m = re.search(r'const O=\[(.*?)\];', html, re.S)
import ast
# parse entries roughly
for line in m.group(1).strip().splitlines():
    line = line.strip().rstrip(',')
    if not line.startswith('['): continue
    row = ast.literal_eval(line)
    if row[4] != 0:
        print(f"  runner={str(row[4]):5s} | big={row[2]:20s} | {row[1]}")
