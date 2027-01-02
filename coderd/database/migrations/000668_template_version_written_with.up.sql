ALTER TABLE template_versions
	ADD COLUMN written_with text NOT NULL DEFAULT '';

COMMENT ON COLUMN template_versions.written_with IS
	'Names what wrote the version when it was not written by hand. Empty for a version a person wrote. It is text and not a boolean so that other writers can be added later.';

-- The view must expose every base-table column to keep the generated
-- models consistent, as enforced by TestViewSubsetTemplateVersion.
DROP VIEW template_version_with_user;

CREATE VIEW template_version_with_user AS
SELECT
	template_versions.id,
	template_versions.template_id,
	template_versions.organization_id,
	template_versions.created_at,
	template_versions.updated_at,
	template_versions.name,
	template_versions.readme,
	template_versions.job_id,
	template_versions.created_by,
	template_versions.external_auth_providers,
	template_versions.message,
	template_versions.archived,
	template_versions.source_example_id,
	template_versions.has_external_agent,
	template_versions.script_order_data_source_count,
	template_versions.script_order_rule_count,
	template_versions.hidden,
	template_versions.written_with,
	COALESCE(visible_users.avatar_url, ''::text) AS created_by_avatar_url,
	COALESCE(visible_users.username, ''::text) AS created_by_username,
	COALESCE(visible_users.name, ''::text) AS created_by_name
FROM template_versions
LEFT JOIN visible_users ON template_versions.created_by = visible_users.id;

COMMENT ON VIEW template_version_with_user IS 'Joins in the username + avatar url of the created by user.';

ALTER TABLE template_drafts
	ADD COLUMN accepted_proposals integer NOT NULL DEFAULT 0;

COMMENT ON COLUMN template_drafts.accepted_proposals IS
	'How many proposals the user accepted. A version published from the draft is marked as written with Coder Agents when this is above zero.';

CREATE TABLE template_draft_checks (
	job_id uuid PRIMARY KEY REFERENCES provisioner_jobs (id) ON DELETE CASCADE,
	chat_id uuid NOT NULL REFERENCES template_drafts (chat_id) ON DELETE CASCADE,
	created_at timestamp with time zone NOT NULL
);

CREATE INDEX template_draft_checks_chat_id_idx ON template_draft_checks (chat_id);

COMMENT ON TABLE template_draft_checks IS 'One row per check a draft ran. The result of a check is the result of its import job. The rows say which draft a check belongs to, and let checks be counted per draft.';
