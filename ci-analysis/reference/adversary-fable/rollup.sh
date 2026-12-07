#!/bin/bash
# usage: rollup.sh <sha> ; prints every check named "required" on the commit (REST) and what the commit's statusCheckRollup shows (GraphQL)
sha=$1
echo "REST commits/$sha/check-runs?check_name=required:"
gh api "repos/coder/coder/commits/$sha/check-runs?check_name=required&filter=all" --jq '.check_runs[]|"  id=\(.id) \(.status) \(.conclusion) started=\(.started_at) suite=\(.check_suite.id)"'
echo "GraphQL commit.statusCheckRollup contexts named required (and total):"
gh api graphql -f query='query($o:GitObjectID!){repository(owner:"coder",name:"coder"){object(oid:$o){... on Commit{statusCheckRollup{state contexts(first:100){totalCount nodes{__typename ... on CheckRun{databaseId name status conclusion checkSuite{databaseId workflowRun{event}}}}}}}}}}' -f o=$(gh api repos/coder/coder/commits/$sha --jq .sha) | python3 -c "
import json,sys
c=json.load(sys.stdin)['data']['repository']['object']['statusCheckRollup']
print('  rollup state',c['state'],'total contexts',c['contexts']['totalCount'])
import collections
ev=collections.Counter((n['checkSuite']['workflowRun'] or {}).get('event') for n in c['contexts']['nodes'])
print('  contexts by workflow event:',dict(ev))
for n in c['contexts']['nodes']:
    if n.get('name')=='required': print('  required id=%s %s %s suite=%s event=%s'%(n['databaseId'],n['status'],n['conclusion'],n['checkSuite']['databaseId'],(n['checkSuite']['workflowRun'] or {}).get('event')))
"
