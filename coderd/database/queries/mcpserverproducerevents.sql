-- name: InsertMCPServerProducerEvent :exec
-- Writes one event. With skip_repeat, the row is not written when the latest
-- event of the same type for the same resource has the same data, so a status
-- that is set again does not produce a second event. Latest is in the order
-- that readers deliver, (xid, id), so the check compares with the event that
-- a reader saw last.
--
-- The row is written only when the organization records the type and the
-- owner turned it on in that organization. The check is part of the
-- statement, so a change to either setting applies to the next write.
INSERT INTO mcp_server_producer_events (
    event_type,
    organization_id,
    owner_id,
    resource_id,
    data
)
SELECT
    @event_type,
    @organization_id,
    @owner_id,
    @resource_id,
    @data
WHERE EXISTS (
    SELECT 1
    FROM organizations AS org
    JOIN organization_member_mcp_event_types AS opt_in
        ON opt_in.organization_id = org.id
        AND opt_in.user_id = @owner_id
        AND opt_in.event_type = @event_type
    WHERE org.id = @organization_id
        AND @event_type = ANY(org.mcp_event_types)
)
AND NOT (
    @skip_repeat::boolean
    AND EXISTS (
        SELECT 1 FROM (
            SELECT latest.data
            FROM mcp_server_producer_events AS latest
            WHERE latest.event_type = @event_type
                AND latest.resource_id = @resource_id
            ORDER BY latest.xid DESC, latest.id DESC
            LIMIT 1
        ) AS latest
        WHERE latest.data = @data::jsonb
    )
);

-- name: GetMCPServerProducerEventsHead :one
-- xmin is the oldest transaction that may still commit. Every row with a
-- smaller xid is visible or will never exist, so (xmin, 0) is a cursor for
-- "now". xmax is the next xid to be assigned. A cursor past xmax comes from
-- another cluster, for example before a restore from a dump.
SELECT
    pg_snapshot_xmin(snapshot)::text::bigint AS xmin,
    pg_snapshot_xmax(snapshot)::text::bigint AS xmax
FROM
    pg_current_snapshot() AS snapshot;

-- name: GetMCPServerProducerEventsAfter :many
-- Rows after the cursor whose writing transaction is older than every
-- transaction still in progress. A row of a transaction that is still open
-- waits for the next read instead of being skipped.
SELECT
    *
FROM
    mcp_server_producer_events
WHERE
    event_type = @event_type
    AND (xid, id) > (@after_xid::bigint, @after_id::bigint)
    AND xid < pg_snapshot_xmin(pg_current_snapshot())::text::bigint
    AND created_at >= @created_after::timestamptz
ORDER BY
    xid, id
LIMIT
    @limit_count::int;

-- name: GetMCPServerProducerWorkspaceEventsAfter :many
-- The rows of GetMCPServerProducerEventsAfter whose workspace the caller can
-- read, after the optional filters: resource_id (the nil UUID matches every
-- workspace) and data_match, a JSON object that the payload must contain.
-- dbauthz injects the workspace read filter. A deleted workspace is still
-- readable, so the build that deleted it is still delivered. The subquery
-- leaves out the outbox owner_id and organization_id columns, because the
-- injected filter names owner_id without a table.
SELECT
    e.id,
    e.xid,
    e.event_type,
    e.resource_id,
    e.data,
    e.created_at
FROM (
    SELECT id, xid, event_type, resource_id, data, created_at
    FROM mcp_server_producer_events
    WHERE
        event_type = @event_type
        AND (xid, id) > (@after_xid::bigint, @after_id::bigint)
        AND xid < pg_snapshot_xmin(pg_current_snapshot())::text::bigint
        AND created_at >= @created_after::timestamptz
        AND (@resource_id::uuid = '00000000-0000-0000-0000-000000000000'::uuid OR resource_id = @resource_id::uuid)
        AND data @> @data_match::jsonb
) AS e
JOIN workspaces_expanded AS workspaces ON workspaces.id = e.resource_id
WHERE
    true
    -- Authorize Filter clause will be injected below in
    -- GetAuthorizedMCPServerProducerWorkspaceEventsAfter.
    -- @authorize_filter
ORDER BY
    e.xid, e.id
LIMIT
    @limit_count::int;

-- name: GetMCPServerProducerChatEventsAfter :many
-- GetMCPServerProducerWorkspaceEventsAfter for events about chats. dbauthz
-- injects the chat read filter, and a removed chat hides its events.
SELECT
    e.id,
    e.xid,
    e.event_type,
    e.resource_id,
    e.data,
    e.created_at
FROM (
    SELECT id, xid, event_type, resource_id, data, created_at
    FROM mcp_server_producer_events
    WHERE
        event_type = @event_type
        AND (xid, id) > (@after_xid::bigint, @after_id::bigint)
        AND xid < pg_snapshot_xmin(pg_current_snapshot())::text::bigint
        AND created_at >= @created_after::timestamptz
        AND (@resource_id::uuid = '00000000-0000-0000-0000-000000000000'::uuid OR resource_id = @resource_id::uuid)
        AND data @> @data_match::jsonb
) AS e
JOIN chats_expanded ON chats_expanded.id = e.resource_id
WHERE
    true
    -- Authorize Filter clause will be injected below in
    -- GetAuthorizedMCPServerProducerChatEventsAfter.
    -- @authorize_filter
ORDER BY
    e.xid, e.id
LIMIT
    @limit_count::int;

-- name: DeleteOldMCPServerProducerEvents :execrows
-- Deletes up to limit_count events created before before_time. Readers never
-- deliver an event older than one day, so older rows only serve the
-- truncated check and the repeat check of the insert.
DELETE FROM mcp_server_producer_events
WHERE id IN (
    SELECT id
    FROM mcp_server_producer_events
    WHERE created_at < @before_time::timestamptz
    ORDER BY id
    LIMIT @limit_count::int
);

-- name: GetMCPServerProducerEventsPendingAge :one
-- The age in seconds of the oldest committed event of a type that readers
-- cannot see yet, because a transaction older than its own is still open.
-- 0 when no event waits. A value that grows means a long transaction
-- holds back delivery.
SELECT
    COALESCE(EXTRACT(EPOCH FROM (now() - MIN(created_at))), 0)::float8 AS pending_age_seconds
FROM
    mcp_server_producer_events
WHERE
    event_type = @event_type
    AND xid >= pg_snapshot_xmin(pg_current_snapshot())::text::bigint;

-- name: GetMCPEventTypesForUser :many
-- Returns each MCP event type that an organization of the user records, and
-- whether the user turned it on in at least one organization that records
-- it.
SELECT
    enabled.event_type::text AS event_type,
    bool_or(opt_in.user_id IS NOT NULL)::boolean AS opted_in
FROM organization_members AS member
JOIN organizations AS org
    ON org.id = member.organization_id
    AND NOT org.deleted
CROSS JOIN LATERAL unnest(org.mcp_event_types) AS enabled(event_type)
LEFT JOIN organization_member_mcp_event_types AS opt_in
    ON opt_in.organization_id = member.organization_id
    AND opt_in.user_id = member.user_id
    AND opt_in.event_type = enabled.event_type
WHERE member.user_id = @user_id::uuid
GROUP BY enabled.event_type
ORDER BY enabled.event_type;

-- name: GetOrganizationMemberMCPEventTypes :many
-- Returns the MCP event types that a member turned on, including types that
-- the organization has off.
SELECT event_type
FROM organization_member_mcp_event_types
WHERE organization_id = @organization_id::uuid AND user_id = @user_id::uuid
ORDER BY event_type;

-- name: InsertOrganizationMemberMCPEventType :exec
INSERT INTO organization_member_mcp_event_types (organization_id, user_id, event_type)
VALUES (@organization_id::uuid, @user_id::uuid, @event_type::text)
ON CONFLICT DO NOTHING;

-- name: DeleteOrganizationMemberMCPEventType :exec
DELETE FROM organization_member_mcp_event_types
WHERE organization_id = @organization_id::uuid
    AND user_id = @user_id::uuid
    AND event_type = @event_type::text;
