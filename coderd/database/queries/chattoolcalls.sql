-- name: DispatchChatToolCall :one
WITH fence AS (
    SELECT id
    FROM chats
    WHERE id = @chat_id::uuid
      AND status = 'running'
      AND NOT archived
      AND runner_id = @runner_id::uuid
      AND history_version = @history_version::bigint
    FOR SHARE
),
inserted AS (
    INSERT INTO chat_tool_calls (
        id, chat_id, message_id, tool_name, status, recovery_class,
        dispatched_at, deadline_at, started_at
    )
    SELECT
        @id::uuid,
        fence.id,
        @message_id::bigint,
        @tool_name::text,
        'dispatched'::chat_tool_call_status,
        @recovery_class::text,
        statement_timestamp(),
        statement_timestamp() + (@budget_ms::bigint || ' ms')::interval,
        @started_at::timestamptz
    FROM fence
    WHERE @allow_insert::bool
    ON CONFLICT (id) DO NOTHING
    RETURNING
        id, chat_id, message_id, tool_name, status, recovery_class,
        dispatched_at, deadline_at, started_at, completed_at, result, updated_at,
        true AS inserted
),
resumed AS (
    UPDATE chat_tool_calls ctc
    SET
        started_at = @started_at::timestamptz,
        updated_at = statement_timestamp()
    FROM fence
    WHERE ctc.id = @id::uuid
      AND ctc.chat_id = fence.id
      AND ctc.status = 'dispatched'
      AND @allow_insert::bool
      AND NOT EXISTS (SELECT 1 FROM inserted)
    RETURNING
        ctc.id, ctc.chat_id, ctc.message_id, ctc.tool_name, ctc.status, ctc.recovery_class,
        ctc.dispatched_at, ctc.deadline_at, ctc.started_at, ctc.completed_at, ctc.result, ctc.updated_at,
        false AS inserted
),
existing AS (
    SELECT
        ctc.id, ctc.chat_id, ctc.message_id, ctc.tool_name, ctc.status, ctc.recovery_class,
        ctc.dispatched_at, ctc.deadline_at, ctc.started_at, ctc.completed_at, ctc.result, ctc.updated_at,
        false AS inserted
    FROM chat_tool_calls ctc
    INNER JOIN fence ON ctc.chat_id = fence.id
    WHERE ctc.id = @id::uuid
      AND NOT EXISTS (SELECT 1 FROM inserted)
      AND NOT EXISTS (SELECT 1 FROM resumed)
    FOR SHARE OF ctc
),
row_out AS (
    SELECT
        id, chat_id, message_id, tool_name, status, recovery_class,
        dispatched_at, deadline_at, started_at, completed_at, result, updated_at,
        inserted
    FROM inserted
    UNION ALL
    SELECT
        id, chat_id, message_id, tool_name, status, recovery_class,
        dispatched_at, deadline_at, started_at, completed_at, result, updated_at,
        inserted
    FROM resumed
    UNION ALL
    SELECT
        id, chat_id, message_id, tool_name, status, recovery_class,
        dispatched_at, deadline_at, started_at, completed_at, result, updated_at,
        inserted
    FROM existing
)
SELECT
    row_out.id,
    row_out.chat_id,
    row_out.message_id,
    row_out.tool_name,
    row_out.status,
    row_out.recovery_class,
    row_out.dispatched_at,
    row_out.deadline_at,
    row_out.started_at,
    row_out.completed_at,
    row_out.result,
    row_out.updated_at,
    (row_out.id IS NOT NULL)::bool AS found,
    COALESCE(row_out.inserted, false)::bool AS inserted,
    statement_timestamp()::timestamptz AS db_now
FROM fence
LEFT JOIN row_out ON true;

-- name: CompleteChatToolCall :one
WITH updated AS (
    UPDATE chat_tool_calls
    SET
        status = 'completed',
        result = @result::jsonb,
        completed_at = @completed_at,
        updated_at = statement_timestamp()
    WHERE id = @id::uuid
      AND status = 'dispatched'
    RETURNING
        id, chat_id, message_id, tool_name, status, recovery_class,
        dispatched_at, deadline_at, started_at, completed_at, result, updated_at,
        true AS applied
),
existing AS (
    SELECT
        id, chat_id, message_id, tool_name, status, recovery_class,
        dispatched_at, deadline_at, started_at, completed_at, result, updated_at,
        false AS applied
    FROM chat_tool_calls
    WHERE id = @id::uuid
      AND NOT EXISTS (SELECT 1 FROM updated)
    FOR SHARE
)
SELECT
    id, chat_id, message_id, tool_name, status, recovery_class,
    dispatched_at, deadline_at, started_at, completed_at, result, updated_at,
    applied
FROM updated
UNION ALL
SELECT
    id, chat_id, message_id, tool_name, status, recovery_class,
    dispatched_at, deadline_at, started_at, completed_at, result, updated_at,
    applied
FROM existing;

-- name: GetChatToolCallsByMessage :many
SELECT
    id, chat_id, message_id, tool_name, status, recovery_class,
    dispatched_at, deadline_at, started_at, completed_at, result, updated_at
FROM chat_tool_calls
WHERE chat_id = @chat_id::uuid
  AND message_id = @message_id::bigint;

-- name: CommitChatToolCallsByMessage :exec
UPDATE chat_tool_calls
SET
    status = 'committed',
    result = NULL,
    updated_at = statement_timestamp()
WHERE chat_id = @chat_id::uuid
  AND message_id = @message_id::bigint
  AND status IN ('dispatched', 'completed');

-- name: CloseChatToolCallsByMessage :many
WITH locked AS (
    SELECT
        id, chat_id, message_id, tool_name, status, recovery_class,
        dispatched_at, deadline_at, started_at, completed_at, result, updated_at
    FROM chat_tool_calls
    WHERE chat_id = @chat_id::uuid
      AND message_id = @message_id::bigint
      AND status IN ('dispatched', 'completed')
    FOR UPDATE
),
updated AS (
    UPDATE chat_tool_calls ctc
    SET
        status = CASE
            WHEN locked.status = 'completed' THEN 'committed'::chat_tool_call_status
            ELSE 'canceled'::chat_tool_call_status
        END,
        result = NULL,
        updated_at = statement_timestamp()
    FROM locked
    WHERE ctc.id = locked.id
)
SELECT
    id, chat_id, message_id, tool_name, status, recovery_class,
    dispatched_at, deadline_at, started_at, completed_at, result, updated_at
FROM locked;

-- name: CancelChatToolCallsForChatAfterMessage :exec
UPDATE chat_tool_calls
SET
    status = 'canceled',
    result = NULL,
    updated_at = statement_timestamp()
WHERE chat_id = @chat_id::uuid
  AND message_id >= @min_message_id::bigint
  AND status IN ('dispatched', 'completed');

-- name: DeleteOldTerminalChatToolCalls :execrows
WITH deletable AS (
    SELECT id
    FROM chat_tool_calls
    WHERE status IN ('committed', 'canceled')
      AND updated_at < @before_time::timestamptz
    ORDER BY updated_at ASC
    LIMIT @limit_count::int
)
DELETE FROM chat_tool_calls
USING deletable
WHERE chat_tool_calls.id = deletable.id;
