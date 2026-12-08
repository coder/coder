-- name: GetFoundationDependentWorkspaceCountsByTemplate :many
-- Returns every template that is attached to the foundation or has workspaces
-- that depend on it. dependent_workspaces counts all of those workspaces. A
-- workspace is running or stopped when its latest build is a start or a stop
-- that succeeded. An active build is a latest build that is pending, running
-- or canceling and pins one of the foundation's builds. A workspace whose
-- latest build is anything else is in dependent_workspaces only.
WITH dependents AS (
	SELECT
		template_id,
		COUNT(*) AS dependent_workspaces,
		COUNT(*) FILTER (
			WHERE latest_build_transition = 'start' :: workspace_transition
				AND latest_build_job_status = 'succeeded' :: provisioner_job_status
		) AS running_workspaces,
		COUNT(*) FILTER (
			WHERE latest_build_transition = 'stop' :: workspace_transition
				AND latest_build_job_status = 'succeeded' :: provisioner_job_status
		) AS stopped_workspaces,
		COUNT(*) FILTER (
			WHERE latest_build_pinned
				AND latest_build_job_status IN (
					'pending' :: provisioner_job_status,
					'running' :: provisioner_job_status,
					'canceling' :: provisioner_job_status
				)
		) AS active_builds
	FROM
		workspace_foundation_dependencies
	WHERE
		foundation_id = @foundation_id :: uuid
	GROUP BY
		template_id
)
SELECT
	templates.id AS template_id,
	templates.name AS template_name,
	(
		templates.deleted = false
		AND templates.foundation_id IS NOT DISTINCT FROM @foundation_id :: uuid
	) :: boolean AS attached,
	COALESCE(dependents.dependent_workspaces, 0) :: bigint AS dependent_workspaces,
	COALESCE(dependents.running_workspaces, 0) :: bigint AS running_workspaces,
	COALESCE(dependents.stopped_workspaces, 0) :: bigint AS stopped_workspaces,
	COALESCE(dependents.active_builds, 0) :: bigint AS active_builds
FROM
	templates
LEFT JOIN
	dependents
ON
	dependents.template_id = templates.id
WHERE
	dependents.template_id IS NOT NULL
	OR (
		templates.foundation_id = @foundation_id :: uuid
		AND templates.deleted = false
	)
ORDER BY
	templates.name ASC,
	templates.id ASC;

-- name: HasFoundationDependentWorkspaces :one
-- Returns true when a workspace depends on the foundation. That covers a
-- workspace build that is queued or running with the foundation's outputs: it
-- is the latest build of its workspace and pins one of the foundation's
-- builds. A caller that refuses a Destroy or a Delete on the result runs this
-- in a read committed transaction, after it locks the foundation's row. At
-- repeatable read it reads the transaction's snapshot and misses a workspace
-- build that committed after the snapshot was taken.
SELECT EXISTS (
	SELECT
		1
	FROM
		workspace_foundation_dependencies
	WHERE
		foundation_id = @foundation_id :: uuid
) :: boolean AS has_dependent_workspaces;
