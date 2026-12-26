ALTER TABLE template_versions
	ADD COLUMN hidden boolean NOT NULL DEFAULT false;

COMMENT ON COLUMN template_versions.hidden IS
	'A hidden version exists only to check draft files with an import job. It is left out of the version list.';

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
	COALESCE(visible_users.avatar_url, ''::text) AS created_by_avatar_url,
	COALESCE(visible_users.username, ''::text) AS created_by_username,
	COALESCE(visible_users.name, ''::text) AS created_by_name
FROM template_versions
LEFT JOIN visible_users ON template_versions.created_by = visible_users.id;

COMMENT ON VIEW template_version_with_user IS 'Joins in the username + avatar url of the created by user.';

CREATE TABLE template_drafts (
	-- The draft row is written before the chat row in the transaction that
	-- creates the chat, so the reference is checked at commit.
	chat_id uuid PRIMARY KEY REFERENCES chats (id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
	template_id uuid NOT NULL REFERENCES templates (id) ON DELETE CASCADE,
	base_version_id uuid NOT NULL REFERENCES template_versions (id) ON DELETE CASCADE,
	accepted_file_id uuid NOT NULL REFERENCES files (id),
	proposal_file_id uuid REFERENCES files (id),
	created_at timestamp with time zone NOT NULL,
	updated_at timestamp with time zone NOT NULL
);

COMMENT ON TABLE template_drafts IS 'The working copy of a template that a chat edits before a new version is published.';
COMMENT ON COLUMN template_drafts.base_version_id IS 'The template version the draft was opened from.';
COMMENT ON COLUMN template_drafts.accepted_file_id IS 'Archive of the files the user has accepted so far.';
COMMENT ON COLUMN template_drafts.proposal_file_id IS 'Archive of the files with a change that waits for the user to accept or reject it. NULL when nothing waits.';
