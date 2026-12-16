-- name: InsertFoundation :one
-- prevent_destroy_with_workspaces takes the column default. It is changed
-- with UpdateFoundationPreventDestroyWithWorkspacesByID.
INSERT INTO
	foundations (
		id,
		created_at,
		updated_at,
		organization_id,
		"name",
		display_name,
		description,
		icon,
		provisioner,
		provisioner_tags,
		created_by
	)
VALUES
	(
		@id :: uuid,
		@created_at :: timestamptz,
		@updated_at :: timestamptz,
		@organization_id :: uuid,
		@name,
		@display_name,
		@description,
		@icon,
		@provisioner :: provisioner_type,
		@provisioner_tags,
		@created_by :: uuid
	)
RETURNING
	*;

-- name: GetFoundationByID :one
SELECT
	*
FROM
	foundations
WHERE
	id = @id :: uuid;

-- name: GetFoundationByIDForUpdate :one
SELECT
	*
FROM
	foundations
WHERE
	id = @id :: uuid
FOR NO KEY UPDATE;

-- name: GetFoundationByIDForShare :one
SELECT
	*
FROM
	foundations
WHERE
	id = @id :: uuid
FOR SHARE;

-- name: GetFoundationByOrganizationAndName :one
-- A deleted foundation frees its name, so only foundations that are not
-- deleted are matched.
SELECT
	*
FROM
	foundations
WHERE
	organization_id = @organization_id :: uuid
	AND deleted = false
	AND LOWER("name") = LOWER(@name);

-- name: GetFoundationsByOrganizationID :many
SELECT
	*
FROM
	foundations
WHERE
	organization_id = @organization_id :: uuid
	AND deleted = @deleted :: boolean
ORDER BY
	LOWER("name") ASC,
	id ASC;

-- name: UpdateFoundationMetaByID :one
UPDATE
	foundations
SET
	updated_at = @updated_at :: timestamptz,
	"name" = @name,
	display_name = @display_name,
	description = @description,
	icon = @icon,
	provisioner_tags = @provisioner_tags
WHERE
	id = @id :: uuid
RETURNING
	*;

-- name: UpdateFoundationPreventDestroyWithWorkspacesByID :one
UPDATE
	foundations
SET
	updated_at = @updated_at :: timestamptz,
	prevent_destroy_with_workspaces = @prevent_destroy_with_workspaces :: boolean
WHERE
	id = @id :: uuid
RETURNING
	*;

-- name: UpdateFoundationDeletedByID :exec
UPDATE
	foundations
SET
	deleted = true,
	updated_at = @updated_at :: timestamptz
WHERE
	id = @id :: uuid;

-- name: GetFoundationSummariesByIDs :many
-- Returns one row for each of the given foundations that exists, deleted or
-- not, with its latest version and the builds that its status, its outputs
-- and its state are derived from:
--   - The latest version has the highest version_number.
--   - The state build is the newest build that holds state.
--   - The unfinished build is the newest Apply or Destroy whose job is
--     pending, running or canceling, picked up by a provisioner or not.
--   - The finished build is the newest Apply or Destroy whose job completed
--     after a provisioner picked it up. One that completed while still queued
--     is skipped.
--   - The applied build is the newest successful Apply, unless a later
--     Destroy has not completed or was picked up by a provisioner.
-- A foundation that has none of one of these has NULLs in its columns.
-- The unfinished builds are read from the unfinished jobs, which are few,
-- and not from each foundation's builds, which only grow in number.
-- The picks are materialized so that each is computed once for a foundation
-- and the rows it names are then read by their primary keys. Inlined, the
-- planner joins on the subqueries and reads every build of the deployment.
WITH unfinished AS MATERIALIZED (
	SELECT DISTINCT ON (fb.foundation_id)
		fb.foundation_id,
		fb.id
	FROM
		provisioner_jobs AS pj
	INNER JOIN
		foundation_builds AS fb ON fb.job_id = pj.id
	WHERE
		pj.job_status IN ('pending', 'running', 'canceling')
		AND pj.type = 'foundation_build'
		AND fb.foundation_id = ANY(@ids :: uuid[])
		AND fb.action IN ('apply', 'destroy')
	ORDER BY
		fb.foundation_id ASC,
		fb.build_number DESC
),
picked AS MATERIALIZED (
	SELECT
		f.id AS foundation_id,
		f.organization_id,
		(
			SELECT
				fv.id
			FROM
				foundation_versions AS fv
			WHERE
				fv.foundation_id = f.id
			ORDER BY
				fv.version_number DESC
			LIMIT
				1
		) AS latest_version_id,
		(
			SELECT
				fb.id
			FROM
				foundation_builds AS fb
			WHERE
				fb.foundation_id = f.id
				AND fb.provisioner_state IS NOT NULL
			ORDER BY
				fb.build_number DESC
			LIMIT
				1
		) AS state_build_id,
		(
			SELECT
				unfinished.id
			FROM
				unfinished
			WHERE
				unfinished.foundation_id = f.id
		) AS unfinished_build_id,
		(
			SELECT
				fb.id
			FROM
				foundation_builds AS fb
			INNER JOIN
				provisioner_jobs AS pj ON pj.id = fb.job_id
			WHERE
				fb.foundation_id = f.id
				AND fb.action IN ('apply', 'destroy')
				AND pj.completed_at IS NOT NULL
				AND pj.worker_id IS NOT NULL
			ORDER BY
				fb.build_number DESC
			LIMIT
				1
		) AS finished_build_id,
		(
			SELECT
				newest_apply.id
			FROM
				(
					SELECT
						fb.id,
						fb.build_number
					FROM
						foundation_builds AS fb
					INNER JOIN
						provisioner_jobs AS pj ON pj.id = fb.job_id
					WHERE
						fb.foundation_id = f.id
						AND fb.action = 'apply'
						AND pj.job_status = 'succeeded'
					ORDER BY
						fb.build_number DESC
					LIMIT
						1
				) AS newest_apply
			WHERE
				NOT EXISTS (
					SELECT
						1
					FROM
						foundation_builds AS later
					INNER JOIN
						provisioner_jobs AS later_job ON later_job.id = later.job_id
					WHERE
						later.foundation_id = f.id
						AND later.action = 'destroy'
						AND later.build_number > newest_apply.build_number
						AND (
							later_job.completed_at IS NULL
							OR later_job.worker_id IS NOT NULL
						)
				)
		) AS applied_build_id
	FROM
		foundations AS f
	WHERE
		f.id = ANY(@ids :: uuid[])
)
SELECT
	picked.foundation_id,
	picked.organization_id,
	latest_version.id AS latest_version_id,
	state_build.id AS state_build_id,
	state_build.build_number AS state_build_number,
	applied_build.id AS applied_build_id,
	unfinished_build.id AS unfinished_build_id,
	unfinished_build.build_number AS unfinished_build_number,
	unfinished_build.action AS unfinished_build_action,
	unfinished_job.worker_id AS unfinished_job_worker_id,
	unfinished_job.updated_at AS unfinished_job_updated_at,
	finished_build.id AS finished_build_id,
	finished_build.build_number AS finished_build_number,
	finished_build.action AS finished_build_action,
	(finished_build.provisioner_state IS NOT NULL) :: boolean AS finished_build_has_state,
	finished_job.job_status AS finished_job_status,
	finished_job.error_code AS finished_job_error_code,
	finished_job.completed_at AS finished_job_completed_at
FROM
	picked
LEFT JOIN
	foundation_versions AS latest_version ON latest_version.id = picked.latest_version_id
LEFT JOIN
	foundation_builds AS state_build ON state_build.id = picked.state_build_id
LEFT JOIN
	foundation_builds AS applied_build ON applied_build.id = picked.applied_build_id
LEFT JOIN
	foundation_builds AS unfinished_build ON unfinished_build.id = picked.unfinished_build_id
LEFT JOIN
	provisioner_jobs AS unfinished_job ON unfinished_job.id = unfinished_build.job_id
LEFT JOIN
	foundation_builds AS finished_build ON finished_build.id = picked.finished_build_id
LEFT JOIN
	provisioner_jobs AS finished_job ON finished_job.id = finished_build.job_id
ORDER BY
	picked.foundation_id ASC;

-- name: GetFoundationsForTelemetry :many
-- Returns every foundation, deleted ones included. first_applied_at is when
-- the job of its first successful Apply completed, and NULL when it has
-- none. template_count counts its templates that are not deleted, and
-- dependent_workspaces the rows of workspace_foundation_dependencies for it.
WITH template_counts AS (
	SELECT
		templates.foundation_id,
		COUNT(*) AS template_count
	FROM
		templates
	WHERE
		templates.foundation_id IS NOT NULL
		AND templates.deleted = false
	GROUP BY
		templates.foundation_id
),
dependents AS (
	SELECT
		workspace_foundation_dependencies.foundation_id,
		COUNT(*) AS dependent_workspaces
	FROM
		workspace_foundation_dependencies
	GROUP BY
		workspace_foundation_dependencies.foundation_id
)
SELECT
	foundations.id,
	foundations.organization_id,
	foundations.name,
	foundations.created_at,
	foundations.deleted,
	first_apply.completed_at AS first_applied_at,
	COALESCE(template_counts.template_count, 0) :: bigint AS template_count,
	COALESCE(dependents.dependent_workspaces, 0) :: bigint AS dependent_workspaces
FROM
	foundations
LEFT JOIN LATERAL (
	SELECT
		provisioner_jobs.completed_at
	FROM
		foundation_builds
	INNER JOIN
		provisioner_jobs ON provisioner_jobs.id = foundation_builds.job_id
	WHERE
		foundation_builds.foundation_id = foundations.id
		AND foundation_builds.action = 'apply'
		AND provisioner_jobs.job_status = 'succeeded'
	ORDER BY
		foundation_builds.build_number ASC
	LIMIT
		1
) AS first_apply ON true
LEFT JOIN
	template_counts ON template_counts.foundation_id = foundations.id
LEFT JOIN
	dependents ON dependents.foundation_id = foundations.id
ORDER BY
	foundations.created_at ASC,
	foundations.id ASC;
