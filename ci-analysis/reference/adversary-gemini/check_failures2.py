import json, pathlib, subprocess, re, time
from collections import Counter
from concurrent.futures import ThreadPoolExecutor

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

# 1. Exact failure lines for the 8 main Storybook failures + 7 main Go failures
main_fail_runs = sorted([rid for rid, r in runs.items() if r['event']=='push' and r['head_branch']=='main' and r['conclusion']=='failure'], key=lambda x: runs[x]['created_at'])
print("=== 1. EXACT ROOT CAUSES OF ALL 12 MAIN FAILURES ===")
for rid in main_fail_runs:
    jf = json.loads((DATA/'jobs'/f'{rid}.json').read_text())
    print(f"\nRun {rid} ({runs[rid]['created_at']}):")
    for j in jf.get('jobs', []):
        if j['conclusion'] != 'failure' or j['name'] == 'required': continue
        log = fetch_log(j['id'])
        if j['name'] == 'Storybook':
            # search for HTTP 500 or error lines before PATCH
            err_lines = [l.strip() for l in log.splitlines() if re.search(r'(500|502|503|504|error|failed to|timed out|ECONN|status [45]\d\d)', l, re.I) and 'components-statusindicator--failed' not in l and 'status=failed' not in l and 'finished with status failed' not in l and 'ELIFECYCLE' not in l]
            print(f"  Storybook ({j['id']}): err_lines={len(err_lines)}")
            for e in err_lines[:5]:
                print(f"    {e[:160]}")
        else:
            # gotestsum === Failed section
            m = re.search(r'=== Failed\n(.*?)\nDONE ', log, re.S)
            if m:
                flines = [l.strip() for l in m.group(1).splitlines() if '=== FAIL:' in l or '--- FAIL:' in l or 'FAIL' in l]
                print(f"  {j['name']} ({j['id']}): {[l[:120] for l in flines[:8]]}")
            else:
                flines = [l.strip() for l in log.splitlines() if '=== FAIL:' in l or '--- FAIL:' in l or 'FAIL\t' in l]
                print(f"  {j['name']} ({j['id']}) [no ===Failed]: {[l[:120] for l in flines[:8]]}")

# 2. Check ALL PR Storybook failures
print("\n=== 2. ALL PR STORYBOOK FAILURES ===")
pr_sb = []
for p in sorted((DATA/'jobs').glob('*.json')):
    rid = int(p.stem)
    if rid not in runs or runs[rid]['event'] != 'pull_request': continue
    jf = json.loads(p.read_text())
    for j in jf.get('jobs', []):
        if j['name'] == 'Storybook' and j['conclusion'] == 'failure':
            pr_sb.append((rid, j['id'], runs[rid]['created_at'], runs[rid]['head_branch']))
print(f"Total PR Storybook failures: {len(pr_sb)}")
for rid, jid, cat, br in pr_sb:
    log = fetch_log(jid)
    err_lines = [l.strip() for l in log.splitlines() if re.search(r'(nerd-font|timed out|500|502|503|failed to|error:|Error:)', l, re.I) and 'components-statusindicator--failed' not in l and 'status=failed' not in l]
    nerd = any('nerd-font' in l.lower() for l in err_lines)
    h500 = any('500' in l for l in err_lines)
    print(f"  run={rid} {cat} nerd={nerd} 500={h500} br={br[:25]}")
    for e in err_lines[:3]:
        print(f"    {e[:160]}")
