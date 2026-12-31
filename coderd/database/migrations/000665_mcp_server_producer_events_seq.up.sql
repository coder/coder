-- Readers of mcp_server_producer_events used to page in (xid, id) order and to
-- see a row only after every older transaction of the Postgres cluster had
-- ended, so one long transaction, even in another database, held back every
-- event. coderd now numbers the events that have committed, one numbering
-- transaction at a time, and readers page by that number. An event that
-- commits late gets a later number, so it is never skipped and nothing waits
-- for it.
ALTER TABLE mcp_server_producer_events ADD COLUMN seq bigint;

COMMENT ON COLUMN mcp_server_producer_events.seq IS 'Position in the delivery order. NULL until coderd numbers the event after it commits.';

DROP INDEX mcp_server_producer_events_type_xid_id_idx;
DROP INDEX mcp_server_producer_events_type_resource_id_idx;
ALTER TABLE mcp_server_producer_events DROP COLUMN xid;

-- Serves events/poll: rows of one type after a cursor. Rows enter it when
-- they get their number, so an insert does not write to it.
CREATE UNIQUE INDEX mcp_server_producer_events_type_seq_idx ON mcp_server_producer_events (event_type, seq) WHERE seq IS NOT NULL;
-- Serves events/poll with a resource filter: rows of one resource after a
-- cursor.
CREATE INDEX mcp_server_producer_events_type_resource_seq_idx ON mcp_server_producer_events (event_type, resource_id, seq) WHERE seq IS NOT NULL;
-- Serves the numbering: committed events that have no number yet.
CREATE INDEX mcp_server_producer_events_unnumbered_idx ON mcp_server_producer_events (id) WHERE seq IS NULL;
-- Serves the repeat check on insert: the latest event of one resource.
CREATE INDEX mcp_server_producer_events_type_resource_id_idx ON mcp_server_producer_events (event_type, resource_id, id DESC);

-- A table and not a sequence: the lock on its only row makes the numbering
-- transactions run one at a time, and a rolled back one leaves no gap.
CREATE TABLE mcp_server_producer_event_counter (
    id boolean PRIMARY KEY DEFAULT true CHECK (id),
    last_seq bigint NOT NULL DEFAULT 0
);

COMMENT ON TABLE mcp_server_producer_event_counter IS 'Holds one row: the last seq given to a row of mcp_server_producer_events.';

INSERT INTO mcp_server_producer_event_counter DEFAULT VALUES;
