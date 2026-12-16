INSERT INTO notification_templates (
    id,
    name,
    title_template,
    body_template,
    actions,
    "group",
    method,
    kind,
    enabled_by_default
)
VALUES (
    '0073860f-c912-467e-a6c7-95fada5488ef',
    'Foundation Build Failed',
    E'Foundation "{{.Labels.foundation}}" {{.Labels.action}} failed',
    E'The {{.Labels.action}} build #{{.Labels.build_number}} of the foundation **{{.Labels.foundation}}** in the organization **{{.Labels.organization}}** ended as **{{.Labels.status}}**. The foundation''s status is failed.\n\n' ||
    E'The build was started by **{{.Labels.initiator}}**.',
    '[]'::jsonb,
    'Foundation Events',
    NULL,
    'system'::notification_template_kind,
    true
);
