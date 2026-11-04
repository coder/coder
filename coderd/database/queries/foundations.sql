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
