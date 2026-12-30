INSERT INTO notification_templates (
	id, name, title_template, body_template, actions, "group", method, kind, enabled_by_default
) VALUES (
	'be775898-4772-4495-9edd-ef2d06e74e3d',
	'Workspace Access Requested',
	E'{{.Labels.requester}} asks for access to "{{.Labels.workspace}}"',
	E'**{{.Labels.requester}}** asks for access to your workspace **{{.Labels.workspace}}** for {{.Labels.duration}}.\n\nReason: {{.Labels.reason}}\n\nNobody gets access unless you accept. If you do not answer, the request closes by itself.\n\nTo answer, run `coder sharing accept {{.Labels.access_request_id}}` or `coder sharing decline {{.Labels.access_request_id}}`.',
	'[{"label": "View workspace", "url": "{{base_url}}/@{{.UserUsername}}/{{.Labels.workspace}}"}]'::jsonb,
	'Workspace Events',
	NULL,
	'system'::notification_template_kind,
	true
), (
	'b8281e98-c3a1-4fc7-9588-568a9705f77d',
	'Workspace Access Request Accepted',
	E'Your request for "{{.Labels.workspace}}" was accepted',
	E'**{{.Labels.workspace_owner}}** accepted your request for access to the workspace **{{.Labels.workspace}}**.\n\nYour access ends by itself in {{.Labels.duration}}.',
	'[{"label": "Open workspace", "url": "{{base_url}}/@{{.Labels.workspace_owner}}/{{.Labels.workspace}}"}]'::jsonb,
	'Workspace Events',
	NULL,
	'system'::notification_template_kind,
	true
), (
	'63355b79-3dd1-4d0c-9505-f00a890f1cdc',
	'Workspace Access Request Declined',
	E'Your request for "{{.Labels.workspace}}" was declined',
	E'**{{.Labels.workspace_owner}}** declined your request for access to the workspace **{{.Labels.workspace}}**.',
	'[]'::jsonb,
	'Workspace Events',
	NULL,
	'system'::notification_template_kind,
	true
), (
	'77feed8a-ebb9-4084-8779-d383b253f271',
	'Workspace Access Request Timed Out',
	E'Your request for "{{.Labels.workspace}}" got no answer',
	E'**{{.Labels.workspace_owner}}** did not answer your request for access to the workspace **{{.Labels.workspace}}**, so it was closed. You can ask again.',
	'[]'::jsonb,
	'Workspace Events',
	NULL,
	'system'::notification_template_kind,
	true
);
