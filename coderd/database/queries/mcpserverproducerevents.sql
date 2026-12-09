-- name: InsertMCPServerProducerEvent :exec
INSERT INTO mcp_server_producer_events (
    event_type,
    organization_id,
    owner_id,
    resource_id,
    data
) VALUES (
    @event_type,
    @organization_id,
    @owner_id,
    @resource_id,
    @data
);

-- name: GetMCPServerProducerEventsHead :one
-- The oldest transaction that may still commit. Every row with a smaller xid
-- is visible or will never exist, so (xmin, 0) is a cursor for "now".
SELECT pg_snapshot_xmin(pg_current_snapshot())::text::bigint AS xmin;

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
