#!/bin/bash
# Merge-gate hole: what the PR sees vs what the commit's check-runs API holds.
cd /tmp
for sha in 7c89ef4f150152fa861391217c19b40b572fc5df 1b756b5053ac5360cc99d1da3bca8bfe3aa79b21; do
  echo "== commit $sha"
  echo "-- ci.yaml runs on this SHA (event, created_at):"
  gh api "repos/coder/coder/actions/runs?head_sha=$sha&per_page=20" --jq '.workflow_runs[]|select(.name=="ci")|"   \(.id) \(.event) created=\(.created_at) \(.conclusion)"'
  echo "-- check-runs API, name=required:"
  gh api "repos/coder/coder/commits/$sha/check-runs?check_name=required" --jq '.check_runs[]|"   run=\(.html_url|split("/")[7]) \(.status)/\(.conclusion) completed=\(.completed_at)"'
  echo "-- commit statusCheckRollup (what the PR page shows): ci-workflow contexts by run event"
  gh api graphql -f query="query{repository(owner:\"coder\",name:\"coder\"){object(oid:\"$sha\"){... on Commit{statusCheckRollup{contexts(first:80){nodes{... on CheckRun{name conclusion checkSuite{workflowRun{event databaseId workflow{name}}}}}}}}}}}" \
    --jq '[.data.repository.object.statusCheckRollup.contexts.nodes[]|select(.checkSuite.workflowRun.workflow.name=="ci")|"\(.checkSuite.workflowRun.event)/\(.checkSuite.workflowRun.databaseId)"]|group_by(.)|map("   \(.[0]) contexts=\(length)")|.[]'
  echo "   rollup has a context named required: $(gh api graphql -f query="query{repository(owner:\"coder\",name:\"coder\"){object(oid:\"$sha\"){... on Commit{statusCheckRollup{contexts(first:80){nodes{... on CheckRun{name conclusion checkSuite{workflowRun{event}}}}}}}}}}" --jq '[.data.repository.object.statusCheckRollup.contexts.nodes[]|select(.name=="required")|"\(.conclusion) from \(.checkSuite.workflowRun.event)"]|tostring')"
done
