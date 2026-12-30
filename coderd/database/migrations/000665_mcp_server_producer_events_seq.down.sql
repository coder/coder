DROP TABLE mcp_server_producer_event_counter;

DROP INDEX mcp_server_producer_events_type_resource_id_idx;
DROP INDEX mcp_server_producer_events_unnumbered_idx;
DROP INDEX mcp_server_producer_events_type_resource_seq_idx;
DROP INDEX mcp_server_producer_events_type_seq_idx;
ALTER TABLE mcp_server_producer_events DROP COLUMN seq;

ALTER TABLE mcp_server_producer_events ADD COLUMN xid bigint NOT NULL DEFAULT (pg_current_xact_id()::text::bigint);
CREATE INDEX mcp_server_producer_events_type_xid_id_idx ON mcp_server_producer_events (event_type, xid, id);
CREATE INDEX mcp_server_producer_events_type_resource_id_idx ON mcp_server_producer_events (event_type, resource_id, xid DESC, id DESC);
