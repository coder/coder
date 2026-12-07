import json, pathlib, subprocess, re, statistics, time
from datetime import datetime
from collections import Counter, defaultdict
from concurrent.futures import ThreadPoolExecutor

DATA = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data')
ANSI = re.compile(r'\x1b\[[0-9;]*[a-zA-Z]')
def ts(s): return datetime.fromisoformat(s.replace('Z', '+00:00')) if s else None
def gh_json(path): return json.loads(subprocess.check_output(['gh', 'api', path], text=True))
def fetch_log(jid):
    for _ in range(3):
        p = subprocess.run(['gh','api','--allow-escape-sequences',f'repos/coder/coder/actions/jobs/{jid}/logs'], capture_output=True, text=True)
        if p.returncode == 0:
            return ANSI.sub('', p.stdout)
        time.sleep(1)
    return ""

runs = {r['id']: r for r in (json.loads(l) for l in (DATA/'runs.jsonl').read_text().splitlines() if l.strip())}

# 1. docs-pr-preview-deploy & cleanup workflows
print("=== 1. docs-pr-preview-* WORKFLOWS ===")
for wf in ['docs-pr-preview-deploy.yaml', 'docs-pr-preview-cleanup.yaml']:
    d = gh_json(f'repos/coder/coder/actions/workflows/{wf}/runs?per_page=100')
    wrs = d['workflow_runs']
    w_win = [w for w in wrs if '2026-12-04T08:40:00Z' <= w['created_at'] <= '2026-12-07T18:00:00Z']
    print(f"  {wf:32s}: last {len(wrs)}={dict(Counter(w['conclusion'] for w in wrs))} | Dec4-7 ({len(w_win)})={dict(Counter(w['conclusion'] for w in w_win))}")

# 2. PR Storybook 9 failures: check nerd-font-glyph-chart specifically!
print("\n=== 2. PR STORYBOOK 9 FAILURES: nerd-font-glyph-chart ===")
pr_sb = []
for p in sorted((DATA/'jobs').glob('*.json')):
    rid = int(p.stem)
    if rid not in runs or runs[rid]['event'] != 'pull_request': continue
    jfd = json.loads(p.read_text())
    for j in jfd.get('jobs', []):
        if j['name'] == 'Storybook' and j['conclusion'] == 'failure':
            pr_sb.append((rid, j['id'], runs[rid]['head_branch']))

def check_nerd(item):
    rid, jid, br = item
    log = fetch_log(jid)
    hits = [l.strip() for l in log.splitlines() if 'nerd-font' in l.lower() and ('❌' in l or 'timed out' in l.lower() or 'threw' in l.lower() or 'failed' in l.lower())]
    other_play = [l.strip() for l in log.splitlines() if ('play function' in l.lower() or 'Storybook build failed' in l or 'ApiError' in l)]
    return (rid, br, len(hits), hits[:1], other_play[:2])

with ThreadPoolExecutor(max_workers=6) as ex:
    for rid, br, nh, hs, op in ex.map(check_nerd, pr_sb):
        print(f"  run={rid} nerd_hits={nh} br={br[:24]} | {[h[-110:] for h in hs]} | other={[o[-90:] for o in op]}")

# 3. ALL failed Go test jobs across all 210 runs in data/jobs/!
print("\n=== 3. ALL FAILED GO TEST JOBS IN data/jobs/ ===")
go_fails = []
for p in sorted((DATA/'jobs').glob('*.json')):
    rid = int(p.stem)
    if rid not in runs: continue
    jfd = json.loads(p.read_text())
    for j in jfd.get('jobs', []):
        if j['conclusion'] == 'failure' and j['name'].startswith('test-go'):
            go_fails.append((rid, j['id'], j['name'], runs[rid]['event'], runs[rid]['created_at'], runs[rid]['head_branch']))
print(f"Total failed test-go* jobs in data/jobs/: {len(go_fails)}")

def parse_go_fail(item):
    rid, jid, jname, ev, cat, br = item
    log = fetch_log(jid)
    tests = re.findall(r'=== FAIL: (\S+) (\S+)', log)
    # top-level test name (before /)
    top = sorted({f"{pkg}:{t.split('/')[0]}" for pkg, t in tests})
    if not top:
        pkgs = re.findall(r'^.*FAIL\s+github\.com/coder/coder/v2/(\S+)', log, re.M)
        top = [f"PKG:{p}" for p in sorted(set(pkgs))]
    return (rid, ev, cat, jname, br, top)

with ThreadPoolExecutor(max_workers=8) as ex:
    gres = list(ex.map(parse_go_fail, go_fails))

test_hits = Counter()
pg17_post = []
for rid, ev, cat, jname, br, top in sorted(gres, key=lambda x: x[2]):
    for t in top:
        test_hits[t.split(':')[-1]] += 1
    if jname == 'test-go-pg-17' and cat >= '2026-12-07T14:34:59Z':
        pg17_post.append((rid, ev, cat, br, top))
    print(f"  {cat} {rid} {ev[:4]} {jname:26s} {br[:22]:22s} -> {top[:4]}")
print("\nTop Go failing tests across all failed jobs:")
for k, v in test_hits.most_common(12):
    print(f"  {k:45s}: {v}")
print(f"\nPost-#33021 test-go-pg-17 failures (n={len(pg17_post)}):")
for x in pg17_post:
    print(" ", x)

# 4. Check setup-go-paths usage in ci.yaml & GOMODCACHE in Linux Go jobs!
print("\n=== 4. ci.yaml lines 605-645 (setup-go-paths) & scripts/version.sh ===")
cil = pathlib.Path('.github/workflows/ci.yaml').read_text().splitlines()
for i in range(605, 645):
    print(f"  {i+1:4d}: {cil[i][:150]}")
print("\n--- scripts/version.sh ---")
print(pathlib.Path('scripts/version.sh').read_text()[:1200])
