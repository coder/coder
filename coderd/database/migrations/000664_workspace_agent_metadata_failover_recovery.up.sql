-- workspace_agent_metadata is UNLOGGED because it is updated every few
-- seconds by every agent. Postgres truncates UNLOGGED tables during crash
-- recovery and they are not replicated, so a switchover or failover leaves
-- the table empty. The values are cheap to regenerate, but the metadata
-- definitions (key, display name, script, interval, timeout and order) are
-- only written when the workspace is built. Keep a durable copy of the
-- definitions on workspace_agents, which is logged and replicated, so coderd
-- can restore the rows when the agent reconnects.
ALTER TABLE workspace_agents
    ADD COLUMN metadata_definitions jsonb;

COMMENT ON COLUMN workspace_agents.metadata_definitions IS 'Durable copy of the metadata definitions configured for this agent. Used to restore rows in the UNLOGGED workspace_agent_metadata table after a Postgres failover or switchover.';

-- Backfill definitions from existing rows. This is best effort: on a promoted
-- replica the unlogged table may already be empty, in which case the agent
-- restores its definitions the next time it connects.
UPDATE
    workspace_agents wa
SET
    metadata_definitions = COALESCE((
        SELECT
            jsonb_agg(jsonb_build_object(
                'key', wam.key,
                'display_name', wam.display_name,
                'script', wam.script,
                'timeout', wam.timeout,
                'interval', wam.interval,
                'display_order', wam.display_order
            ) ORDER BY wam.display_order, wam.key)
        FROM
            workspace_agent_metadata wam
        WHERE
            wam.workspace_agent_id = wa.id
    ), '[]'::jsonb)
WHERE
    EXISTS (
        SELECT
            1
        FROM
            workspace_agent_metadata wam
        WHERE
            wam.workspace_agent_id = wa.id
    );

-- Startup logs are bounded (logs_length is capped at 1 MiB per agent) and are
-- the primary source of truth when debugging a workspace after a failover.
-- Keeping them logged avoids losing every log line on a primary change.
ALTER TABLE workspace_agent_logs SET LOGGED;
