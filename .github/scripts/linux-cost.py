import glob
import hashlib
import json
import os
import pathlib
import resource
import subprocess
import sys
import tempfile
import time


def report(graph, sizes):
    rows = []
    for action in json.loads(graph.read_text()):
        if action['Mode'] != 'link':
            continue
        package = hashlib.sha256(action['Package'].encode()).hexdigest()[:12]
        cpu = (action.get('CmdUser', 0) + action.get('CmdSys', 0)) // 1000000
        size = sizes.get(action.get('Target'), 0) // 1024
        rows.append(f"{package}:{action.get('ActionID', '-') or '-'}:{cpu}:{size}")
    for start in range(0, len(rows), 60):
        print('::notice::links ' + ' '.join(rows[start:start + 60]))


if __name__ == '__main__':
    with tempfile.TemporaryDirectory(dir=os.environ['RUNNER_TEMP']) as tmp:
        graph = pathlib.Path(tmp) / 'graph.json'
        sizes = {}
        started = time.monotonic()
        proc = subprocess.Popen(['make', sys.argv[1]], env=dict(os.environ, COST_GRAPH=str(graph), GOTMPDIR=tmp))
        while proc.poll() is None:
            try:
                for path in glob.iglob(tmp + '/go-build*/b*/*.test'):
                    sizes[path] = max(sizes.get(path, 0), os.stat(path).st_size)
            except OSError:
                # Go removes build directories while we sample them.
                pass
            time.sleep(0.4)
        used = resource.getrusage(resource.RUSAGE_CHILDREN)
        print(f'::notice::make wall={time.monotonic()-started:.2f} cpu={used.ru_utime+used.ru_stime:.1f}')
        if graph.exists():
            report(graph, sizes)
        sys.exit(proc.returncode)
