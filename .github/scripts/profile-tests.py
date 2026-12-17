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
                 '-test.blockprofilerate=1000000', f'-test.trace={path}/trace']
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
    focus = ['-cum', '-show=github.com/coder/coder/v2/', '-ignore=testing.tRunner.func']
    report(path / 'cpu', [], 'cpu')
    report(path / 'cpu', focus, 'app')
    report(path / 'block', focus, 'block')
    for mode in ('sched', 'net'):
        with (path / mode).open('wb') as out:
            subprocess.run(['go', 'tool', 'trace', '-pprof=' + mode, str(path / 'trace')], stdout=out, check=True)
        report(path / mode, focus, mode)
