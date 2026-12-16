-- name: InsertFoundationVersion :one
-- The version takes the next version_number of its foundation. Callers hold
-- the foundation's row lock (GetFoundationByIDForUpdate) in a read committed
-- transaction, so two inserts for one foundation cannot read the same number.
INSERT INTO
	foundation_versions (
		id,
		version_number,
		foundation_id,
		organization_id,
		"name",
		message,
		file_id,
		created_by,
		created_at
	)
VALUES
	(
		@id :: uuid,
		(
			SELECT
				COALESCE(MAX(version_number), 0) + 1
			FROM
				foundation_versions
			WHERE
				foundation_id = @foundation_id :: uuid
		),
		@foundation_id :: uuid,
		@organization_id :: uuid,
		@name,
		@message,
		@file_id :: uuid,
		@created_by :: uuid,
		@created_at :: timestamptz
	)
RETURNING
	*;

-- name: GetFoundationVersionByID :one
SELECT
	*
FROM
	foundation_versions
WHERE
	id = @id :: uuid;

-- name: GetFoundationVersionsByIDs :many
SELECT
	*
FROM
	foundation_versions
WHERE
	id = ANY(@ids :: uuid[])
ORDER BY
	foundation_id ASC,
	version_number DESC;

-- name: GetFoundationVersionByFoundationIDAndName :one
SELECT
	*
FROM
	foundation_versions
WHERE
	foundation_id = @foundation_id :: uuid
	AND "name" = @name;

-- name: GetFoundationVersionByFoundationIDAndVersionNumber :one
SELECT
	*
FROM
	foundation_versions
WHERE
	foundation_id = @foundation_id :: uuid
	AND version_number = @version_number :: integer;

-- name: GetFoundationVersionsByFoundationID :many
SELECT
	*
FROM
	foundation_versions
WHERE
	foundation_id = @foundation_id :: uuid
	AND CASE
		-- The pagination cursor is the last ID of the previous page. Versions
		-- are listed newest first, so the next page holds lower numbers.
		WHEN @after_id :: uuid != '00000000-0000-0000-0000-000000000000' :: uuid THEN (
			version_number < (
				SELECT
					cursor_version.version_number
				FROM
					foundation_versions AS cursor_version
				WHERE
					cursor_version.id = @after_id :: uuid
					AND cursor_version.foundation_id = @foundation_id :: uuid
			)
		)
		ELSE true
	END
ORDER BY
	version_number DESC OFFSET @offset_opt
LIMIT
	-- A null limit means "no limit", so 0 means return all
	NULLIF(@limit_opt :: int, 0);

-- name: GetFoundationVersionsCreatedAfter :many
SELECT
	*
FROM
	foundation_versions
WHERE
	created_at > @created_after :: timestamptz
ORDER BY
	created_at ASC,
	id ASC;
