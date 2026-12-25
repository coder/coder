-- name: InsertWorkspaceAccessRequest :one
INSERT INTO workspace_access_requests (
	id,
	workspace_id,
	organization_id,
	requester_id,
	reason,
	duration,
	created_at
)
VALUES (
	@id,
	@workspace_id,
	@organization_id,
	@requester_id,
	@reason,
	@duration,
	@created_at
)
RETURNING
	*;

-- name: GetWorkspaceAccessRequestByID :one
SELECT
	*
FROM
	workspace_access_requests
WHERE
	id = @id;

-- name: GetWorkspaceAccessRequestsByWorkspaceID :many
SELECT
	*
FROM
	workspace_access_requests
WHERE
	workspace_id = @workspace_id
ORDER BY
	created_at DESC,
	id;

-- name: GetWorkspaceAccessRequestsForUser :many
-- Returns the requests the user made and the requests for workspaces the
-- user owns, newest first.
SELECT
	workspace_access_requests.*
FROM
	workspace_access_requests
	JOIN workspaces ON workspaces.id = workspace_access_requests.workspace_id
WHERE
	workspace_access_requests.requester_id = @user_id
	OR workspaces.owner_id = @user_id
ORDER BY
	workspace_access_requests.created_at DESC,
	workspace_access_requests.id;
