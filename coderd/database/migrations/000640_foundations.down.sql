-- Restore the previous organization deletion guard before dropping the table
-- it reads.
CREATE OR REPLACE FUNCTION protect_deleting_organizations()
    RETURNS TRIGGER AS
$$
DECLARE
    workspace_count int;
    template_count int;
    group_count int;
    member_count int;
    provisioner_keys_count int;
BEGIN
    workspace_count := (
        SELECT count(*) as count FROM workspaces
        WHERE
            workspaces.organization_id = OLD.id
            AND workspaces.deleted = false
    );

    template_count := (
        SELECT count(*) as count FROM templates
        WHERE
            templates.organization_id = OLD.id
            AND templates.deleted = false
    );

    group_count := (
        SELECT count(*) as count FROM groups
        WHERE
            groups.organization_id = OLD.id
    );

    member_count := (
        SELECT
            count(*) AS count
        FROM
            organization_members
        LEFT JOIN users ON users.id = organization_members.user_id
        WHERE
            organization_members.organization_id = OLD.id
            AND users.deleted = FALSE
    );

    provisioner_keys_count := (
        Select count(*) as count FROM provisioner_keys
        WHERE
            provisioner_keys.organization_id = OLD.id
    );

    -- Fail the deletion if one of the following:
    -- * the organization has 1 or more workspaces
    -- * the organization has 1 or more templates
    -- * the organization has 1 or more groups other than "Everyone" group
    -- * the organization has 1 or more members other than the organization owner
    -- * the organization has 1 or more provisioner keys

    -- Only create error message for resources that actually exist
    IF (workspace_count + template_count + provisioner_keys_count) > 0 THEN
        DECLARE
            error_message text := 'cannot delete organization: organization has ';
            error_parts text[] := '{}';
        BEGIN
            IF workspace_count > 0 THEN
                error_parts := array_append(error_parts, workspace_count || ' workspaces');
            END IF;

            IF template_count > 0 THEN
                error_parts := array_append(error_parts, template_count || ' templates');
            END IF;

            IF provisioner_keys_count > 0 THEN
                error_parts := array_append(error_parts, provisioner_keys_count || ' provisioner keys');
            END IF;

            error_message := error_message || array_to_string(error_parts, ', ') || ' that must be deleted first';
            RAISE EXCEPTION '%', error_message;
        END;
    END IF;

    IF (group_count) > 1 THEN
            RAISE EXCEPTION 'cannot delete organization: organization has % groups that must be deleted first', group_count - 1;
    END IF;

    -- Allow 1 member to exist, because you cannot remove yourself. You can
    -- remove everyone else. Ideally, we only omit the member that matches
    -- the user_id of the caller, however in a trigger, the caller is unknown.
    IF (member_count) > 1 THEN
            RAISE EXCEPTION 'cannot delete organization: organization has % members that must be deleted first', member_count - 1;
    END IF;

    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- Drop the views first because they depend on the columns being removed.
DROP VIEW workspace_build_with_user;
DROP VIEW template_version_with_user;
DROP VIEW template_with_names;

ALTER TABLE provisioner_daemons DROP COLUMN job_types;

ALTER TABLE provisioner_jobs DROP COLUMN required_api_minor;

-- Dropping the columns also drops their foreign keys and indexes.
ALTER TABLE workspace_builds
	DROP COLUMN state_foundation_snapshot_id,
	DROP COLUMN foundation_snapshot_id;

ALTER TABLE template_versions DROP COLUMN import_foundation_snapshot_id;

ALTER TABLE templates DROP COLUMN foundation_id;

CREATE VIEW template_with_names AS
SELECT templates.*,
	   COALESCE(visible_users.avatar_url, ''::text) AS created_by_avatar_url,
	   COALESCE(visible_users.username, ''::text) AS created_by_username,
	   COALESCE(visible_users.name, ''::text) AS created_by_name,
	   COALESCE(organizations.name, ''::text) AS organization_name,
	   COALESCE(organizations.display_name, ''::text) AS organization_display_name,
	   COALESCE(organizations.icon, ''::text) AS organization_icon
FROM ((templates
	LEFT JOIN visible_users ON ((templates.created_by = visible_users.id)))
	LEFT JOIN organizations ON ((templates.organization_id = organizations.id)));

COMMENT ON VIEW template_with_names IS 'Joins in the display name information such as username, avatar, and organization name.';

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
	COALESCE(visible_users.avatar_url, ''::text) AS created_by_avatar_url,
	COALESCE(visible_users.username, ''::text) AS created_by_username,
	COALESCE(visible_users.name, ''::text) AS created_by_name
FROM template_versions
LEFT JOIN visible_users ON template_versions.created_by = visible_users.id;

COMMENT ON VIEW template_version_with_user IS 'Joins in the username + avatar url of the created by user.';

CREATE VIEW workspace_build_with_user AS
SELECT
	workspace_builds.id,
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
	COALESCE(visible_users.avatar_url, ''::text) AS initiator_by_avatar_url,
	COALESCE(visible_users.username, ''::text) AS initiator_by_username,
	COALESCE(visible_users.name, ''::text) AS initiator_by_name
FROM workspace_builds
LEFT JOIN visible_users ON workspace_builds.initiator_id = visible_users.id;

COMMENT ON VIEW workspace_build_with_user IS 'Joins in the username + avatar url of the initiated by user.';

-- The foundation tables reference each other, so drop them together.
DROP TABLE foundation_output_snapshots, foundation_builds, foundation_versions, foundations;

-- Foundation build jobs have no foundation_builds row left to describe them,
-- and older versions cannot run them. Compare as text so this works in the
-- same transaction that added the enum value.
DELETE FROM provisioner_jobs WHERE type::text = 'foundation_build';

DROP TYPE foundation_state_disposition;
DROP TYPE foundation_build_action;
DROP TYPE foundation_status;

-- The foundation_build provisioner_job_type value and the foundation and
-- foundation_build resource_type values are left in place; enum values
-- cannot be dropped.
