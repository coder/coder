import json, pathlib, subprocess, re, time, statistics
from collections import defaultdict

DATA = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data')
ANSI = re.compile(r'\x1b\[[0-9;]*[a-zA-Z]')
runs = {r['id']: r for r in (json.loads(l) for l in (DATA/'runs.jsonl').read_text().splitlines() if l.strip())}

def fetch_log(jid):
    for attempt in range(3):
        p = subprocess.run(['gh','api','--allow-escape-sequences',f'repos/coder/coder/actions/jobs/{jid}/logs'], capture_output=True, text=True)
        if p.returncode == 0:
            return ANSI.sub('', p.stdout)
        time.sleep(1)
    return None

def parse_run(rid):
    jf = json.loads((DATA/'jobs'/f'{rid}.json').read_text())
    j = next((jj for jj in jf['jobs'] if jj['name']=='test-go-race-pg' and jj['conclusion'] in ('success','failure')), None)
    if not j: return None
    log = fetch_log(j['id'])
    if log is None: return ('ERR', '-', '-', '-', '-', 0, 0)
    m_p = re.search(r'TEST_NUM_PARALLEL_PACKAGES:\s*(\d+)', log)
    m_t = re.search(r'TEST_NUM_PARALLEL_TESTS:\s*(\d+)', log)
    cfg = f"{m_p.group(1)}x{m_t.group(1)}" if (m_p and m_t) else "??"
    pkgs = {}
    for m in re.finditer(r'(?:ok|FAIL)\s+github\.com/coder/coder/v2/(\S+)\s+(\S+)', log):
        pkgs[m.group(1)] = m.group(2)
    m_done = re.search(r'DONE (\d+) tests.*?in ([\d.]+s)', log)
    done = m_done.group(2) if m_done else "-"
    ncache = sum(1 for v in pkgs.values() if 'cached' in v)
    return cfg, done, pkgs.get('coderd','-'), pkgs.get('enterprise/coderd','-'), pkgs.get('cli','-'), len(pkgs), ncache

check_ids = [
    47818516054, 47827148146, 47834765263, 47834788023, 47834802962, 47838198053, 47838201863, 47838207662,
    47843629726, 47845152985, 47849689897, 47849690593, 47849966288, 47851177358, 47855207216, 47856414481,
    47859802359, 47859804576, 47859804631,
    47864216337, 47865003163, 47865255455, 47865703105, 47865704540, 47865707325, 47865708949, 47865709863,
    47866784171, 47867869170, 47868735607, 47868816825, 47873371823, 47873905930,
]
for rid in check_ids:
    r = runs[rid]
    res = parse_run(rid)
    if not res: continue
    cfg, done, cd, ent, cli, npkg, ncache = res
    tag = '>#33051' if r['created_at']>='2026-12-07T16:15:36Z' else ('>#33021' if r['created_at']>='2026-12-07T14:34:59Z' else 'pre    ')
    print(f"{tag} {r['created_at'][11:19]} {rid} {r['event'][:4]} {cfg:3s} done={done:9s} coderd={cd:9s} ent={ent:9s} cli={cli:8s} ran={npkg-ncache:3d}/{npkg:3d} {r['head_branch'][:22]}")
