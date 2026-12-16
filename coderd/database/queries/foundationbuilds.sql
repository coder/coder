-- name: InsertFoundationBuild :exec
-- Sets the foundation's updated_at, then inserts the build with the next
-- build_number of that foundation. Callers hold the foundation's row lock
-- (GetFoundationByIDForUpdate) in a read committed transaction, so two
-- inserts for one foundation cannot read the same number. A caller without
-- the lock waits for it in the update, and then fails on the unique
-- build_number if the holder inserted a build.
-- A workspace start in a repeatable read transaction depends on the update:
-- its share lock on the foundation's row (GetFoundationByIDForShare) fails
-- when the row changed after the transaction's snapshot.
-- An empty provisioner_state is stored as NULL, with a NULL key ID.
WITH touched_foundation AS (
	UPDATE
		foundations
	SET
		updated_at = @updated_at :: timestamptz
	WHERE
		id = @foundation_id :: uuid
	RETURNING
		id
)
INSERT INTO
	foundation_builds (
		id,
		created_at,
		updated_at,
		foundation_id,
		organization_id,
		foundation_version_id,
		build_number,
		action,
		plan_mode,
		initiator_id,
		job_id,
		plan_build_id,
		input_state_build_id,
		provisioner_state,
		provisioner_state_key_id
	)
VALUES
	(
		@id :: uuid,
		@created_at :: timestamptz,
		@updated_at :: timestamptz,
		(
			SELECT
				id
			FROM
				touched_foundation
		),
		@organization_id :: uuid,
		@foundation_version_id :: uuid,
		(
			SELECT
				COALESCE(MAX(build_number), 0) + 1
			FROM
				foundation_builds
			WHERE
				foundation_id = @foundation_id :: uuid
		),
		@action :: foundation_build_action,
		sqlc.narg('plan_mode') :: foundation_plan_mode,
		@initiator_id :: uuid,
		@job_id :: uuid,
		sqlc.narg('plan_build_id') :: uuid,
		sqlc.narg('input_state_build_id') :: uuid,
		NULLIF(@provisioner_state :: bytea, '' :: bytea),
		CASE
			WHEN NULLIF(@provisioner_state :: bytea, '' :: bytea) IS NULL THEN NULL
			ELSE sqlc.narg('provisioner_state_key_id') :: text
		END
	);

-- name: GetFoundationBuildByID :one
SELECT
	*
FROM
	foundation_build_with_user
WHERE
	id = @id :: uuid;

-- name: GetFoundationBuildByFoundationIDAndBuildNumber :one
SELECT
	*
FROM
	foundation_build_with_user
WHERE
	foundation_id = @foundation_id :: uuid
	AND build_number = @build_number :: integer;

-- name: GetFoundationBuildByJobID :one
SELECT
	*
FROM
	foundation_build_with_user
WHERE
	job_id = @job_id :: uuid;

-- name: GetLatestSucceededFoundationApplyByFoundationID :one
-- Returns the Apply of the foundation with the highest build number whose
-- job succeeded, whatever builds came after it.
SELECT
	*
FROM
	foundation_build_with_user
WHERE
	id = (
		SELECT
			fb.id
		FROM
			foundation_builds AS fb
		INNER JOIN
			provisioner_jobs AS pj ON pj.id = fb.job_id
		WHERE
			fb.foundation_id = @foundation_id :: uuid
			AND fb.action = 'apply'
			AND pj.job_status = 'succeeded'
		ORDER BY
			fb.build_number DESC
		LIMIT
			1
	);

-- name: GetFoundationBuildsByFoundationID :many
SELECT
	*
FROM
	foundation_build_with_user
WHERE
	foundation_id = @foundation_id :: uuid
	AND CASE
		-- The pagination cursor is the last ID of the previous page. Builds
		-- are listed newest first, so the next page holds lower numbers.
		WHEN @after_id :: uuid != '00000000-0000-0000-0000-000000000000' :: uuid THEN (
			build_number < (
				SELECT
					cursor_build.build_number
				FROM
					foundation_builds AS cursor_build
				WHERE
					cursor_build.id = @after_id :: uuid
					AND cursor_build.foundation_id = @foundation_id :: uuid
			)
		)
		ELSE true
	END
ORDER BY
	build_number DESC OFFSET @offset_opt
LIMIT
	-- A null limit means "no limit", so 0 means return all
	NULLIF(@limit_opt :: int, 0);

-- name: GetFoundationBuildsCreatedOrCompletedAfter :many
-- Returns the builds whose job was created or completed after the given
-- time, with the job's status.
SELECT
	foundation_build_with_user.id,
	foundation_build_with_user.foundation_id,
	foundation_build_with_user.foundation_version_id,
	foundation_build_with_user.job_id,
	foundation_build_with_user.action,
	provisioner_jobs.job_status,
	foundation_build_with_user.created_at
FROM
	provisioner_jobs
INNER JOIN
	foundation_build_with_user ON foundation_build_with_user.job_id = provisioner_jobs.id
WHERE
	provisioner_jobs.type = 'foundation_build'
	AND (
		provisioner_jobs.created_at > @created_after :: timestamptz
		OR provisioner_jobs.completed_at > @created_after :: timestamptz
	)
ORDER BY
	foundation_build_with_user.created_at ASC,
	foundation_build_with_user.id ASC;

-- name: GetFoundationBuildProvisionerStateByID :one
SELECT
	foundation_id,
	organization_id,
	provisioner_state,
	provisioner_state_key_id
FROM
	foundation_builds
WHERE
	id = @id :: uuid;

-- name: GetFoundationBuildPlanFileByID :one
SELECT
	foundation_id,
	organization_id,
	plan_file,
	plan_file_key_id
FROM
	foundation_builds
WHERE
	id = @id :: uuid;

-- name: GetFoundationBuildPlanDiffByID :one
SELECT
	foundation_id,
	organization_id,
	plan_diff,
	plan_diff_key_id
FROM
	foundation_builds
WHERE
	id = @id :: uuid;

-- name: GetFoundationBuildOutputsByID :one
SELECT
	foundation_id,
	organization_id,
	outputs,
	outputs_key_id
FROM
	foundation_builds
WHERE
	id = @id :: uuid;

-- name: GetFoundationJobPayloadSizes :one
-- Returns the sizes in bytes, as they are stored, of what the job of a build
-- of the given version carries: the version's files, the plan file of the
-- given Plan and the state of the given build. A build that is not named,
-- that is not a build of the version's foundation, or that holds no such
-- payload counts 0.
SELECT
	fv.foundation_id,
	fv.organization_id,
	octet_length(f.data) :: bigint AS version_files_bytes,
	COALESCE(
		(
			SELECT
				octet_length(pb.plan_file)
			FROM
				foundation_builds AS pb
			WHERE
				pb.id = sqlc.narg('plan_build_id') :: uuid
				AND pb.foundation_id = fv.foundation_id
		),
		0
	) :: bigint AS plan_file_bytes,
	COALESCE(
		(
			SELECT
				octet_length(sb.provisioner_state)
			FROM
				foundation_builds AS sb
			WHERE
				sb.id = sqlc.narg('state_build_id') :: uuid
				AND sb.foundation_id = fv.foundation_id
		),
		0
	) :: bigint AS state_bytes
FROM
	foundation_versions AS fv
INNER JOIN
	files AS f ON f.id = fv.file_id
WHERE
	fv.id = @foundation_version_id :: uuid;

-- name: HasFoundationBuildsUsingModuleFileInOrg :one
-- Reports whether a build of a foundation of the given organization names
-- the given file as the module archive of its Plan.
SELECT
	EXISTS (
		SELECT
			1
		FROM
			foundation_builds
		WHERE
			module_files_id = @file_id :: uuid
			AND organization_id = @organization_id :: uuid
	);

-- name: UpdateFoundationBuildInputStateBuildIDByID :exec
UPDATE
	foundation_builds
SET
	input_state_build_id = sqlc.narg('input_state_build_id') :: uuid,
	updated_at = @updated_at :: timestamptz
WHERE
	id = @id :: uuid;

-- name: UpdateFoundationBuildPlanResultByID :execrows
-- Writes the result of a Plan. A build of another action is left as it is.
-- An empty plan_file or plan_diff is stored as NULL, with a NULL key ID.
UPDATE
	foundation_builds
SET
	plan_file = NULLIF(@plan_file :: bytea, '' :: bytea),
	plan_file_key_id = CASE
		WHEN NULLIF(@plan_file :: bytea, '' :: bytea) IS NULL THEN NULL
		ELSE sqlc.narg('plan_file_key_id') :: text
	END,
	module_files_id = sqlc.narg('module_files_id') :: uuid,
	plan_summary = sqlc.narg('plan_summary') :: jsonb,
	plan_diff = NULLIF(sqlc.narg('plan_diff') :: text, ''),
	plan_diff_key_id = CASE
		WHEN NULLIF(sqlc.narg('plan_diff') :: text, '') IS NULL THEN NULL
		ELSE sqlc.narg('plan_diff_key_id') :: text
	END,
	updated_at = @updated_at :: timestamptz
WHERE
	id = @id :: uuid
	AND action = 'plan';

-- name: UpdateFoundationBuildStateAndOutputsByID :execrows
-- Writes the result of an Apply or a Destroy. A Plan is left as it is.
-- A build's state is written once: a provisioner_state is stored when the
-- build holds none, and leaves a stored one and its key ID as they are.
-- An empty provisioner_state or outputs leaves the stored value and its key
-- ID as they are.
UPDATE
	foundation_builds
SET
	provisioner_state = COALESCE(provisioner_state, NULLIF(@provisioner_state :: bytea, '' :: bytea)),
	provisioner_state_key_id = CASE
		WHEN provisioner_state IS NOT NULL THEN provisioner_state_key_id
		WHEN NULLIF(@provisioner_state :: bytea, '' :: bytea) IS NULL THEN provisioner_state_key_id
		ELSE sqlc.narg('provisioner_state_key_id') :: text
	END,
	outputs = COALESCE(NULLIF(@outputs :: bytea, '' :: bytea), outputs),
	outputs_key_id = CASE
		WHEN NULLIF(@outputs :: bytea, '' :: bytea) IS NULL THEN outputs_key_id
		ELSE sqlc.narg('outputs_key_id') :: text
	END,
	updated_at = @updated_at :: timestamptz
WHERE
	id = @id :: uuid
	AND action IN ('apply', 'destroy');

-- name: GetFoundationBuildPayloadsForUpdate :many
-- Returns a page of the builds, across the deployment, that hold a
-- provisioner_state, plan_file, plan_diff or outputs whose key ID is not
-- skip_key_id, ordered by id, and locks their rows. With a NULL skip_key_id
-- these are the builds that hold a payload with a key ID. A page holds at
-- most limit_count builds and stops before the stored size of its payloads
-- passes max_bytes, but always holds at least one build. Pass the last
-- returned id as after_id to fetch the next page. Used only by the dbcrypt
-- commands.
SELECT
	fb.id,
	fb.provisioner_state,
	fb.provisioner_state_key_id,
	fb.plan_file,
	fb.plan_file_key_id,
	fb.plan_diff,
	fb.plan_diff_key_id,
	fb.outputs,
	fb.outputs_key_id
FROM
	foundation_builds AS fb
WHERE
	fb.id IN (
		SELECT
			sized.id
		FROM
			(
				SELECT
					id,
					SUM(
						COALESCE(octet_length(provisioner_state), 0)
						+ COALESCE(octet_length(plan_file), 0)
						+ COALESCE(octet_length(plan_diff), 0)
						+ COALESCE(octet_length(outputs), 0)
					) OVER (ORDER BY id) AS running_bytes,
					ROW_NUMBER() OVER (ORDER BY id) AS page_row
				FROM
					foundation_builds
				WHERE
					id > @after_id :: uuid
					AND (
						(
							provisioner_state IS NOT NULL
							AND provisioner_state_key_id IS DISTINCT FROM sqlc.narg('skip_key_id') :: text
						)
						OR (
							plan_file IS NOT NULL
							AND plan_file_key_id IS DISTINCT FROM sqlc.narg('skip_key_id') :: text
						)
						OR (
							plan_diff IS NOT NULL
							AND plan_diff_key_id IS DISTINCT FROM sqlc.narg('skip_key_id') :: text
						)
						OR (
							outputs IS NOT NULL
							AND outputs_key_id IS DISTINCT FROM sqlc.narg('skip_key_id') :: text
						)
					)
				ORDER BY
					id
				LIMIT
					@limit_count :: int
			) AS sized
		WHERE
			sized.page_row = 1
			OR sized.running_bytes <= @max_bytes :: bigint
	)
ORDER BY
	fb.id
FOR NO KEY UPDATE OF fb;

-- name: UpdateEncryptedFoundationBuildPayloads :exec
-- Writes the provisioner_state, plan_file, plan_diff and outputs of a build of
-- any action, with their key IDs, and no other column. An empty value is stored
-- as NULL, with a NULL key ID. Used only by the dbcrypt commands.
UPDATE
	foundation_builds
SET
	provisioner_state = NULLIF(@provisioner_state :: bytea, '' :: bytea),
	provisioner_state_key_id = CASE
		WHEN NULLIF(@provisioner_state :: bytea, '' :: bytea) IS NULL THEN NULL
		ELSE sqlc.narg('provisioner_state_key_id') :: text
	END,
	plan_file = NULLIF(@plan_file :: bytea, '' :: bytea),
	plan_file_key_id = CASE
		WHEN NULLIF(@plan_file :: bytea, '' :: bytea) IS NULL THEN NULL
		ELSE sqlc.narg('plan_file_key_id') :: text
	END,
	plan_diff = NULLIF(sqlc.narg('plan_diff') :: text, ''),
	plan_diff_key_id = CASE
		WHEN NULLIF(sqlc.narg('plan_diff') :: text, '') IS NULL THEN NULL
		ELSE sqlc.narg('plan_diff_key_id') :: text
	END,
	outputs = NULLIF(@outputs :: bytea, '' :: bytea),
	outputs_key_id = CASE
		WHEN NULLIF(@outputs :: bytea, '' :: bytea) IS NULL THEN NULL
		ELSE sqlc.narg('outputs_key_id') :: text
	END
WHERE
	id = @id :: uuid;
