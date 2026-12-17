import collections
import json
import re
import sys

rows = collections.defaultdict(dict)
for line in sys.stdin:
    event = json.loads(line)
    if event['Action'] == 'pass':
        package = event['Package'].removeprefix('github.com/coder/coder/v2/')
        rows[package][event.get('Test') or ''] = event.get('Elapsed') or 0


def show(label, data, limit):
    parts = []
    for seconds, name in sorted(data, reverse=True)[:limit]:
        parts.append(f'{seconds:.2f}=' + re.sub('[^a-zA-Z0-9._/-]', '_', name)[:125])
    print('::notice::' + label + ' ' + ' '.join(parts))


leaves = []
for pkg, tests in rows.items():
    parents = {name.rpartition('/')[0] for name in tests}
    leaves.extend((t, pkg + '/' + name) for name, t in tests.items() if name and name not in parents)
    if pkg in ('coderd', 'cli', 'enterprise/coderd', 'enterprise/wsproxy', 'coderd/x/chatd'):
        show(pkg, [(t, name) for name, t in tests.items() if name and '/' not in name], 18)
show('packages', [(tests.get('', 0), pkg) for pkg, tests in rows.items()], 22)
show('leaves', leaves, 28)
