CREATE TYPE workspace_build_deadline_reason AS ENUM (
	'build',
	'activity',
	'user_changed',
	'autostop_disabled',
	'template_schedule'
);

ALTER TABLE workspace_builds
	ADD COLUMN deadline_reason workspace_build_deadline_reason,
	ADD COLUMN deadline_changed_at timestamp with time zone,
	ADD COLUMN deadline_changed_by uuid REFERENCES users(id) ON DELETE SET NULL,
	ADD COLUMN deadline_sources jsonb NOT NULL DEFAULT '[]'::jsonb,
	ADD CONSTRAINT workspace_builds_deadline_change_check CHECK (
		(deadline_changed_at IS NOT NULL OR deadline_reason IS NULL)
		AND (deadline_reason IS NOT NULL OR deadline_changed_by IS NULL)
		AND (deadline_reason IS NOT DISTINCT FROM 'activity' OR deadline_sources = '[]'::jsonb)
	),
	ADD CONSTRAINT workspace_builds_deadline_sources_check CHECK (jsonb_typeof(deadline_sources) = 'array');

COMMENT ON COLUMN workspace_builds.deadline_reason IS 'Why deadline last changed. NULL if the cause is unknown.';
COMMENT ON COLUMN workspace_builds.deadline_changed_at IS 'When deadline last changed. NULL only for unknown changes without a known time.';
COMMENT ON COLUMN workspace_builds.deadline_changed_by IS 'User who caused the last deadline change, when known.';
COMMENT ON COLUMN workspace_builds.deadline_sources IS 'Typed activity sources of the last deadline change. Empty unless deadline_reason is activity.';

-- The actor of a build deadline is the user who started the build. Automatic
-- builds, prebuilds, and missing users have no actor.
CREATE FUNCTION workspace_build_deadline_build_actor(initiator_id uuid, build_reason build_reason) RETURNS uuid AS $$
	SELECT users.id
	FROM users
	WHERE users.id = initiator_id
		AND initiator_id != 'c42fdf75-3097-471c-8c33-fb52454d81c0'::uuid
		AND build_reason IN ('initiator', 'dashboard', 'cli', 'ssh_connection', 'vscode_connection', 'jetbrains_connection');
$$ LANGUAGE sql STABLE;

DROP VIEW workspace_build_with_user;

CREATE VIEW workspace_build_with_user AS
 SELECT workspace_builds.id,
    workspace_builds.created_at,
    workspace_builds.updated_at,
    workspace_builds.workspace_id,
    workspace_builds.template_version_id,
    workspace_builds.build_number,
    workspace_builds.transition,
    workspace_builds.initiator_id,
    workspace_builds.job_id,
    workspace_builds.deadline,
    workspace_builds.reason,
    workspace_builds.daily_cost,
    workspace_builds.max_deadline,
    workspace_builds.template_version_preset_id,
    workspace_builds.has_external_agent,
    workspace_builds.notified_autostop_deadline,
    workspace_builds.deadline_reason,
    workspace_builds.deadline_changed_at,
    workspace_builds.deadline_changed_by,
    workspace_builds.deadline_sources,
    COALESCE(visible_users.avatar_url, ''::text) AS initiator_by_avatar_url,
    COALESCE(visible_users.username, ''::text) AS initiator_by_username,
    COALESCE(visible_users.name, ''::text) AS initiator_by_name,
    COALESCE(deadline_actor.avatar_url, ''::text) AS deadline_changed_by_avatar_url,
    COALESCE(deadline_actor.username, ''::text) AS deadline_changed_by_username,
    COALESCE(deadline_actor.name, ''::text) AS deadline_changed_by_name
   FROM workspace_builds
     LEFT JOIN visible_users ON workspace_builds.initiator_id = visible_users.id
     LEFT JOIN visible_users AS deadline_actor ON workspace_builds.deadline_changed_by = deadline_actor.id;

COMMENT ON VIEW workspace_build_with_user IS 'Joins build initiator and deadline actor presentation.';
