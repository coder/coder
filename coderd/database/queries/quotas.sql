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
-- Sums the daily cost of the latest build of each of the user's workspaces in
-- the organization. The lateral subquery walks
-- workspace_builds_workspace_id_build_number_key backwards and stops at the
-- first row, so a SERIALIZABLE caller (CommitQuota) only takes SIRead locks on
-- the latest build of each workspace instead of on every build in the user's
-- history, which would otherwise escalate to a lock on the whole
-- workspace_builds relation and conflict with unrelated users' quota commits.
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

-- name: CountInFlightQuotaBuildsForUser :one
-- Counts the user's workspaces in the organization whose latest build is a
-- start or stop that has not been charged by CommitQuota yet and whose job is
-- still pending or running. CommitQuota stores the build's daily cost when it
-- charges a build, so a build with a non-zero daily cost has already passed
-- it. Builds that cost nothing never call CommitQuota and are counted until
-- their job finishes.
SELECT
	COUNT(*)::BIGINT
FROM
	workspaces
CROSS JOIN LATERAL (
	SELECT
		workspace_builds.transition,
		workspace_builds.daily_cost,
		workspace_builds.job_id
	FROM
		workspace_builds
	WHERE
		workspace_builds.workspace_id = workspaces.id
	ORDER BY
		workspace_builds.build_number DESC
	LIMIT 1
) AS latest_build
INNER JOIN
	provisioner_jobs ON provisioner_jobs.id = latest_build.job_id
WHERE
	NOT workspaces.deleted AND
	workspaces.owner_id = @owner_id AND
	workspaces.organization_id = @organization_id AND
	latest_build.transition IN ('start'::workspace_transition, 'stop'::workspace_transition) AND
	latest_build.daily_cost = 0 AND
	provisioner_jobs.job_status IN ('pending'::provisioner_job_status, 'running'::provisioner_job_status)
;
