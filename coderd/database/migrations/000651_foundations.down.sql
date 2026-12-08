-- Take every lock up front, as the up migration does and with the same
-- retries. Dropping the foundation tables also locks the tables that their
-- foreign keys reference. Every lock here is ACCESS EXCLUSIVE, so the retries
-- end once a session that waits behind an earlier lock of this transaction,
-- or behind such a session, holds one of these relations in any mode.
DO $$
DECLARE
	previous_lock_timeout text := current_setting('lock_timeout');
	short_waits_until timestamptz := clock_timestamp() + interval '15 seconds';
	retries_until timestamptz := clock_timestamp() + interval '2 minutes';
	retry boolean;
	short_waits boolean;
BEGIN
	LOOP
		retry := clock_timestamp() < retries_until AND NOT EXISTS (
			WITH RECURSIVE waits AS MATERIALIZED (
				SELECT
					pid, pg_blocking_pids(pid) AS blocked_by
				FROM
					pg_locks
				WHERE
					NOT granted
			), behind AS (
				SELECT pid FROM waits WHERE pg_backend_pid() = ANY(blocked_by)
				UNION
				SELECT waits.pid FROM waits INNER JOIN behind ON behind.pid = ANY(waits.blocked_by)
			)
			SELECT
				1
			FROM
				behind
			INNER JOIN
				pg_locks AS held ON held.pid = behind.pid
			WHERE
				held.granted
				AND held.locktype = 'relation'
				AND held.database = (SELECT oid FROM pg_database WHERE datname = current_database())
				AND held.relation = ANY(ARRAY[
					to_regclass('workspace_foundation_dependencies'), 'foundation_build_with_user',
					'template_with_names',
					'workspace_build_foundation_builds', 'foundation_builds', 'foundation_versions', 'foundations',
					'provisioner_daemons', 'workspace_builds', 'templates',
					'organizations', 'users', 'files', 'provisioner_jobs', 'dbcrypt_keys'
				] :: regclass[])
		);
		short_waits := retry AND clock_timestamp() < short_waits_until;
		BEGIN
			IF short_waits THEN
				PERFORM set_config('lock_timeout', '100ms', true);
			END IF;
			DROP VIEW IF EXISTS workspace_foundation_dependencies;
			DROP VIEW foundation_build_with_user;
			DROP VIEW template_with_names;
			LOCK TABLE workspace_build_foundation_builds, foundation_builds, foundation_versions, foundations,
				provisioner_daemons, workspace_builds, templates,
				organizations, users, files, provisioner_jobs, dbcrypt_keys
				IN ACCESS EXCLUSIVE MODE;
			EXIT;
		EXCEPTION
			WHEN lock_not_available THEN
				IF NOT short_waits THEN
					RAISE;
				END IF;
			WHEN deadlock_detected THEN
				IF NOT retry THEN
					RAISE;
				END IF;
		END;
		PERFORM pg_sleep(0.1);
	END LOOP;
	PERFORM set_config('lock_timeout', previous_lock_timeout, true);
END;
$$;

CREATE OR REPLACE FUNCTION protect_deleting_organizations() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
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
$$;

DROP INDEX templates_foundation_id_idx;
ALTER TABLE templates
    DROP CONSTRAINT templates_foundation_id_fkey,
    DROP COLUMN foundation_id;

CREATE VIEW template_with_names AS
 SELECT templates.id,
    templates.created_at,
    templates.updated_at,
    templates.organization_id,
    templates.deleted,
    templates.name,
    templates.provisioner,
    templates.active_version_id,
    templates.description,
    templates.default_ttl,
    templates.created_by,
    templates.icon,
    templates.user_acl,
    templates.group_acl,
    templates.display_name,
    templates.allow_user_cancel_workspace_jobs,
    templates.allow_user_autostart,
    templates.allow_user_autostop,
    templates.failure_ttl,
    templates.time_til_dormant,
    templates.time_til_dormant_autodelete,
    templates.autostop_requirement_days_of_week,
    templates.autostop_requirement_weeks,
    templates.autostart_block_days_of_week,
    templates.require_active_version,
    templates.deprecated,
    templates.activity_bump,
    templates.max_port_sharing_level,
    templates.use_classic_parameter_flow,
    templates.cors_behavior,
    templates.disable_module_cache,
    templates.time_til_autostop_notify,
    templates.agents_allowed,
    templates.allow_workspace_renames,
    templates.browser_only,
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

ALTER TABLE provisioner_daemons DROP COLUMN job_types;

DROP TABLE workspace_build_foundation_builds;
DROP TABLE foundation_builds;
DROP TABLE foundation_versions;
DROP TABLE foundations;

DROP TYPE foundation_plan_mode;
DROP TYPE foundation_build_action;

-- The provisioner_job_type, resource_type and api_key_scope values are left in
-- place; enum values cannot be dropped.
