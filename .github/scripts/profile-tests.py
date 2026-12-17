import os
import pathlib
import subprocess
import sys

root = pathlib.Path(os.environ['RUNNER_TEMP']) / 'profiles'
if len(sys.argv) > 1:
    pkg = os.path.relpath(os.getcwd(), os.environ['GITHUB_WORKSPACE'])
    args = sys.argv[1:]
    if pkg in ('cli', 'coderd', 'enterprise/coderd'):
        path = root / pkg.replace('/', '-')
        path.mkdir(parents=True, exist_ok=True)
        args += [f'-test.cpuprofile={path}/cpu', f'-test.blockprofile={path}/block',
                 '-test.blockprofilerate=1000000']
    os.execv(args[0], args)


def report(path, options, label):
    result = subprocess.run(['go', 'tool', 'pprof', '-top', '-nodecount=12', '-nodefraction=0', *options, str(path)], capture_output=True, text=True, check=True)
    rows = []
    for line in result.stdout.splitlines():
        parts = line.split()
        if len(parts) >= 6 and parts[1].endswith('%'):
            rows.append(parts[3 if '-cum' in options else 0] + '=' + parts[5].removeprefix('github.com/coder/coder/v2/'))
    print(f'::notice::{path.parent.name} {label} ' + ' '.join(rows))


for path in root.iterdir():
    report(path / 'cpu', [], 'cpu')
    for label, pattern in [('auth', 'rbac/|rbac\\.|open-policy-agent/opa/v1/'), ('init', 'coderdtest\\.|coderd\\.New$|dbtestutil|agentssh|agentrsa|coderd/database/dbauthz\\.New|coderdenttest'), ('cost', 'math/big|crypto/rsa|runtime.gc|tlru|bcrypt|encoding/json|slog|database/sql|prometheus|regexp')]:
        report(path / 'cpu', ['-cum', '-show=' + pattern], label)
    report(path / 'block', ['-cum', '-show=coderdtest\\.|dbtestutil|coderdenttest|rbactest'], 'setup-block')
