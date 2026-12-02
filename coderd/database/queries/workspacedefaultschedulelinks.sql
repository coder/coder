-- name: LinkWorkspaceToDefaultSchedule :exec
INSERT INTO
	workspace_default_schedule_links (workspace_id)
VALUES
	(@workspace_id)
ON CONFLICT (workspace_id) DO NOTHING;

-- name: UnlinkWorkspaceFromDefaultSchedule :exec
DELETE FROM
	workspace_default_schedule_links
WHERE
	workspace_id = @workspace_id;

-- name: GetDefaultScheduleLinkedWorkspaceIDs :many
-- Returns the non-deleted workspaces of an owner that follow the owner's
-- default workspace schedule.
SELECT
	l.workspace_id
FROM
	workspace_default_schedule_links l
JOIN
	workspaces w ON w.id = l.workspace_id
WHERE
	w.owner_id = @owner_id
	AND NOT w.deleted
ORDER BY
	l.workspace_id;
