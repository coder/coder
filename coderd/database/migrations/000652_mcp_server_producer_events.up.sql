-- mcp_server_producer_events is the outbox of the Coder MCP server when it
-- produces MCP Events. coderd writes a row only when the
-- mcp-server-producer-events experiment is enabled. Readers page in (xid, id)
-- order and see a row only after every older transaction has ended, so a late
-- commit is never skipped.
CREATE TABLE mcp_server_producer_events (
    id bigserial PRIMARY KEY,
    -- xid is the 64-bit ID of the writing transaction.
    xid bigint NOT NULL DEFAULT (pg_current_xact_id()::text::bigint),
    event_type text NOT NULL,
    organization_id uuid NOT NULL,
    owner_id uuid NOT NULL,
    -- resource_id identifies the row whose read permission gates the event,
    -- for example the workspace or the chat.
    resource_id uuid NOT NULL,
    data jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamp with time zone NOT NULL DEFAULT now()
);

COMMENT ON TABLE mcp_server_producer_events IS 'Outbox of MCP Events that the Coder MCP server produces.';

CREATE INDEX mcp_server_producer_events_type_xid_id_idx ON mcp_server_producer_events (event_type, xid, id);
CREATE INDEX mcp_server_producer_events_created_at_idx ON mcp_server_producer_events (created_at);
