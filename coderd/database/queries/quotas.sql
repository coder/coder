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

-- name: SetQuotaCommitTimeouts :one
-- Sets transaction-local lock and idle timeouts for a quota commit and
-- returns the previous lock_timeout. lock_timeout_ms <= 0 leaves lock_timeout
-- unchanged, and a stricter non-zero idle timeout is kept. The CTE reads the
-- settings before set_config changes them.
WITH current_settings AS MATERIALIZED (
	SELECT
		current_setting('lock_timeout') AS lock_timeout,
		current_setting('idle_in_transaction_session_timeout') AS idle_timeout,
		(extract(epoch FROM current_setting('idle_in_transaction_session_timeout')::interval) * 1000)::bigint AS idle_timeout_ms
)
SELECT
	current_settings.lock_timeout::text AS previous_lock_timeout,
	set_config(
		'lock_timeout',
		CASE
			WHEN sqlc.arg(lock_timeout_ms)::bigint > 0 THEN format('%sms', sqlc.arg(lock_timeout_ms)::bigint)
			ELSE current_settings.lock_timeout
		END,
		true
	)::text AS lock_timeout,
	set_config(
		'idle_in_transaction_session_timeout',
		CASE
			WHEN current_settings.idle_timeout_ms > 0 AND current_settings.idle_timeout_ms <= sqlc.arg(idle_timeout_ms)::bigint THEN current_settings.idle_timeout
			ELSE format('%sms', sqlc.arg(idle_timeout_ms)::bigint)
		END,
		true
	)::text AS idle_in_transaction_session_timeout
FROM
	current_settings;

-- name: LockWorkspaceQuotaFence :exec
-- Locks and bumps the quota fence row of an owner and organization, creating
-- it on first use. RETURNING runs once the row is locked and restores
-- lock_timeout to restore_lock_timeout.
INSERT INTO workspace_quota_fences (owner_id, organization_id)
VALUES (@owner_id, @organization_id)
ON CONFLICT (owner_id, organization_id)
DO UPDATE SET version = workspace_quota_fences.version + 1
RETURNING
	set_config('lock_timeout', sqlc.arg(restore_lock_timeout)::text, true);

-- name: ChargeWorkspaceBuildQuota :one
-- Admits a build's daily cost against its owner's quota and records it, in
-- one statement. The caller must hold the owner's quota locks. A build is
-- admitted if it fits the allowance or costs less than the workspace's
-- previous build. consumed and allowance match GetQuotaConsumedForUser and
-- GetQuotaAllowanceForUser.
WITH consumed AS (
	SELECT
		coalesce(SUM(latest_build.daily_cost), 0)::BIGINT AS credits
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
		NOT workspaces.deleted AND
		workspaces.owner_id = @owner_id AND
		workspaces.organization_id = @organization_id
), allowance AS (
	SELECT
		coalesce(SUM(groups.quota_allowance), 0)::BIGINT AS credits
	FROM
		(
			SELECT * FROM group_members_expanded
			WHERE
				@owner_id = user_id AND
				@organization_id = group_members_expanded.organization_id
		) AS members
	INNER JOIN groups ON
		members.group_id = groups.id
), previous AS (
	SELECT
		workspace_builds.daily_cost
	FROM
		workspace_builds
	WHERE
		workspace_builds.workspace_id = @workspace_id AND
		workspace_builds.build_number = sqlc.arg(build_number)::integer - 1
), decision AS (
	SELECT
		consumed.credits AS consumed,
		allowance.credits AS allowance,
		(
			consumed.credits + sqlc.arg(daily_cost)::integer <= allowance.credits
			-- A missing previous build counts as an increase.
			OR coalesce(sqlc.arg(daily_cost)::integer < (SELECT previous.daily_cost FROM previous), false)
		) AS admitted
	FROM
		consumed, allowance
), charged AS (
	UPDATE
		workspace_builds
	SET
		daily_cost = sqlc.arg(daily_cost)::integer
	FROM
		decision
	WHERE
		workspace_builds.id = @build_id AND
		decision.admitted
	RETURNING
		workspace_builds.id
)
SELECT
	decision.consumed::BIGINT AS consumed,
	decision.allowance::BIGINT AS allowance,
	decision.admitted::BOOLEAN AS admitted
FROM
	decision;
