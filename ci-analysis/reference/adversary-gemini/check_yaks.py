import json, pathlib, subprocess, re

DATA = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data')
ANSI = re.compile(r'\x1b\[[0-9;]*[a-zA-Z]')
runs = {r['id']: r for r in (json.loads(l) for l in (DATA/'runs.jsonl').read_text().splitlines() if l.strip())}

def fetch_log(jid):
    p = subprocess.run(['gh','api','--allow-escape-sequences',f'repos/coder/coder/actions/jobs/{jid}/logs'], capture_output=True, text=True)
    return ANSI.sub('', p.stdout) if p.returncode == 0 else ""

# Pick a recent green PR run and a recent green main run that ran all of these jobs!
pr_rid = 47873905930  # Dec 7 17:02Z PR
main_rid = 47873371823 # Dec 7 17:00Z main
# Also find a recent PR run that ran offlinedocs and check-build
off_rid = None
for rid, r in sorted(runs.items(), key=lambda x: x[1]['created_at'], reverse=True):
    p = DATA/'jobs'/f'{rid}.json'
    if not p.exists() or r['event'] != 'pull_request' or r['conclusion'] != 'success': continue
    jf = json.loads(p.read_text())
    names = {j['name'] for j in jf['jobs'] if j['conclusion']=='success'}
    if {'test-e2e', 'offlinedocs', 'check-build', 'lint'}.issubset(names):
        off_rid = rid
        break

print(f"Selected PR run with all 4 jobs: {off_rid} ({runs[off_rid]['created_at']} {runs[off_rid]['head_branch']})")
jf = json.loads((DATA/'jobs'/f'{off_rid}.json').read_text())

# 1. test-e2e log: check if typesGenerated.ts / vite runs twice!
j_e2e = next(j for j in jf['jobs'] if j['name']=='test-e2e')
log_e2e = fetch_log(j_e2e['id'])
print("\n=== 1. test-e2e: typesGenerated / vite / make coder / playwright ===")
for line in log_e2e.splitlines():
    if any(k in line for k in ('typesGenerated', 'vite build', 'built in', 'make site/e2e/bin/coder', 'Running ', 'workers', 'pnpm build', 'apitypings', 'gen/mark-fresh', 'passed (')):
        print(" ", line[:160])

# 2. offlinedocs log: check if make gen runs and how long!
j_off = next(j for j in jf['jobs'] if j['name']=='offlinedocs')
log_off = fetch_log(j_off['id'])
print("\n=== 2. offlinedocs: Build step ===")
in_build = False
lines_off = log_off.splitlines()
for idx, line in enumerate(lines_off):
    if 'make build/coder_docs_' in line or 'docs-version.mjs' in line or 'pnpm export' in line or 'apitypings' in line or 'swagger' in line or 'rbac' in line or 'cli/index.md' in line or 'tar -czf' in line or 'audit-logs.md' in line or 'configuration-reference.md' in line or 'prometheus.md' in line:
        print(" ", line[:160])

# 3. check-build log: check apt-get install zstd!
j_cb = next(j for j in jf['jobs'] if j['name']=='check-build')
log_cb = fetch_log(j_cb['id'])
print("\n=== 3. check-build: apt-get install zstd ===")
for line in log_cb.splitlines():
    if any(k in line for k in ('apt-get', 'zstd', 'newly installed', 'Install apt')):
        print(" ", line[:160])

# 4. lint log (PR AND main): check golangci-lint cache size & lint/go/new-code!
j_lint_pr = next(j for j in jf['jobs'] if j['name']=='lint')
log_lint_pr = fetch_log(j_lint_pr['id'])
print("\n=== 4a. lint (PR): cache & golangci-lint ===")
for line in log_lint_pr.splitlines():
    if any(k in line for k in ('Cache Size', 'cache restored', 'cache-hit', 'LINT_CACHE', 'golangci-lint', 'new-code', 'Cache not found', 'Saved cache')):
        print(" ", line[:160])

jf_main = json.loads((DATA/'jobs'/f'{main_rid}.json').read_text())
j_lint_m = next(j for j in jf_main['jobs'] if j['name']=='lint')
log_lint_m = fetch_log(j_lint_m['id'])
print(f"\n=== 4b. lint (main {main_rid}): cache & golangci-lint ===")
for line in log_lint_m.splitlines():
    if any(k in line for k in ('Cache Size', 'cache restored', 'cache-hit', 'LINT_CACHE', 'golangci-lint', 'new-code', 'Cache not found', 'Saved cache')):
        print(" ", line[:160])
