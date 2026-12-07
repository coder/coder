import json, pathlib, subprocess, re, time

DATA = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data')
ANSI = re.compile(r'\x1b\[[0-9;]*[a-zA-Z]')
runs = {r['id']: r for r in (json.loads(l) for l in (DATA/'runs.jsonl').read_text().splitlines() if l.strip())}

def fetch_log(jid):
    for _ in range(3):
        p = subprocess.run(['gh','api','--allow-escape-sequences',f'repos/coder/coder/actions/jobs/{jid}/logs'], capture_output=True, text=True)
        if p.returncode == 0:
            return ANSI.sub('', p.stdout)
        time.sleep(1)
    return ""

def strip_ts(line):
    return re.sub(r'^\S*2026-\d\d-\d\dT\d\d:\d\d:\d\d\.\d+Z\s*', '', line)

print("=== MAIN STORYBOOK FAILURES (exact Pixel/error lines) ===")
for rid, r in sorted(runs.items(), key=lambda x: x[1]['created_at']):
    if not (r['event']=='push' and r['head_branch']=='main' and r['conclusion']=='failure'): continue
    jf = json.loads((DATA/'jobs'/f'{rid}.json').read_text())
    for j in jf.get('jobs', []):
        if j['name']=='Storybook' and j['conclusion']=='failure':
            log = fetch_log(j['id'])
            # Find lines after "pixel-storybook" starts that contain error/fail/500/timeout/status
            lines = [strip_ts(l) for l in log.splitlines()]
            idx = next((i for i, l in enumerate(lines) if 'pixel-storybook:ci' in l), 0)
            sub = lines[idx:]
            errs = [l for l in sub if re.search(r'(failed|error|500|502|503|504|timed out|timeout|report|reject|abort|ECONN|exception)', l, re.I)
                    and 'components-statusindicator--failed' not in l
                    and 'Alert--Error' not in l and '--error' not in l.lower() and 'error-' not in l.lower()
                    and 'Taking screenshot' not in l and 'rendered in' not in l and 'Stabilized' not in l and 'Screenshot of' not in l]
            print(f"  main run={rid} ({r['created_at']}) jid={j['id']} errs={len(errs)}:")
            for e in errs[:8]:
                print(f"    {e[:170]}")

print("\n=== PR STORYBOOK FAILURES (exact Pixel/error lines) ===")
for p in sorted((DATA/'jobs').glob('*.json')):
    rid = int(p.stem)
    if rid not in runs or runs[rid]['event'] != 'pull_request': continue
    jf = json.loads(p.read_text())
    for j in jf.get('jobs', []):
        if j['name']=='Storybook' and j['conclusion']=='failure':
            log = fetch_log(j['id'])
            lines = [strip_ts(l) for l in log.splitlines()]
            idx = next((i for i, l in enumerate(lines) if 'pixel-storybook:ci' in l or 'storybook:build' in l), 0)
            sub = lines[idx:]
            errs = [l for l in sub if re.search(r'(failed|error|500|502|503|504|timed out|timeout|nerd-font|pixel:|ELIFECYCLE|##\[error\])', l, re.I)
                    and 'components-statusindicator--failed' not in l
                    and '--error' not in l.lower() and 'error-' not in l.lower()
                    and 'Taking screenshot' not in l and 'rendered in' not in l and 'Stabilized' not in l and 'Screenshot of' not in l]
            print(f"  PR run={rid} ({runs[rid]['created_at']}) br={runs[rid]['head_branch'][:25]} errs={len(errs)}:")
            for e in errs[:6]:
                print(f"    {e[:170]}")
