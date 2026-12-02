-- Workspaces listed here follow their owner's default workspace schedule.
-- Saving the default rewrites their autostart schedule and TTL.
CREATE TABLE workspace_default_schedule_links (
	workspace_id uuid PRIMARY KEY REFERENCES workspaces (id) ON DELETE CASCADE,
	created_at timestamp with time zone NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE workspace_default_schedule_links IS 'Workspaces that follow their owner''s default workspace schedule.';
