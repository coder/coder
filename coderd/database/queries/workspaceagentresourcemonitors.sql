-- name: FetchVolumesResourceMonitorsUpdatedAfter :many
SELECT
	*
FROM
	workspace_agent_volume_resource_monitors
WHERE
	updated_at > $1;

-- name: FetchMemoryResourceMonitorsUpdatedAfter :many
SELECT
	*
FROM
	workspace_agent_memory_resource_monitors
WHERE
	updated_at > $1;

-- name: FetchMemoryResourceMonitorsByAgentID :one
SELECT
	*
FROM
	workspace_agent_memory_resource_monitors
WHERE
	agent_id = $1;

-- name: FetchVolumesResourceMonitorsByAgentID :many
SELECT
	*
FROM
	workspace_agent_volume_resource_monitors
WHERE
	agent_id = $1;

-- name: InsertMemoryResourceMonitor :one
INSERT INTO
	workspace_agent_memory_resource_monitors (
		agent_id,
		enabled,
		state,
		threshold,
		created_at,
		updated_at,
		debounced_until
	)
VALUES
	($1, $2, $3, $4, $5, $6, $7) RETURNING *;

-- name: InsertVolumeResourceMonitor :one
INSERT INTO
	workspace_agent_volume_resource_monitors (
		agent_id,
		path,
		enabled,
		state,
		threshold,
		created_at,
		updated_at,
		debounced_until
	)
VALUES
	($1, $2, $3, $4, $5, $6, $7, $8) RETURNING *;

-- name: UpdateMemoryResourceMonitor :exec
-- Skips the row write when state and debounced_until already match and
-- updated_at is newer than heartbeat_before. The comparison runs against the
-- stored row, so the outcome matches an unconditional update for every field
-- except how often updated_at advances.
UPDATE workspace_agent_memory_resource_monitors
SET
	updated_at = @updated_at,
	state = @state,
	debounced_until = @debounced_until
WHERE
	agent_id = @agent_id
	AND (
		state != @state
		OR debounced_until != @debounced_until
		OR updated_at <= @heartbeat_before
	);

-- name: UpdateVolumeResourceMonitor :exec
-- See UpdateMemoryResourceMonitor for the write guard semantics.
UPDATE workspace_agent_volume_resource_monitors
SET
	updated_at = @updated_at,
	state = @state,
	debounced_until = @debounced_until
WHERE
	agent_id = @agent_id
	AND path = @path
	AND (
		state != @state
		OR debounced_until != @debounced_until
		OR updated_at <= @heartbeat_before
	);
