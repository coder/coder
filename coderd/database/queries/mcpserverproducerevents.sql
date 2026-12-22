-- name: InsertMCPServerProducerEvent :exec
-- Writes one event. With skip_repeat, the row is not written when the latest
-- event of the same type for the same resource has the same data, so a status
-- that is set again does not produce a second event. Callers that use it hold
-- a lock on the resource, so the latest event is the one with the highest id.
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
WHERE NOT (
    @skip_repeat::boolean
    AND EXISTS (
        SELECT 1 FROM (
            SELECT latest.data
            FROM mcp_server_producer_events AS latest
            WHERE latest.event_type = @event_type
                AND latest.resource_id = @resource_id
            ORDER BY latest.id DESC
            LIMIT 1
        ) AS latest
        WHERE latest.data = @data::jsonb
    )
);

-- name: GetMCPServerProducerEventsHead :one
-- last_seq is the last number given to an event. max_unnumbered_id is the
-- highest id of a committed event that has no number yet, or 0 when none has.
-- When it is 0, every committed event is at or before last_seq, so last_seq is
-- a cursor for "now".
SELECT
    counter.last_seq,
    COALESCE((
        SELECT MAX(id) FROM mcp_server_producer_events WHERE seq IS NULL
    ), 0)::bigint AS max_unnumbered_id
FROM
    mcp_server_producer_event_counter AS counter;

-- name: HasUnnumberedMCPServerProducerEvents :one
-- Reports whether a committed event with an id at or below max_id has no
-- number yet. Run after LockMCPServerProducerEventCounter in a READ COMMITTED
-- transaction, it sees what the previous holders of the lock numbered.
SELECT EXISTS (
    SELECT 1
    FROM mcp_server_producer_events
    WHERE seq IS NULL AND id <= @max_id::bigint
)::boolean AS unnumbered;

-- name: LockMCPServerProducerEventCounter :one
-- Makes numbering transactions run one at a time. It must be a statement of
-- its own, before NumberMCPServerProducerEvents in a READ COMMITTED
-- transaction: the next statement then takes its snapshot after the wait for
-- the lock and sees what the previous holder numbered.
SELECT
    last_seq
FROM
    mcp_server_producer_event_counter
FOR UPDATE;

-- name: NumberMCPServerProducerEvents :one
-- Numbers up to limit_count committed events that have no number yet, in id
-- order. The caller holds LockMCPServerProducerEventCounter. An event of a
-- transaction that is still open is not visible here: it gets a later number
-- once it commits. SKIP LOCKED leaves out rows that the retention purge is
-- deleting, so the two never wait for each other in a cycle.
WITH pending AS (
    SELECT
        locked.id,
        ROW_NUMBER() OVER (ORDER BY locked.id) AS position
    FROM (
        SELECT id
        FROM mcp_server_producer_events
        WHERE seq IS NULL
        ORDER BY id
        LIMIT @limit_count::int
        FOR UPDATE SKIP LOCKED
    ) AS locked
), numbered AS (
    UPDATE mcp_server_producer_events AS e
    SET seq = counter.last_seq + pending.position
    FROM pending, mcp_server_producer_event_counter AS counter
    WHERE e.id = pending.id
    RETURNING e.seq
)
UPDATE mcp_server_producer_event_counter
SET last_seq = last_seq + (SELECT COUNT(*) FROM numbered)
RETURNING last_seq, (SELECT COUNT(*) FROM numbered)::bigint AS numbered;

-- name: GetMCPServerProducerEventsAfter :many
-- Numbered events after the cursor, in delivery order.
SELECT
    *
FROM
    mcp_server_producer_events
WHERE
    event_type = @event_type
    AND seq > @after_seq::bigint
    AND created_at >= @created_after::timestamptz
ORDER BY
    seq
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
    e.seq::bigint AS seq,
    e.event_type,
    e.resource_id,
    e.data,
    e.created_at
FROM (
    SELECT id, seq, event_type, resource_id, data, created_at
    FROM mcp_server_producer_events
    WHERE
        event_type = @event_type
        AND seq > @after_seq::bigint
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
    e.seq
LIMIT
    @limit_count::int;

-- name: GetMCPServerProducerChatEventsAfter :many
-- GetMCPServerProducerWorkspaceEventsAfter for events about chats. dbauthz
-- injects the chat read filter, and a removed chat hides its events.
SELECT
    e.id,
    e.seq::bigint AS seq,
    e.event_type,
    e.resource_id,
    e.data,
    e.created_at
FROM (
    SELECT id, seq, event_type, resource_id, data, created_at
    FROM mcp_server_producer_events
    WHERE
        event_type = @event_type
        AND seq > @after_seq::bigint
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
    e.seq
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
