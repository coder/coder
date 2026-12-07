import json, pathlib, subprocess, re, statistics
from datetime import datetime
from collections import defaultdict

DATA = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data')
ANSI = re.compile(r'\x1b\[[0-9;]*[a-zA-Z]')
def ts(s): return datetime.fromisoformat(s.replace('Z', '+00:00')) if s else None
def fetch_log(jid):
    p = subprocess.run(['gh','api','--allow-escape-sequences',f'repos/coder/coder/actions/jobs/{jid}/logs'], capture_output=True, text=True)
    return ANSI.sub('', p.stdout) if p.returncode == 0 else ""

# 1. Check Makefile typesGenerated.ts target & dependencies
print("=== 1. Makefile typesGenerated.ts rule ===")
mlines = pathlib.Path("Makefile").read_text().splitlines()
for i in range(1415, 1455):
    print(f"  {i+1:4d}: {mlines[i][:150]}")

# 2. Inspect FULL make site/e2e/bin/coder section in test-e2e log (run 47866493139)
jf = json.loads((DATA/'jobs/47866493139.json').read_text())
j_e2e = next(j for j in jf['jobs'] if j['name']=='test-e2e')
log_e2e = fetch_log(j_e2e['id'])
print("\n=== 2. test-e2e make site/e2e/bin/coder exact trace (47866493139) ===")
lines = log_e2e.splitlines()
in_mc = False
for l in lines:
    if 'Run make site/e2e/bin/coder' in l: in_mc = True
    if in_mc:
        if 'Run pnpm exec playwright install' in l: break
        if not any(x in l for x in ('transforming', 'rendering chunks', 'computing gzip', 'dist/', 'out/assets/')):
            print(" ", l[:160])

# Also check playwright install step duration in test-e2e across all runs in alljobs!
print("\n=== 3. test-e2e step durations across alljobs ===")
step_durs = defaultdict(list)
with open(DATA/'alljobs.jsonl') as f:
    for l in f:
        j = json.loads(l)
        if j['name'] == 'test-e2e' and j['conclusion'] == 'success':
            for st in j.get('steps', []):
                if st.get('started_at') and st.get('completed_at'):
                    step_durs[st['name']].append((ts(st['completed_at'])-ts(st['started_at'])).total_seconds())
for k, vs in sorted(step_durs.items(), key=lambda x: -statistics.median(x[1])):
    if statistics.median(vs) >= 2:
        print(f"  {k:55s}: n={len(vs):3d} med={statistics.median(vs):5.1f}s min={min(vs):4.0f}s max={max(vs):4.0f}s")

# 4. Inspect offlinedocs Build step timestamps (47866493139)
j_off = next(j for j in jf['jobs'] if j['name']=='offlinedocs')
log_off = fetch_log(j_off['id'])
print("\n=== 4. offlinedocs Build step breakdown (47866493139) ===")
in_b = False
for l in log_off.splitlines():
    if 'Run make build/coder_docs_' in l: in_b = True
    if in_b:
        if 'Check for unstaged files' in l: break
        if any(k in l for k in ('make build/coder_docs', 'Generate ', 'create swagger', 'wrote\t', 'Finding:', 'cd offlinedocs', 'pnpm export', 'tar -czf', 'Exported', '✓', 'Building', 'docs/')):
            print(" ", l[:160])

# 5. Check check-build apt-get install zstd across 5 recent runs
print("\n=== 5. check-build apt-get install zstd timings across 5 runs ===")
cb_runs = []
for p in sorted((DATA/'jobs').glob('*.json'), reverse=True):
    jfd = json.loads(p.read_text())
    for j in jfd.get('jobs', []):
        if j['name'] == 'check-build' and j['conclusion'] == 'success':
            cb_runs.append((int(p.stem), j['id']))
            break
    if len(cb_runs) >= 5: break
for rid, jid in cb_runs:
    log = fetch_log(jid)
    t_start = t_end = newly = None
    lines = log.splitlines()
    for i, l in enumerate(lines):
        if 'sudo apt-get install -y zstd' in l:
            m = re.match(r'^(\S+Z)', l)
            if m: t_start = ts(m.group(1))
        if 'newly installed' in l:
            newly = l.strip()[-80:]
            m = re.match(r'^(\S+Z)', l)
            if m: t_end = ts(m.group(1))
            # check next line timestamp for end of step
            if i+1 < len(lines):
                m2 = re.match(r'^(\S+Z)', lines[i+1])
                if m2: t_end = ts(m2.group(1))
    dur = (t_end - t_start).total_seconds() if (t_start and t_end) else -1
    print(f"  run={rid} jid={jid} dur={dur:.1f}s line={newly}")

# 6. Check lint on main (47873371823) make lint breakdown (specifically lint/go/new-code!)
jf_m = json.loads((DATA/'jobs/47873371823.json').read_text())
j_lm = next(j for j in jf_m['jobs'] if j['name']=='lint')
log_lm = fetch_log(j_lm['id'])
print("\n=== 6. lint on main (47873371823) make lint step ===")
in_ml = False
for l in log_lm.splitlines():
    if 'Run make --output-sync=line' in l: in_ml = True
    if in_ml:
        if 'Save golangci-lint cache' in l: break
        if any(k in l for k in ('golangci-lint', 'paralleltestctx', 'intxcheck', 'lint/', 'oxlint', 'GO_LINT_NEW_CODE_BASE', '##[group]', 'elapsed', 'issues')):
            print(" ", l[:160])

# 7. Check check-build Install zstd n=4 in steps.txt: which runs had a separate "Install zstd" step?
print("\n=== 7. Why did steps.txt have 'Install zstd n=4' in check-build? ===")
iz = []
with open(DATA/'alljobs.jsonl') as f:
    for l in f:
        j = json.loads(l)
        if j['name'] == 'check-build':
            for st in j.get('steps', []):
                if 'zstd' in st['name'].lower():
                    iz.append((j['run'], st['name'], st['started_at'], st['completed_at']))
print("  Runs with zstd step:", iz)
