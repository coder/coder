-- name: GetQuotaAllowanceForUser :one
SELECT
	coalesce(SUM(groups.quota_allowance), 0)::BIGINT
FROM
	(
		-- Select all groups this user is a member of. This will also include
		-- the "Everyone" group for organizations the user is a member of.
		SELECT * FROM group_members_expanded
		         WHERE
		             @user_id = user_id AND
		             @organization_id = group_members_expanded.organization_id
	) AS members
INNER JOIN groups ON
	members.group_id = groups.id
;

-- name: GetQuotaConsumedForUser :one
-- Sum the daily cost of the latest build of each of the user's non-deleted
-- workspaces in the organization. The LATERAL subquery reads one row per
-- workspace through the unique (workspace_id, build_number) index instead of
-- every build in the user's history. CommitQuota runs this query under
-- SERIALIZABLE isolation, where a sequential scan of workspace_builds takes a
-- relation-level SIRead lock that makes every concurrent quota commit
-- conflict. The index reads can still be promoted: to a page lock when more
-- than max_pred_locks_per_page rows on one page are locked, and to locks on
-- the whole table and the whole index for owners with about 32 or more
-- workspaces, such as the prebuilds system user. In those cases commits for
-- unrelated owners can still conflict.
SELECT
	coalesce(SUM(latest_build.daily_cost), 0)::BIGINT
FROM
	workspaces
CROSS JOIN LATERAL (
	SELECT
		workspace_builds.daily_cost
	FROM
		workspace_builds
	WHERE
		workspace_builds.workspace_id = workspaces.id
	ORDER BY
		workspace_builds.build_number DESC
	LIMIT 1
) AS latest_build
WHERE
	-- Quotas are calculated per user per organization.
	NOT workspaces.deleted AND
	workspaces.owner_id = @owner_id AND
	workspaces.organization_id = @organization_id
;
