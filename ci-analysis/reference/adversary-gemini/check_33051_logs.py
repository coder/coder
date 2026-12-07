import json, pathlib, subprocess, re, statistics
from datetime import datetime
from collections import defaultdict

DATA = pathlib.Path('/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data')
def ts(s): return datetime.fromisoformat(s.replace('Z', '+00:00')) if s else None
ANSI = re.compile(r'\x1b\[[0-9;]*[a-zA-Z]')

runs = {r['id']: r for r in (json.loads(l) for l in (DATA/'runs.jsonl').read_text().splitlines() if l.strip())}
jobs_by_run = defaultdict(list)
with open(DATA/'alljobs.jsonl') as f:
    for l in f:
        if l.strip():
            j = json.loads(l)
            jobs_by_run[j['run']].append(j)

def inspect_runs(start_ts, end_ts, label):
    target_runs = []
    for rid, r in sorted(runs.items(), key=lambda x: x[1]['created_at']):
        if start_ts <= r['created_at'] < end_ts:
            for j in jobs_by_run.get(rid, []):
                if j['name'] == 'test-go-race-pg' and j['conclusion'] in ('success', 'failure'):
                    jf = json.loads((DATA / 'jobs' / f'{rid}.json').read_text())
                    jid = next(jj['id'] for jj in jf['jobs'] if jj['name'] == 'test-go-race-pg')
                    st_s = None
                    for st in j.get('steps', []):
                        if st['name'] == 'Run Tests' and st.get('started_at') and st.get('completed_at'):
                            st_s = int((ts(st['completed_at'])-ts(st['started_at'])).total_seconds())
                    target_runs.append((rid, jid, r['created_at'], r['event'], r['head_branch'], st_s))
    print(f"\n=== {label} (n={len(target_runs)}) ===")
    rows = []
    for rid, jid, cat, ev, br, st_s in target_runs:
        proc = subprocess.run(
            ['gh', 'api', '--allow-escape-sequences', f'repos/coder/coder/actions/jobs/{jid}/logs'],
            capture_output=True, text=True
        )
        if proc.returncode != 0:
            print(f"  {rid} ({jid}) ERROR: {proc.stderr[:120]}")
            continue
        log = ANSI.sub('', proc.stdout)
        m_p_env = re.search(r'TEST_NUM_PARALLEL_PACKAGES:\s*(\d+)', log)
        m_t_env = re.search(r'TEST_NUM_PARALLEL_TESTS:\s*(\d+)', log)
        p_cfg = f"{m_p_env.group(1)}x{m_t_env.group(1)}" if (m_p_env and m_t_env) else "??"
        m_pkg = re.search(r'TEST_PACKAGES:\s*(.+)', log)
        pkgs = m_pkg.group(1).strip() if m_pkg else "?"
        # find coderd, enterprise/coderd, cli lines
        m_coderd = re.search(r'\s(?:✓|✖|∅)\s+coderd\s+\(([^)]+)\)', log)
        coderd_t = m_coderd.group(1) if m_coderd else "cached/none"
        m_ent = re.search(r'\s(?:✓|✖|∅)\s+enterprise/coderd\s+\(([^)]+)\)', log)
        ent_t = m_ent.group(1) if m_ent else "-"
        m_cli = re.search(r'\s(?:✓|✖|∅)\s+cli\s+\(([^)]+)\)', log)
        cli_t = m_cli.group(1) if m_cli else "-"
        n_cached = len(re.findall(r'\(cached\)', log))
        m_done = re.search(r'DONE (\d+) tests.*?in ([\d.]+s)', log)
        done_str = f"{m_done.group(1)}t/{m_done.group(2)}" if m_done else "-"
        rows.append((p_cfg, st_s, coderd_t, rid, ev))
        print(f"  {cat} run={rid} ev={ev[:4]} step={st_s:4d}s cfg={p_cfg:4s} coderd={coderd_t:11s} ent={ent_t:9s} cli={cli_t:8s} c={n_cached:3d} {done_str:14s} br={br[:24]}")
    by_cfg = defaultdict(list)
    for p_cfg, st_s, coderd_t, rid, ev in rows:
        by_cfg[p_cfg].append(st_s)
    for k, vs in sorted(by_cfg.items()):
        print(f"  SUMMARY cfg={k}: n={len(vs)} step_med={statistics.median(vs):.1f}s vals={sorted(vs)}")

inspect_runs('2026-12-07T16:15:00Z', '2026-12-08T00:00:00Z', 'POST-#33051 (>=16:15Z)')
inspect_runs('2026-12-07T14:35:00Z', '2026-12-07T16:15:00Z', 'BETWEEN #33021 and #33051')
