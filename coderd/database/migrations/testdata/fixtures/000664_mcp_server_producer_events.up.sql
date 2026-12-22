INSERT INTO mcp_server_producer_events (event_type, organization_id, owner_id, resource_id, data)
SELECT
    'workspace.build.completed', w.organization_id, w.owner_id, w.id,
    jsonb_build_object('workspace_id', w.id, 'template_id', w.template_id, 'transition', 'start', 'status', 'failed')
FROM (SELECT id, organization_id, owner_id, template_id FROM workspaces ORDER BY created_at, id LIMIT 1) AS w;
