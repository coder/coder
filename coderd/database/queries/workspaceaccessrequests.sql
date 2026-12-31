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

-- name: AnswerWorkspaceAccessRequest :one
-- Moves a waiting request to its answered status. It returns no row when
-- the request is no longer waiting, so two answers cannot both succeed.
UPDATE
	workspace_access_requests
SET
	status = @status,
	answered_at = @answered_at,
	answered_by = @answered_by,
	share_expires_at = @share_expires_at
WHERE
	id = @id
	AND status = 'waiting'
RETURNING
	*;

-- name: EndWorkspaceAccessRequestShares :many
-- Records that the access given by accepted requests for one workspace was
-- removed, for the given requesters or for all of them.
UPDATE
	workspace_access_requests
SET
	share_ended_at = @ended_at,
	share_end_cause = @cause
WHERE
	workspace_id = @workspace_id
	AND status = 'accepted'
	AND share_ended_at IS NULL
	AND (@all_requesters :: boolean OR requester_id = ANY(@requester_ids :: uuid[]))
RETURNING
	*;

-- name: TimeOutWorkspaceAccessRequests :many
UPDATE
	workspace_access_requests
SET
	status = 'timed_out',
	answered_at = @now
WHERE
	status = 'waiting'
	AND created_at <= @created_before
RETURNING
	*;

-- name: CloseWorkspaceAccessRequestsOfDeletedWorkspaces :many
-- Closes the open requests of deleted workspaces. A waiting request gets
-- the status workspace_deleted. An accepted request whose access was not
-- yet removed gets its end recorded with the cause workspace_deleted.
UPDATE
	workspace_access_requests
SET
	status = CASE
		WHEN workspace_access_requests.status = 'waiting' THEN 'workspace_deleted'::workspace_access_request_status
		ELSE workspace_access_requests.status
	END,
	answered_at = CASE
		WHEN workspace_access_requests.status = 'waiting' THEN @now::timestamptz
		ELSE workspace_access_requests.answered_at
	END,
	share_ended_at = CASE
		WHEN workspace_access_requests.status = 'accepted' THEN @now::timestamptz
		ELSE workspace_access_requests.share_ended_at
	END,
	share_end_cause = CASE
		WHEN workspace_access_requests.status = 'accepted' THEN 'workspace_deleted'::workspace_share_end_cause
		ELSE workspace_access_requests.share_end_cause
	END
FROM
	workspaces
WHERE
	workspaces.id = workspace_access_requests.workspace_id
	AND workspaces.deleted = true
	AND (
		workspace_access_requests.status = 'waiting'
		OR (
			workspace_access_requests.status = 'accepted'
			AND workspace_access_requests.share_ended_at IS NULL
		)
	)
RETURNING
	workspace_access_requests.*;
