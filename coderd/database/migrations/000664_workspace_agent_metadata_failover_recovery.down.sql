ALTER TABLE workspace_agent_logs SET UNLOGGED;

ALTER TABLE workspace_agents
    DROP COLUMN metadata_definitions;
