CREATE TYPE chat_tool_call_status AS ENUM (
    'dispatched',
    'completed',
    'canceled',
    'committed'
);

CREATE TABLE chat_tool_calls (
    id              uuid PRIMARY KEY,
    chat_id         uuid NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    message_id      bigint NOT NULL,
    tool_name       text NOT NULL,
    status          chat_tool_call_status NOT NULL,
    recovery_class  text NOT NULL,
    dispatched_at   timestamptz NOT NULL,
    deadline_at     timestamptz NOT NULL,
    started_at      timestamptz NOT NULL,
    completed_at    timestamptz,
    result          jsonb,
    updated_at      timestamptz NOT NULL DEFAULT statement_timestamp()
);

CREATE INDEX idx_chat_tool_calls_chat_message ON chat_tool_calls (chat_id, message_id);
CREATE INDEX idx_chat_tool_calls_purge ON chat_tool_calls (updated_at)
    WHERE status IN ('committed', 'canceled');
