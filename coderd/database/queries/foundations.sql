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
