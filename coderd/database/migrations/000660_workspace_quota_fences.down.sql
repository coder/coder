-- Drain coderd replicas of the version that added this migration before
-- running it. Those replicas commit workspace quota at READ COMMITTED and
-- rely on the triggers below to fence older replicas. Once the table is gone
-- their quota commits fail instead of committing unfenced.
DROP TRIGGER IF EXISTS trigger_bump_workspace_quota_fence_on_owner_change ON workspaces;
DROP FUNCTION IF EXISTS bump_workspace_quota_fence_on_owner_change();
DROP TRIGGER IF EXISTS trigger_bump_workspace_quota_fence_on_build_cost ON workspace_builds;
DROP FUNCTION IF EXISTS bump_workspace_quota_fence_on_build_cost();
DROP TABLE IF EXISTS workspace_quota_fences;
