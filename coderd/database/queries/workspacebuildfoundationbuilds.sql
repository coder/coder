-- name: InsertWorkspaceBuildFoundationBuild :execrows
-- Pins the foundation build to the workspace build when the foundation build
-- is an apply of the foundation of the template of the build's workspace.
-- It writes nothing otherwise, and returns the number of rows it wrote.
INSERT INTO
	workspace_build_foundation_builds (
		workspace_build_id,
		foundation_id,
		foundation_build_id
	)
SELECT
	wb.id,
	fb.foundation_id,
	fb.id
FROM
	workspace_builds AS wb
	JOIN workspaces AS w ON w.id = wb.workspace_id
	JOIN templates AS t ON t.id = w.template_id
	JOIN foundation_builds AS fb ON fb.foundation_id = t.foundation_id
WHERE
	wb.id = @workspace_build_id :: uuid
	AND fb.id = @foundation_build_id :: uuid
	AND fb.action = 'apply' :: foundation_build_action;

-- name: CopyWorkspaceBuildFoundationBuilds :many
-- Copies every pin of the previous build, the build of the same workspace
-- with the build number one lower, to the workspace build.
INSERT INTO
	workspace_build_foundation_builds (
		workspace_build_id,
		foundation_id,
		foundation_build_id
	)
SELECT
	wb.id,
	pins.foundation_id,
	pins.foundation_build_id
FROM
	workspace_builds AS wb
	JOIN workspace_builds AS previous ON previous.workspace_id = wb.workspace_id
	AND previous.build_number = wb.build_number - 1
	JOIN workspace_build_foundation_builds AS pins ON pins.workspace_build_id = previous.id
WHERE
	wb.id = @workspace_build_id :: uuid
RETURNING
	*;

-- name: GetWorkspaceBuildFoundationBuildsByWorkspaceBuildIDs :many
SELECT
	*
FROM
	workspace_build_foundation_builds
WHERE
	workspace_build_id = ANY(@workspace_build_ids :: uuid [])
ORDER BY
	workspace_build_id ASC,
	foundation_id ASC;

-- name: UpdateWorkspaceBuildFoundationBuildsFromPreviousBuild :one
-- Gives a start whose job completed failed or canceled the pins of the
-- previous build, the build of the same workspace with the build number one
-- lower, when that build has a pin, the two builds' pins differ, and either
-- the start has no pin, or it has the previous build's template version and
-- an unchanged state. The state is unchanged when the two builds store the
-- same bytes, where NULL and zero bytes are both the empty state, or when
-- managed_resources_equal is true. The bytes are compared only when
-- managed_resources_equal is false. The previous build's pins are upserted
-- onto the build, and the build's pins of other foundations are removed.
-- It returns how many pins it removed and wrote, and whether every test but
-- the one of the state held.
WITH candidate AS (
	SELECT
		wb.id AS build_id,
		previous.id AS previous_build_id,
		tests.has_pin,
		tests.same_version,
		tests.pins_differ,
		CASE
			WHEN tests.has_pin
			AND tests.same_version
			AND tests.pins_differ
			AND NOT @managed_resources_equal :: boolean THEN COALESCE(wb.provisioner_state, '' :: bytea) = COALESCE(previous.provisioner_state, '' :: bytea)
			ELSE false
		END AS same_state_bytes
	FROM
		workspace_builds AS wb
		JOIN provisioner_jobs AS pj ON pj.id = wb.job_id
		JOIN workspace_builds AS previous ON previous.workspace_id = wb.workspace_id
		AND previous.build_number = wb.build_number - 1
		CROSS JOIN LATERAL (
			SELECT
				EXISTS (
					SELECT
						1
					FROM
						workspace_build_foundation_builds AS pin
					WHERE
						pin.workspace_build_id = wb.id
				) AS has_pin,
				wb.template_version_id = previous.template_version_id AS same_version,
				(
					EXISTS (
						SELECT
							foundation_id,
							foundation_build_id
						FROM
							workspace_build_foundation_builds
						WHERE
							workspace_build_id = previous.id
						EXCEPT
						SELECT
							foundation_id,
							foundation_build_id
						FROM
							workspace_build_foundation_builds
						WHERE
							workspace_build_id = wb.id
					)
					OR EXISTS (
						SELECT
							foundation_id,
							foundation_build_id
						FROM
							workspace_build_foundation_builds
						WHERE
							workspace_build_id = wb.id
						EXCEPT
						SELECT
							foundation_id,
							foundation_build_id
						FROM
							workspace_build_foundation_builds
						WHERE
							workspace_build_id = previous.id
					)
				) AS pins_differ
		) AS tests
	WHERE
		wb.id = @workspace_build_id :: uuid
		AND wb.transition = 'start' :: workspace_transition
		AND pj.completed_at IS NOT NULL
		AND pj.job_status IN (
			'failed' :: provisioner_job_status,
			'canceled' :: provisioner_job_status
		)
		AND EXISTS (
			SELECT
				1
			FROM
				workspace_build_foundation_builds AS previous_pin
			WHERE
				previous_pin.workspace_build_id = previous.id
		)
),
target AS (
	SELECT
		build_id,
		previous_build_id
	FROM
		candidate
	WHERE
		pins_differ
		AND (
			NOT has_pin
			OR (
				same_version
				AND (
					@managed_resources_equal :: boolean
					OR same_state_bytes
				)
			)
		)
),
removed AS (
	DELETE FROM
		workspace_build_foundation_builds AS pin
	USING
		target
	WHERE
		pin.workspace_build_id = target.build_id
		AND NOT EXISTS (
			SELECT
				1
			FROM
				workspace_build_foundation_builds AS previous_pin
			WHERE
				previous_pin.workspace_build_id = target.previous_build_id
				AND previous_pin.foundation_id = pin.foundation_id
		)
	RETURNING
		pin.foundation_id
),
written AS (
	INSERT INTO
		workspace_build_foundation_builds (
			workspace_build_id,
			foundation_id,
			foundation_build_id
		)
	SELECT
		target.build_id,
		previous_pin.foundation_id,
		previous_pin.foundation_build_id
	FROM
		target
		JOIN workspace_build_foundation_builds AS previous_pin ON previous_pin.workspace_build_id = target.previous_build_id
	ON CONFLICT (workspace_build_id, foundation_id) DO UPDATE
	SET
		foundation_build_id = EXCLUDED.foundation_build_id
	WHERE
		workspace_build_foundation_builds.foundation_build_id IS DISTINCT FROM EXCLUDED.foundation_build_id
	RETURNING
		foundation_id
)
SELECT
	(
		SELECT
			COUNT(*)
		FROM
			removed
	) :: integer AS removed,
	(
		SELECT
			COUNT(*)
		FROM
			written
	) :: integer AS written,
	EXISTS (
		SELECT
			1
		FROM
			candidate
		WHERE
			pins_differ
			AND (
				NOT has_pin
				OR same_version
			)
	) AS all_but_state_held;
