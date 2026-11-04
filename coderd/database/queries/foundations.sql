-- name: InsertFoundation :one
INSERT INTO
	foundations (
		id,
		organization_id,
		name,
		display_name,
		description,
		icon,
		provisioner,
		provisioner_tags,
		prevent_destroy_with_workspaces,
		created_by,
		created_at,
		updated_at
	)
VALUES
	(
		@id,
		@organization_id,
		@name,
		@display_name,
		@description,
		@icon,
		@provisioner,
		@provisioner_tags,
		@prevent_destroy_with_workspaces,
		@created_by,
		@created_at,
		@updated_at
	)
RETURNING *;

-- name: GetFoundationByID :one
SELECT
	*
FROM
	foundations
WHERE
	id = @id
LIMIT
	1;

-- name: GetFoundationByOrganizationAndName :one
SELECT
	*
FROM
	foundations
WHERE
	organization_id = @organization_id
	AND deleted = false
	AND lower(name) = lower(@name)
LIMIT
	1;

-- name: GetFoundations :many
SELECT
	*
FROM
	foundations
WHERE
	deleted = false
	AND CASE
		WHEN @organization_id::uuid != '00000000-0000-0000-0000-000000000000'::uuid THEN
			organization_id = @organization_id
		ELSE true
	END
ORDER BY
	lower(name) ASC,
	id ASC;

-- name: UpdateFoundationMetaByID :one
UPDATE
	foundations
SET
	name = @name,
	display_name = @display_name,
	description = @description,
	icon = @icon,
	provisioner_tags = @provisioner_tags,
	updated_at = @updated_at
WHERE
	id = @id
RETURNING *;

-- name: UpdateFoundationDestroyProtectionByID :one
UPDATE
	foundations
SET
	prevent_destroy_with_workspaces = @prevent_destroy_with_workspaces,
	updated_at = @updated_at
WHERE
	id = @id
RETURNING *;

-- name: UpdateFoundationDeletedByID :exec
UPDATE
	foundations
SET
	deleted = true,
	updated_at = @updated_at
WHERE
	id = @id;

-- name: InsertFoundationVersion :one
INSERT INTO
	foundation_versions (
		id,
		foundation_id,
		organization_id,
		name,
		message,
		file_id,
		created_by,
		created_at
	)
VALUES
	(
		@id,
		@foundation_id,
		@organization_id,
		@name,
		@message,
		@file_id,
		@created_by,
		@created_at
	)
RETURNING *;

-- name: GetFoundationVersionByID :one
SELECT
	*
FROM
	foundation_versions
WHERE
	id = @id
LIMIT
	1;

-- name: GetFoundationVersionByFoundationIDAndName :one
SELECT
	*
FROM
	foundation_versions
WHERE
	foundation_id = @foundation_id
	AND name = @name
LIMIT
	1;

-- name: GetFoundationVersionsByFoundationID :many
-- Returns every version of a foundation, newest first.
SELECT
	*
FROM
	foundation_versions
WHERE
	foundation_id = @foundation_id
ORDER BY
	created_at DESC,
	id DESC;

-- name: GetLatestFoundationVersionByFoundationID :one
SELECT
	*
FROM
	foundation_versions
WHERE
	foundation_id = @foundation_id
ORDER BY
	created_at DESC,
	id DESC
LIMIT
	1;

-- name: InsertFoundationBuild :exec
-- Inserts a build numbered one past the foundation's latest build. Two
-- concurrent inserts for the same foundation can pick the same number, and the
-- later one fails with UniqueFoundationBuildsFoundationIDBuildNumberKey.
-- Callers should treat that as a conflict and retry their transaction, which
-- picks the next number. Callers must check that the version and the input
-- state build belong to the foundation. Read the build back with
-- GetFoundationBuildByID.
INSERT INTO
	foundation_builds (
		id,
		foundation_id,
		organization_id,
		foundation_version_id,
		build_number,
		action,
		initiator_id,
		job_id,
		template_ids,
		input_state_build_id,
		delete_on_success,
		created_at,
		updated_at
	)
VALUES
	(
		@id,
		@foundation_id::uuid,
		@organization_id,
		@foundation_version_id,
		(
			SELECT
				COALESCE(MAX(build_number), 0) + 1
			FROM
				foundation_builds
			WHERE
				foundation_id = @foundation_id::uuid
		),
		@action,
		@initiator_id,
		@job_id,
		@template_ids::uuid[],
		sqlc.narg('input_state_build_id')::uuid,
		@delete_on_success,
		@created_at,
		@updated_at
	);

-- name: GetFoundationBuildByID :one
SELECT
	*
FROM
	foundation_build_with_user
WHERE
	id = @id
LIMIT
	1;

-- name: GetFoundationBuildByJobID :one
SELECT
	*
FROM
	foundation_build_with_user
WHERE
	job_id = @job_id
LIMIT
	1;

-- name: GetFoundationBuildsByFoundationID :many
-- Returns a foundation's builds, newest first. after_id is the last build of
-- the previous page, and a zero limit_opt returns every remaining build.
SELECT
	*
FROM
	foundation_build_with_user
WHERE
	foundation_id = @foundation_id::uuid
	AND CASE
		-- The page is ordered by descending build number, so the builds after
		-- the cursor have lower numbers.
		WHEN @after_id::uuid != '00000000-0000-0000-0000-000000000000'::uuid THEN
			build_number < (
				SELECT
					build_number
				FROM
					foundation_builds
				WHERE
					id = @after_id::uuid
			)
		ELSE true
	END
ORDER BY
	build_number DESC
OFFSET
	@offset_opt
LIMIT
	-- A null limit means "no limit", so 0 means return all.
	NULLIF(@limit_opt::int, 0);

-- name: GetLatestFoundationBuildByFoundationIDAndActions :one
-- Returns the foundation's newest build whose action is one of actions, such
-- as the latest Apply or Destroy.
SELECT
	*
FROM
	foundation_build_with_user
WHERE
	foundation_id = @foundation_id::uuid
	AND action = ANY(@actions::foundation_build_action[])
ORDER BY
	build_number DESC
LIMIT
	1;

-- name: GetLatestSucceededFoundationPlanBuild :one
-- Returns the newest Plan of a foundation version whose job succeeded.
SELECT
	foundation_build_with_user.*
FROM
	foundation_build_with_user
INNER JOIN
	provisioner_jobs ON provisioner_jobs.id = foundation_build_with_user.job_id
WHERE
	foundation_build_with_user.foundation_id = @foundation_id::uuid
	AND foundation_build_with_user.foundation_version_id = @foundation_version_id::uuid
	AND foundation_build_with_user.action = 'plan'::foundation_build_action
	AND provisioner_jobs.job_status = 'succeeded'::provisioner_job_status
ORDER BY
	foundation_build_with_user.build_number DESC
LIMIT
	1;

-- name: UpdateFoundationBuildResultByID :exec
UPDATE
	foundation_builds
SET
	plan_summary = sqlc.narg('plan_summary'),
	state_disposition = sqlc.narg('state_disposition'),
	updated_at = @updated_at
WHERE
	id = @id;

-- name: UpdateFoundationBuildInputStateByID :exec
-- Records the build holding the state that a build starts from. Provisioners
-- set it when they acquire the build; NULL means the foundation had no state.
UPDATE
	foundation_builds
SET
	input_state_build_id = sqlc.narg('input_state_build_id')::uuid,
	updated_at = @updated_at
WHERE
	id = @id;

-- name: GetFoundationBuildProvisionerStateByID :one
-- Returns the Terraform state of a foundation build, with the foundation and
-- organization so that dbauthz can require foundation:apply. This is the only
-- query that reads foundation_builds.provisioner_state, since the state holds
-- secrets.
SELECT
	provisioner_state,
	foundation_id,
	organization_id
FROM
	foundation_builds
WHERE
	id = @id;

-- name: UpdateFoundationBuildProvisionerStateByID :exec
UPDATE
	foundation_builds
SET
	provisioner_state = @provisioner_state::bytea,
	updated_at = @updated_at
WHERE
	id = @id;

-- name: AcquireFoundationBuildFence :one
-- Makes build_id the foundation's active build so that only one Apply or
-- Destroy runs at a time. Returns no rows when another build holds the fence,
-- the foundation needs reconciliation or is deleted, or the build belongs to a
-- different foundation.
UPDATE
	foundations
SET
	active_build_id = @build_id::uuid
WHERE
	id = @foundation_id::uuid
	AND active_build_id IS NULL
	AND status != 'needs_reconciliation'::foundation_status
	AND deleted = false
	AND EXISTS (
		SELECT
			1
		FROM
			foundation_builds
		WHERE
			foundation_builds.id = @build_id::uuid
			AND foundation_builds.foundation_id = @foundation_id::uuid
	)
RETURNING *;

-- name: ReleaseFoundationBuildFence :execrows
-- Clears the fence if build_id holds it. Returns zero when it does not, for
-- example because the build already completed.
UPDATE
	foundations
SET
	active_build_id = NULL
WHERE
	id = @foundation_id::uuid
	AND active_build_id = @build_id::uuid;

-- name: CompleteFoundationBuild :one
-- Records the outcome of an Apply or Destroy in one statement: clears the
-- fence and writes the status and both pointers exactly as given, so pass the
-- current pointers to keep them. Returns no rows when build_id no longer holds
-- the fence, for example because the job reaper released it.
UPDATE
	foundations
SET
	active_build_id = NULL,
	status = @status,
	state_build_id = sqlc.narg('state_build_id')::uuid,
	output_snapshot_id = sqlc.narg('output_snapshot_id')::uuid
WHERE
	id = @foundation_id::uuid
	AND active_build_id = @build_id::uuid
RETURNING *;

-- name: UpdateFoundationStatusByID :one
-- Sets the status and the build holding the authoritative state without
-- touching the fence or the outputs. Reconcile uses it to leave
-- needs_reconciliation.
UPDATE
	foundations
SET
	status = @status,
	state_build_id = sqlc.narg('state_build_id')::uuid
WHERE
	id = @id
RETURNING *;

-- name: InsertFoundationOutputSnapshot :one
INSERT INTO
	foundation_output_snapshots (
		id,
		foundation_id,
		build_id,
		public_values,
		sensitive_values,
		sensitive_values_key_id,
		output_metadata,
		template_ids,
		created_at
	)
VALUES
	(
		@id,
		@foundation_id,
		@build_id,
		@public_values,
		@sensitive_values,
		sqlc.narg('sensitive_values_key_id'),
		@output_metadata,
		@template_ids::uuid[],
		@created_at
	)
RETURNING *;

-- name: GetFoundationOutputSnapshotByID :one
-- Returns a snapshot including its sensitive values, for provisioners. Use
-- GetFoundationOutputSnapshotPublicByID for anything shown to users.
SELECT
	*
FROM
	foundation_output_snapshots
WHERE
	id = @id
LIMIT
	1;

-- name: GetFoundationOutputSnapshotPublicByID :one
-- Returns a snapshot without its sensitive values or their key, for
-- management responses.
SELECT
	id,
	foundation_id,
	build_id,
	public_values,
	output_metadata,
	template_ids,
	created_at
FROM
	foundation_output_snapshots
WHERE
	id = @id
LIMIT
	1;

-- name: GetFoundationOutputSnapshotsSensitive :many
-- Returns a page of snapshots' sensitive values and their key across the
-- deployment, ordered by id. Pass the last returned id as after_id to fetch
-- the next page. Used only by the dbcrypt key rotation utility.
SELECT
	id,
	sensitive_values,
	sensitive_values_key_id
FROM
	foundation_output_snapshots
WHERE
	id > @after_id::uuid
ORDER BY
	id
LIMIT
	@limit_count::int;

-- name: UpdateFoundationOutputSnapshotSensitiveValuesByID :exec
-- Rewrites only a snapshot's sensitive values and their key. Used by the
-- dbcrypt key rotation utility to re-encrypt or decrypt them in place.
UPDATE
	foundation_output_snapshots
SET
	sensitive_values = @sensitive_values,
	sensitive_values_key_id = sqlc.narg('sensitive_values_key_id')
WHERE
	id = @id;

-- name: GetFoundationsForTelemetry :many
-- Returns every foundation with the counts telemetry reports. Select only
-- IDs, enums, flags, counts and timestamps here: never names, tags, state or
-- outputs. has_applied is true once an Apply published outputs.
SELECT
	foundations.id,
	foundations.organization_id,
	foundations.created_at,
	foundations.status,
	foundations.prevent_destroy_with_workspaces,
	foundations.deleted,
	(
		SELECT
			COUNT(*)
		FROM
			templates
		WHERE
			templates.foundation_id = foundations.id
			AND templates.deleted = false
	) AS template_count,
	EXISTS (
		SELECT
			1
		FROM
			foundation_output_snapshots
		WHERE
			foundation_output_snapshots.foundation_id = foundations.id
	) AS has_applied
FROM
	foundations
ORDER BY
	foundations.created_at ASC,
	foundations.id ASC;

-- name: GetFoundationBuildsForTelemetry :many
-- Returns the foundation builds created or completed since the given time,
-- with their job's status, for telemetry. Select only IDs, enums and
-- timestamps here: never state, plan summaries or outputs.
SELECT
	foundation_builds.id,
	foundation_builds.foundation_id,
	foundation_builds.organization_id,
	foundation_builds.job_id,
	foundation_builds.action,
	foundation_builds.state_disposition,
	foundation_builds.created_at,
	provisioner_jobs.job_status,
	provisioner_jobs.completed_at
FROM
	foundation_builds
INNER JOIN
	provisioner_jobs ON provisioner_jobs.id = foundation_builds.job_id
WHERE
	foundation_builds.created_at > @since::timestamptz
	OR provisioner_jobs.completed_at > @since::timestamptz
ORDER BY
	foundation_builds.created_at ASC,
	foundation_builds.id ASC;

-- name: GetWorkspaceBuildFoundationsBySnapshotIDs :many
-- Returns the foundation that published each snapshot, so workspace builds can
-- show which foundation outputs they were supplied. Returns IDs and names
-- only, never output values.
SELECT
	foundation_output_snapshots.id AS snapshot_id,
	foundations.id AS foundation_id,
	foundations.name AS foundation_name
FROM
	foundation_output_snapshots
INNER JOIN
	foundations ON foundations.id = foundation_output_snapshots.foundation_id
WHERE
	foundation_output_snapshots.id = ANY(@snapshot_ids :: uuid[]);

-- name: CountFoundationDependentWorkspaces :one
-- Counts the foundation's dependent workspaces: non-deleted workspaces,
-- prebuilds included, whose template is attached to the foundation or whose
-- latest build's state was paired with one of the foundation's snapshots.
-- Keep the definition in sync with
-- GetFoundationDependentWorkspaceCountsByTemplate.
WITH candidates AS (
	-- Narrow the search with indexes before finding latest builds.
	SELECT
		workspaces.id AS workspace_id
	FROM
		workspaces
	INNER JOIN
		templates ON templates.id = workspaces.template_id
	WHERE
		templates.foundation_id = @foundation_id::uuid
	UNION
	SELECT
		workspace_builds.workspace_id
	FROM
		workspace_builds
	INNER JOIN
		foundation_output_snapshots ON foundation_output_snapshots.id = workspace_builds.state_foundation_snapshot_id
	WHERE
		foundation_output_snapshots.foundation_id = @foundation_id::uuid
)
SELECT
	COUNT(*)
FROM
	candidates
INNER JOIN
	workspaces ON workspaces.id = candidates.workspace_id
INNER JOIN
	templates ON templates.id = workspaces.template_id
LEFT JOIN LATERAL (
	SELECT
		workspace_builds.state_foundation_snapshot_id
	FROM
		workspace_builds
	WHERE
		workspace_builds.workspace_id = workspaces.id
	ORDER BY
		workspace_builds.build_number DESC
	LIMIT
		1
) latest_build ON true
LEFT JOIN
	foundation_output_snapshots ON foundation_output_snapshots.id = latest_build.state_foundation_snapshot_id
WHERE
	workspaces.deleted = false
	AND (
		templates.foundation_id = @foundation_id::uuid
		OR foundation_output_snapshots.foundation_id = @foundation_id::uuid
	);

-- name: GetFoundationDependentWorkspaceCountsByTemplate :many
-- Counts the foundation's dependent workspaces per template, as defined by
-- CountFoundationDependentWorkspaces. associated is true when the template is
-- currently attached to the foundation. Workspaces are classified by their
-- latest build: a succeeded start is running, a succeeded stop is stopped,
-- and anything else is other.
WITH candidates AS (
	-- Narrow the search with indexes before finding latest builds.
	SELECT
		workspaces.id AS workspace_id
	FROM
		workspaces
	INNER JOIN
		templates ON templates.id = workspaces.template_id
	WHERE
		templates.foundation_id = @foundation_id::uuid
	UNION
	SELECT
		workspace_builds.workspace_id
	FROM
		workspace_builds
	INNER JOIN
		foundation_output_snapshots ON foundation_output_snapshots.id = workspace_builds.state_foundation_snapshot_id
	WHERE
		foundation_output_snapshots.foundation_id = @foundation_id::uuid
)
SELECT
	templates.id AS template_id,
	templates.name AS template_name,
	templates.display_name AS template_display_name,
	COALESCE(templates.foundation_id = @foundation_id::uuid, false)::boolean AS associated,
	COUNT(*) FILTER (
		WHERE
			latest_build.transition = 'start'::workspace_transition
			AND latest_build.job_status = 'succeeded'::provisioner_job_status
	) AS running,
	COUNT(*) FILTER (
		WHERE
			latest_build.transition = 'stop'::workspace_transition
			AND latest_build.job_status = 'succeeded'::provisioner_job_status
	) AS stopped,
	COUNT(*) FILTER (
		WHERE
			latest_build.job_status IS DISTINCT FROM 'succeeded'::provisioner_job_status
			OR latest_build.transition NOT IN ('start'::workspace_transition, 'stop'::workspace_transition)
	) AS other
FROM
	candidates
INNER JOIN
	workspaces ON workspaces.id = candidates.workspace_id
INNER JOIN
	templates ON templates.id = workspaces.template_id
LEFT JOIN LATERAL (
	SELECT
		workspace_builds.transition,
		workspace_builds.state_foundation_snapshot_id,
		provisioner_jobs.job_status
	FROM
		workspace_builds
	INNER JOIN
		provisioner_jobs ON provisioner_jobs.id = workspace_builds.job_id
	WHERE
		workspace_builds.workspace_id = workspaces.id
	ORDER BY
		workspace_builds.build_number DESC
	LIMIT
		1
) latest_build ON true
LEFT JOIN
	foundation_output_snapshots ON foundation_output_snapshots.id = latest_build.state_foundation_snapshot_id
WHERE
	workspaces.deleted = false
	AND (
		templates.foundation_id = @foundation_id::uuid
		OR foundation_output_snapshots.foundation_id = @foundation_id::uuid
	)
GROUP BY
	templates.id,
	templates.name,
	templates.display_name,
	templates.foundation_id
ORDER BY
	lower(templates.name) ASC,
	templates.id ASC;

-- name: GetFoundationConsumerTemplateVersions :many
-- Returns the template versions that may read the foundation's outputs: the
-- active versions of attached templates, and the versions of the latest
-- builds of its dependent workspaces, as defined by
-- CountFoundationDependentWorkspaces. Each version appears once, with the
-- archive it was imported from and the archive's size, so callers can bound
-- how much they read. Active versions of attached templates come first.
WITH candidates AS (
	-- Narrow the search with indexes before finding latest builds.
	SELECT
		workspaces.id AS workspace_id
	FROM
		workspaces
	INNER JOIN
		templates ON templates.id = workspaces.template_id
	WHERE
		templates.foundation_id = @foundation_id::uuid
	UNION
	SELECT
		workspace_builds.workspace_id
	FROM
		workspace_builds
	INNER JOIN
		foundation_output_snapshots ON foundation_output_snapshots.id = workspace_builds.state_foundation_snapshot_id
	WHERE
		foundation_output_snapshots.foundation_id = @foundation_id::uuid
),
consumer_versions AS (
	SELECT
		templates.active_version_id AS template_version_id
	FROM
		templates
	WHERE
		templates.foundation_id = @foundation_id::uuid
		AND templates.deleted = false
	UNION
	SELECT
		latest_build.template_version_id
	FROM
		candidates
	INNER JOIN
		workspaces ON workspaces.id = candidates.workspace_id
	INNER JOIN
		templates ON templates.id = workspaces.template_id
	INNER JOIN LATERAL (
		SELECT
			workspace_builds.template_version_id,
			workspace_builds.state_foundation_snapshot_id
		FROM
			workspace_builds
		WHERE
			workspace_builds.workspace_id = workspaces.id
		ORDER BY
			workspace_builds.build_number DESC
		LIMIT
			1
	) latest_build ON true
	LEFT JOIN
		foundation_output_snapshots ON foundation_output_snapshots.id = latest_build.state_foundation_snapshot_id
	WHERE
		workspaces.deleted = false
		AND (
			templates.foundation_id = @foundation_id::uuid
			OR foundation_output_snapshots.foundation_id = @foundation_id::uuid
		)
)
SELECT
	templates.id AS template_id,
	template_versions.id AS template_version_id,
	-- NULL when the archive is missing.
	files.id AS file_id,
	-- octet_length reads the size without loading the archive.
	COALESCE(octet_length(files.data), 0)::bigint AS file_size,
	COALESCE(
		templates.foundation_id = @foundation_id::uuid
		AND templates.active_version_id = template_versions.id,
		false
	)::boolean AS active
FROM
	consumer_versions
INNER JOIN
	template_versions ON template_versions.id = consumer_versions.template_version_id
INNER JOIN
	templates ON templates.id = template_versions.template_id
LEFT JOIN
	provisioner_jobs ON provisioner_jobs.id = template_versions.job_id
LEFT JOIN
	files ON files.id = provisioner_jobs.file_id
ORDER BY
	active DESC,
	lower(templates.name) ASC,
	templates.id ASC,
	template_versions.created_at DESC,
	template_versions.id ASC;

-- name: GetTemplateVersionsInUseByTemplateID :many
-- Returns the template's versions that read whichever foundation it is
-- attached to: its active version, and the versions of the latest builds of
-- its non-deleted workspaces, prebuilds included. Rows have the shape of
-- GetFoundationConsumerTemplateVersions, active version first.
WITH versions_in_use AS (
	SELECT
		templates.active_version_id AS template_version_id
	FROM
		templates
	WHERE
		templates.id = @template_id::uuid
	UNION
	SELECT
		latest_build.template_version_id
	FROM
		workspaces
	INNER JOIN LATERAL (
		SELECT
			workspace_builds.template_version_id
		FROM
			workspace_builds
		WHERE
			workspace_builds.workspace_id = workspaces.id
		ORDER BY
			workspace_builds.build_number DESC
		LIMIT
			1
	) latest_build ON true
	WHERE
		workspaces.template_id = @template_id::uuid
		AND workspaces.deleted = false
)
SELECT
	templates.id AS template_id,
	template_versions.id AS template_version_id,
	-- NULL when the archive is missing.
	files.id AS file_id,
	-- octet_length reads the size without loading the archive.
	COALESCE(octet_length(files.data), 0)::bigint AS file_size,
	(templates.active_version_id = template_versions.id)::boolean AS active
FROM
	versions_in_use
INNER JOIN
	template_versions ON template_versions.id = versions_in_use.template_version_id
INNER JOIN
	templates ON templates.id = template_versions.template_id
LEFT JOIN
	provisioner_jobs ON provisioner_jobs.id = template_versions.job_id
LEFT JOIN
	files ON files.id = provisioner_jobs.file_id
ORDER BY
	active DESC,
	template_versions.created_at DESC,
	template_versions.id ASC;

-- name: GetFoundationOutputSnapshotUsage :many
-- Returns the foundation's current output snapshot and every other snapshot
-- of it that workspaces use, newest first. workspaces counts non-deleted
-- workspaces, prebuilds included, whose latest build pinned the snapshot or
-- whose latest build's state is paired with it. A workspace whose latest
-- build pinned one snapshot while its state is still paired with another
-- counts for both.
WITH candidates AS (
	-- Narrow the search with the partial snapshot indexes before finding
	-- latest builds.
	SELECT
		workspace_builds.workspace_id
	FROM
		workspace_builds
	INNER JOIN
		foundation_output_snapshots ON foundation_output_snapshots.id = workspace_builds.foundation_snapshot_id
	WHERE
		foundation_output_snapshots.foundation_id = @foundation_id::uuid
	UNION
	SELECT
		workspace_builds.workspace_id
	FROM
		workspace_builds
	INNER JOIN
		foundation_output_snapshots ON foundation_output_snapshots.id = workspace_builds.state_foundation_snapshot_id
	WHERE
		foundation_output_snapshots.foundation_id = @foundation_id::uuid
),
latest_builds AS (
	SELECT
		workspaces.id AS workspace_id,
		latest_build.foundation_snapshot_id,
		latest_build.state_foundation_snapshot_id
	FROM
		candidates
	INNER JOIN
		workspaces ON workspaces.id = candidates.workspace_id
	INNER JOIN LATERAL (
		SELECT
			workspace_builds.foundation_snapshot_id,
			workspace_builds.state_foundation_snapshot_id
		FROM
			workspace_builds
		WHERE
			workspace_builds.workspace_id = workspaces.id
		ORDER BY
			workspace_builds.build_number DESC
		LIMIT
			1
	) latest_build ON true
	WHERE
		workspaces.deleted = false
),
-- UNION keeps each workspace once per snapshot, even when its latest build
-- pinned the snapshot its state is paired with.
snapshot_workspaces AS (
	SELECT
		latest_builds.workspace_id,
		latest_builds.foundation_snapshot_id AS snapshot_id
	FROM
		latest_builds
	UNION
	SELECT
		latest_builds.workspace_id,
		latest_builds.state_foundation_snapshot_id AS snapshot_id
	FROM
		latest_builds
),
snapshot_usage AS (
	SELECT
		snapshot_workspaces.snapshot_id,
		COUNT(*) AS workspaces
	FROM
		snapshot_workspaces
	WHERE
		snapshot_workspaces.snapshot_id IS NOT NULL
	GROUP BY
		snapshot_workspaces.snapshot_id
)
SELECT
	foundation_output_snapshots.id,
	foundation_output_snapshots.build_id,
	foundation_builds.build_number,
	foundation_output_snapshots.created_at,
	COALESCE(foundation_output_snapshots.id = foundations.output_snapshot_id, false)::boolean AS current,
	COALESCE(snapshot_usage.workspaces, 0)::bigint AS workspaces
FROM
	foundation_output_snapshots
INNER JOIN
	foundations ON foundations.id = foundation_output_snapshots.foundation_id
INNER JOIN
	foundation_builds ON foundation_builds.id = foundation_output_snapshots.build_id
LEFT JOIN
	snapshot_usage ON snapshot_usage.snapshot_id = foundation_output_snapshots.id
WHERE
	foundation_output_snapshots.foundation_id = @foundation_id::uuid
	AND (
		foundation_output_snapshots.id = foundations.output_snapshot_id
		OR snapshot_usage.workspaces > 0
	)
ORDER BY
	foundation_output_snapshots.created_at DESC,
	foundation_output_snapshots.id DESC;
