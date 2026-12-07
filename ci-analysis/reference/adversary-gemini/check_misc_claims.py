import json, pathlib, subprocess, re
from collections import Counter

DATA = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data')
def gh_json(path):
    return json.loads(subprocess.check_output(['gh', 'api', path], text=True))

# 1. Dead and red workflows: test-go-pg-self-hosted.yaml (98% cancelled), docs-pr-preview (0/18), docs-publish (0/5)
print("=== 1. DEAD AND RED WORKFLOWS ===")
for wf in ['test-go-pg-self-hosted.yaml', 'docs-pr-preview.yaml', 'docs-publish.yaml']:
    try:
        d = gh_json(f'repos/coder/coder/actions/workflows/{wf}/runs?per_page=100')
        wrs = d['workflow_runs']
        c = Counter(w['conclusion'] for w in wrs)
        # also filter to Dec 4..7 window
        w_win = [w for w in wrs if '2026-12-04T08:40:00Z' <= w['created_at'] <= '2026-12-07T18:00:00Z']
        c_win = Counter(w['conclusion'] for w in w_win)
        print(f"  {wf:32s}: last {len(wrs)}={dict(c)} | Dec4-7 ({len(w_win)})={dict(c_win)}")
    except Exception as e:
        print(f"  {wf}: ERROR {e}")

# List workflows matching docs-*
wfs = gh_json('repos/coder/coder/actions/workflows?per_page=100')['workflows']
for w in wfs:
    if 'doc' in w['path'].lower() or 'self-hosted' in w['path'].lower():
        print(f"  workflow: {w['name']} -> {w['path']} state={w['state']}")

# 2. Check required job created_at vs run created_at in 47868816825 (SHA 7c89ef4)
print("\n=== 2. required job timestamps in 47868816825 (SHA 7c89ef4) ===")
jf = json.loads((DATA/'jobs/47868816825.json').read_text())
for j in jf['jobs']:
    if j['name'] in ('changes', 'required', 'test-go-race-pg'):
        print(f"  {j['name']:20s}: created={j['created_at']} started={j['started_at']} completed={j['completed_at']} conc={j['conclusion']}")

# 3. Check PR Storybook failures for nerd-font-glyph-chart specifically!
print("\n=== 3. PR STORYBOOK FAILURES: nerd-font-glyph-chart ===")
runs = {r['id']: r for r in (json.loads(l) for l in (DATA/'runs.jsonl').read_text().splitlines() if l.strip())}
ANSI = re.compile(r'\x1b\[[0-9;]*[a-zA-Z]')
for p in sorted((DATA/'jobs').glob('*.json')):
    rid = int(p.stem)
    if rid not in runs or runs[rid]['event'] != 'pull_request': continue
    jfd = json.loads(p.read_text())
    for j in jfd.get('jobs', []):
        if j['name'] == 'Storybook' and j['conclusion'] == 'failure':
            log = ANSI.sub('', subprocess.check_output(['gh','api','--allow-escape-sequences',f'repos/coder/coder/actions/jobs/{j["id"]}/logs'], text=True))
            fails = [l.strip() for l in log.splitlines() if '❌' in l]
            print(f"  PR run={rid} ({runs[rid]['created_at']}) br={runs[rid]['head_branch'][:25]}: {len(fails)} ❌ lines")
            for fl in fails[:3]:
                print(f"    {fl[-150:]}")

# 4. Check Playwright browser install duration in test-e2e and Storybook logs!
print("\n=== 4. PLAYWRIGHT INSTALL TIMING IN test-e2e ===")
jf2 = json.loads((DATA/'jobs/47866493139.json').read_text())
for j in jf2['jobs']:
    if j['name'] in ('test-e2e', 'Storybook'):
        for st in j.get('steps', []):
            if 'playwright' in st['name'].lower() or 'chromium' in st['name'].lower():
                print(f"  {j['name']} :: {st['name']} :: {st['started_at']} -> {st['completed_at']}")

# 5. Check Pixel shots.js in site/node_modules if present, or package.json
print("\n=== 5. Check @coder/pixel-storybook version & shots.js ===")
pkg = json.loads(pathlib.Path('site/package.json').read_text())
print("  pixel-storybook dep:", pkg.get('devDependencies', {}).get('@coder/pixel-storybook'), pkg.get('dependencies', {}).get('@coder/pixel-storybook'))
shots = list(pathlib.Path('site').glob('**/pixel-storybook/**/shots.js'))
print("  shots.js local:", shots)
