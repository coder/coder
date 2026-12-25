INSERT INTO workspace_access_requests (id, workspace_id, organization_id, requester_id, reason, duration, created_at)
SELECT
	'7b0c6c0e-7f0e-4a56-9a4d-3d5b8f0f2c11', w.id, w.organization_id, w.owner_id, 'fixture request', 3600000000000, '2026-01-01 00:00:00+00'
FROM (SELECT id, organization_id, owner_id FROM workspaces ORDER BY created_at, id LIMIT 1) AS w;
