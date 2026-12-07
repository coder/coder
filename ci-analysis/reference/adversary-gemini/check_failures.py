import json, pathlib, subprocess, re, time
from collections import Counter, defaultdict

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

# 1. Check the 3 fix PRs
print("=== 1. FIX PRs #33050, #33055, #32607 ===")
for prn in [33050, 33055, 32607]:
    d = json.loads(subprocess.check_output(['gh','api',f'repos/coder/coder/pulls/{prn}'], text=True))
    print(f"  #{prn}: state={d['state']} merged={d['merged_at']} title={d['title']}")

# 2. Check all 12 main failures
main_fail_runs = sorted([rid for rid, r in runs.items() if r['event']=='push' and r['head_branch']=='main' and r['conclusion']=='failure'], key=lambda x: runs[x]['created_at'])
print(f"\n=== 2. ALL {len(main_fail_runs)} MAIN FAILURES ===")
for rid in main_fail_runs:
    jf = json.loads((DATA/'jobs'/f'{rid}.json').read_text())
    r = runs[rid]
    print(f"\nRun {rid} ({r['created_at']}):")
    for j in jf['jobs']:
        if j['conclusion'] == 'failure' and j['name'] != 'required':
            log = fetch_log(j['id'])
            if j['name'] == 'Storybook':
                errs = [l.strip() for l in log.splitlines() if any(k in l for k in ('500', 'status ', 'Error', 'ERROR', 'failed', 'Failed', 'pixel:'))][-6:]
                print(f"  [Storybook jid={j['id']}]")
                for e in errs:
                    print(f"    {e[:160]}")
            else:
                fails = re.findall(r'--- FAIL: (\S+)', log)
                fails2 = re.findall(r'=== Failed\n(.*)', log)
                pkg_fails = re.findall(r'^.*FAIL\s+(github\.com/coder/coder/v2/\S+.*)$', log, re.M)
                timeouts = [l.strip() for l in log.splitlines() if 'panic: test timed out' in l or 'exit status' in l][-3:]
                print(f"  [{j['name']} jid={j['id']}] fails={sorted(set(fails))[:8]} pkgs={[p[:60] for p in pkg_fails[:4]]} timeouts={[t[:80] for t in timeouts]}")

# 3. Check ALL PR Storybook failures in alljobs.jsonl
print("\n=== 3. ALL PR STORYBOOK FAILURES IN alljobs ===")
pr_sb_fails = []
for p in sorted((DATA/'jobs').glob('*.json')):
    rid = int(p.stem)
    if rid not in runs or runs[rid]['event'] != 'pull_request': continue
    jf = json.loads(p.read_text())
    for j in jf['jobs']:
        if j['name'] == 'Storybook' and j['conclusion'] == 'failure':
            pr_sb_fails.append((rid, j['id'], runs[rid]['created_at'], runs[rid]['head_branch']))
print(f"Total PR Storybook failures in jobs/: {len(pr_sb_fails)}")
for rid, jid, cat, br in pr_sb_fails:
    log = fetch_log(jid)
    hits = [l.strip() for l in log.splitlines() if any(k in l.lower() for k in ('nerd-font', 'timeout', '500', 'fail', 'error', 'pixel:'))]
    # compact summary
    nerd = any('nerd-font' in l.lower() for l in hits)
    h500 = any('500' in l for l in hits)
    key_lines = [l for l in hits if any(k in l.lower() for k in ('nerd-font', 'timed out', '500', 'pixel:', 'snapshot'))][-3:]
    print(f"  run={rid} {cat} nerd={nerd} 500={h500} br={br[:25]} | {[k[:100] for k in key_lines]}")
