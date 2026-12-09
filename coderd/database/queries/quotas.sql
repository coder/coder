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
-- Sum the daily cost of the latest build of each of the user's workspaces in
-- the organization. The LATERAL subquery reads one row per workspace through
-- the unique (workspace_id, build_number) index instead of every build in the
-- user's history. CommitQuota runs this query under SERIALIZABLE isolation,
-- so reading only those rows keeps the SSI predicate locks narrow. A wider
-- read (for example a sequential scan of workspace_builds) is promoted to a
-- relation lock, and then unrelated users' quota commits conflict.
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

-- name: GetQuotaConsumedForUserForShare :one
-- Returns the same sum as GetQuotaConsumedForUser, for SERIALIZABLE quota
-- commits, and also locks the latest build of each workspace FOR SHARE. Serializable isolation does not
-- detect conflicts with READ COMMITTED transactions, so a commit whose
-- snapshot predates a READ COMMITTED commit's cost update would otherwise read
-- the stale cost. Locking a row that was updated after the snapshot fails with
-- a serialization error instead, and the commit is retried.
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
	FOR SHARE
) AS latest_build
WHERE
	NOT workspaces.deleted AND
	workspaces.owner_id = @owner_id AND
	workspaces.organization_id = @organization_id
;
