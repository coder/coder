-- Coder runs migrations while other replicas use these tables, and their
-- queries lock them in more than one order, so an ALTER that waits for one
-- table while this transaction holds another can deadlock with a query. Take
-- every lock first: drop the view that is recreated below, and lock the
-- tables that gain a column and the tables that the new foreign keys
-- reference. No statement below needs another lock that blocks reads or
-- writes.
--
-- For 15 seconds the waits are short and retried. After that they are not
-- limited, and a deadlock that PostgreSQL resolves against this transaction
-- is retried until 2 minutes have passed.
--
-- A retry releases only the locks taken here. All pending migrations run in
-- one transaction, so this does not cover a lock that an earlier migration of
-- the same run holds. A session can wait for such a lock, and other sessions
-- can wait for that one. Once one of them holds a relation in a mode that a
-- lock taken here conflicts with, the locks are taken once, as a plain ALTER
-- takes them, and an error ends the run.
DO $$
DECLARE
	previous_lock_timeout text := current_setting('lock_timeout');
	-- Long enough for a query or transaction that holds one of these tables
	-- to end. Kept short because the retries only delay the migration when
	-- slow queries overlap, and coderd is starting up meanwhile.
	short_waits_until timestamptz := clock_timestamp() + interval '15 seconds';
	-- As long as another replica waits for a migration run to finish.
	retries_until timestamptz := clock_timestamp() + interval '2 minutes';
	retry boolean;
	short_waits boolean;
BEGIN
	LOOP
		-- No attempt is in progress here, so a session that this transaction
		-- blocks waits for a lock taken before this block. Behind this
		-- transaction are such a session and every session that waits for
		-- one that is. They can only deadlock with this block if one of
		-- them holds a relation that is dropped or locked below, in a mode
		-- that the lock below conflicts with. Another migration run waits
		-- for an advisory lock and holds none of them. The first array
		-- repeats those relations. The second repeats the ones that are
		-- locked in SHARE ROW EXCLUSIVE mode, which a reader does not
		-- conflict with.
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
					'template_with_names',
					'provisioner_daemons', 'templates',
					'organizations', 'users', 'files', 'provisioner_jobs', 'dbcrypt_keys', 'workspace_builds'
				] :: regclass[])
				AND NOT (held.mode IN ('AccessShareLock', 'RowShareLock') AND held.relation = ANY(ARRAY[
					'organizations', 'users', 'files', 'provisioner_jobs', 'dbcrypt_keys', 'workspace_builds'
				] :: regclass[]))
		);
		short_waits := retry AND clock_timestamp() < short_waits_until;
		BEGIN
			IF short_waits THEN
				-- Well below the default deadlock_timeout of 1s, so this
				-- transaction gives up before PostgreSQL can choose an
				-- application transaction as the deadlock victim. Used only
				-- while a retry releases every lock that a session waits for.
				PERFORM set_config('lock_timeout', '100ms', true);
			END IF;
			-- The view is dropped before its table is locked, so that
			-- readers of the view wait on the view.
			DROP VIEW template_with_names;
			LOCK TABLE provisioner_daemons, templates IN ACCESS EXCLUSIVE MODE;
			LOCK TABLE organizations, users, files, provisioner_jobs, dbcrypt_keys, workspace_builds IN SHARE ROW EXCLUSIVE MODE;
			EXIT;
		EXCEPTION
			WHEN lock_not_available THEN
				-- Without the short waits this is the caller's lock_timeout.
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

ALTER TYPE provisioner_job_type ADD VALUE IF NOT EXISTS 'foundation_build';
ALTER TYPE resource_type ADD VALUE IF NOT EXISTS 'foundation';         -- audit log
ALTER TYPE resource_type ADD VALUE IF NOT EXISTS 'foundation_version'; -- audit log
ALTER TYPE resource_type ADD VALUE IF NOT EXISTS 'foundation_build';   -- audit log
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'foundation:create';
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'foundation:read';
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'foundation:update';
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'foundation:apply';
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'foundation:delete';
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'foundation:attach';
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'foundation:*';

CREATE TYPE foundation_build_action AS ENUM ('plan', 'apply', 'destroy');
CREATE TYPE foundation_plan_mode AS ENUM ('normal', 'destroy');

CREATE TABLE foundations (
    id uuid NOT NULL,
    organization_id uuid NOT NULL,
    name varchar(64) NOT NULL,
    display_name varchar(64) NOT NULL DEFAULT '',
    description varchar(128) NOT NULL DEFAULT '',
    icon varchar(256) NOT NULL DEFAULT '',
    provisioner provisioner_type NOT NULL DEFAULT 'terraform',
    provisioner_tags jsonb NOT NULL DEFAULT '{}',
    prevent_destroy_with_workspaces boolean NOT NULL DEFAULT true,
    created_by uuid NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    deleted boolean NOT NULL DEFAULT false
);

COMMENT ON COLUMN foundations.provisioner_tags IS 'Routing for foundation builds';
COMMENT ON COLUMN foundations.deleted IS 'Soft delete';

CREATE TABLE foundation_versions (
    id uuid NOT NULL,
    version_number integer NOT NULL,
    foundation_id uuid NOT NULL,
    organization_id uuid NOT NULL,
    name varchar(64) NOT NULL,
    message varchar(1048576) NOT NULL DEFAULT '',
    file_id uuid NOT NULL,
    created_by uuid NOT NULL,
    created_at timestamptz NOT NULL
);

COMMENT ON COLUMN foundation_versions.version_number IS 'Counts up from 1 for each foundation (latest is highest).';
COMMENT ON COLUMN foundation_versions.file_id IS 'The tar archive';

CREATE TABLE foundation_builds (
    id uuid NOT NULL,
    foundation_id uuid NOT NULL,
    organization_id uuid NOT NULL,
    foundation_version_id uuid NOT NULL,
    build_number integer NOT NULL,
    action foundation_build_action NOT NULL,
    plan_mode foundation_plan_mode,
    initiator_id uuid NOT NULL,
    job_id uuid NOT NULL,
    plan_build_id uuid,
    input_state_build_id uuid,
    provisioner_state bytea,
    provisioner_state_key_id text,
    plan_file bytea,
    plan_file_key_id text,
    module_files_id uuid,
    plan_summary jsonb,
    plan_diff text,
    plan_diff_key_id text,
    outputs bytea,
    outputs_key_id text,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL
);

COMMENT ON COLUMN foundation_builds.plan_mode IS 'normal or destroy. NULL if not Plan';
COMMENT ON COLUMN foundation_builds.plan_build_id IS 'The reviewed Plan an Apply runs. Set for every Apply/Destroy, NULL otherwise';
COMMENT ON COLUMN foundation_builds.input_state_build_id IS 'State build this build started from';
COMMENT ON COLUMN foundation_builds.provisioner_state IS 'Apply and Destroy only (and manual state pushes)';
COMMENT ON COLUMN foundation_builds.provisioner_state_key_id IS 'The ID of the key used to encrypt the provisioner state. If this is NULL, the provisioner state is not encrypted.';
COMMENT ON COLUMN foundation_builds.plan_file IS 'The saved TF plan file. Set on successful Plan operation.';
COMMENT ON COLUMN foundation_builds.plan_file_key_id IS 'The ID of the key used to encrypt the plan file. If this is NULL, the plan file is not encrypted.';
COMMENT ON COLUMN foundation_builds.module_files_id IS 'The lock file and modules produced by init during the Plan';
COMMENT ON COLUMN foundation_builds.plan_summary IS 'Resource and output change metadata. No values live here.';
COMMENT ON COLUMN foundation_builds.plan_diff IS 'Terraform''s rendered plan, capped at 1 MiB. Stored when the build finishes';
COMMENT ON COLUMN foundation_builds.plan_diff_key_id IS 'The ID of the key used to encrypt the plan diff. If this is NULL, the plan diff is not encrypted.';
COMMENT ON COLUMN foundation_builds.outputs IS 'Set by a successful Apply. name -> {type, sensitive, value}';
COMMENT ON COLUMN foundation_builds.outputs_key_id IS 'The ID of the key used to encrypt the outputs. If this is NULL, the outputs are not encrypted.';

ALTER TABLE ONLY foundations
    ADD CONSTRAINT foundations_pkey PRIMARY KEY (id),
    ADD CONSTRAINT foundations_id_organization_id_key UNIQUE (id, organization_id),
    ADD CONSTRAINT foundations_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES organizations(id) ON DELETE CASCADE,
    ADD CONSTRAINT foundations_created_by_fkey FOREIGN KEY (created_by) REFERENCES users(id) ON DELETE RESTRICT;

CREATE UNIQUE INDEX foundations_organization_id_name_idx
    ON foundations USING btree (organization_id, lower((name)::text)) WHERE (deleted = false);

ALTER TABLE ONLY foundation_versions
    ADD CONSTRAINT foundation_versions_pkey PRIMARY KEY (id),
    ADD CONSTRAINT foundation_versions_id_foundation_id_key UNIQUE (id, foundation_id),
    ADD CONSTRAINT foundation_versions_foundation_id_name_key UNIQUE (foundation_id, name),
    ADD CONSTRAINT foundation_versions_foundation_id_version_number_key UNIQUE (foundation_id, version_number),
    ADD CONSTRAINT foundation_versions_foundation_id_fkey FOREIGN KEY (foundation_id, organization_id) REFERENCES foundations(id, organization_id) ON DELETE CASCADE,
    ADD CONSTRAINT foundation_versions_file_id_fkey FOREIGN KEY (file_id) REFERENCES files(id),
    ADD CONSTRAINT foundation_versions_created_by_fkey FOREIGN KEY (created_by) REFERENCES users(id) ON DELETE RESTRICT;

ALTER TABLE ONLY foundation_builds
    ADD CONSTRAINT foundation_builds_pkey PRIMARY KEY (id),
    ADD CONSTRAINT foundation_builds_id_foundation_id_key UNIQUE (id, foundation_id),
    ADD CONSTRAINT foundation_builds_foundation_id_build_number_key UNIQUE (foundation_id, build_number),
    ADD CONSTRAINT foundation_builds_job_id_key UNIQUE (job_id),
    ADD CONSTRAINT foundation_builds_foundation_id_fkey FOREIGN KEY (foundation_id, organization_id) REFERENCES foundations(id, organization_id) ON DELETE CASCADE,
    ADD CONSTRAINT foundation_builds_foundation_version_id_fkey FOREIGN KEY (foundation_version_id, foundation_id) REFERENCES foundation_versions(id, foundation_id),
    ADD CONSTRAINT foundation_builds_job_id_fkey FOREIGN KEY (job_id) REFERENCES provisioner_jobs(id),
    ADD CONSTRAINT foundation_builds_initiator_id_fkey FOREIGN KEY (initiator_id) REFERENCES users(id) ON DELETE RESTRICT,
    ADD CONSTRAINT foundation_builds_plan_build_id_fkey FOREIGN KEY (plan_build_id, foundation_id) REFERENCES foundation_builds(id, foundation_id),
    ADD CONSTRAINT foundation_builds_input_state_build_id_fkey FOREIGN KEY (input_state_build_id, foundation_id) REFERENCES foundation_builds(id, foundation_id),
    ADD CONSTRAINT foundation_builds_module_files_id_fkey FOREIGN KEY (module_files_id) REFERENCES files(id),
    ADD CONSTRAINT foundation_builds_provisioner_state_key_id_fkey FOREIGN KEY (provisioner_state_key_id) REFERENCES dbcrypt_keys(active_key_digest),
    ADD CONSTRAINT foundation_builds_plan_file_key_id_fkey FOREIGN KEY (plan_file_key_id) REFERENCES dbcrypt_keys(active_key_digest),
    ADD CONSTRAINT foundation_builds_plan_diff_key_id_fkey FOREIGN KEY (plan_diff_key_id) REFERENCES dbcrypt_keys(active_key_digest),
    ADD CONSTRAINT foundation_builds_outputs_key_id_fkey FOREIGN KEY (outputs_key_id) REFERENCES dbcrypt_keys(active_key_digest);

-- The current state is on the newest build that holds one.
CREATE INDEX foundation_builds_foundation_id_build_number_state_idx
    ON foundation_builds USING btree (foundation_id, build_number DESC) WHERE (provisioner_state IS NOT NULL);

-- Status, outputs and the build in progress come from the newest Apply or Destroy.
CREATE INDEX foundation_builds_foundation_id_build_number_apply_destroy_idx
    ON foundation_builds USING btree (foundation_id, build_number DESC) WHERE (action IN ('apply', 'destroy'));

-- Reads use this view so they skip the state, the plan file, the plan diff
-- and the outputs.
CREATE VIEW foundation_build_with_user AS
 SELECT foundation_builds.id,
    foundation_builds.foundation_id,
    foundation_builds.organization_id,
    foundation_builds.foundation_version_id,
    foundation_builds.build_number,
    foundation_builds.action,
    foundation_builds.plan_mode,
    foundation_builds.initiator_id,
    foundation_builds.job_id,
    foundation_builds.plan_build_id,
    foundation_builds.input_state_build_id,
    foundation_builds.module_files_id,
    foundation_builds.plan_summary,
    foundation_builds.created_at,
    foundation_builds.updated_at,
    (foundation_builds.provisioner_state IS NOT NULL) AS has_state,
    (foundation_builds.plan_file IS NOT NULL) AS has_plan_file,
    (foundation_builds.outputs IS NOT NULL) AS has_outputs,
    COALESCE(visible_users.avatar_url, ''::text) AS initiator_by_avatar_url,
    COALESCE(visible_users.username, ''::text) AS initiator_by_username,
    COALESCE(visible_users.name, ''::text) AS initiator_by_name
   FROM (foundation_builds
     LEFT JOIN visible_users ON ((foundation_builds.initiator_id = visible_users.id)));

ALTER TABLE templates ADD COLUMN foundation_id uuid;
ALTER TABLE ONLY templates
    ADD CONSTRAINT templates_foundation_id_fkey FOREIGN KEY (foundation_id, organization_id) REFERENCES foundations(id, organization_id);
CREATE INDEX templates_foundation_id_idx
    ON templates USING btree (foundation_id) WHERE (foundation_id IS NOT NULL AND deleted = false);
COMMENT ON COLUMN templates.foundation_id IS 'Foundation whose outputs new workspace builds of this template pin.';

CREATE TABLE workspace_build_foundation_builds (
    workspace_build_id uuid NOT NULL,
    foundation_id uuid NOT NULL,
    foundation_build_id uuid NOT NULL
);

COMMENT ON TABLE workspace_build_foundation_builds IS 'The foundation builds that a workspace build pins, at most one for each foundation.';
COMMENT ON COLUMN workspace_build_foundation_builds.foundation_build_id IS 'Foundation Apply whose outputs the workspace''s resources were last built with.';

ALTER TABLE ONLY workspace_build_foundation_builds
    ADD CONSTRAINT workspace_build_foundation_builds_pkey PRIMARY KEY (workspace_build_id, foundation_id),
    ADD CONSTRAINT workspace_build_foundation_builds_workspace_build_id_fkey FOREIGN KEY (workspace_build_id) REFERENCES workspace_builds(id) ON DELETE CASCADE,
    ADD CONSTRAINT workspace_build_foundation_builds_foundation_build_id_fkey FOREIGN KEY (foundation_build_id, foundation_id) REFERENCES foundation_builds(id, foundation_id);

-- The reads of a foundation's dependent workspaces find its pins by foundation_id.
CREATE INDEX workspace_build_foundation_builds_foundation_id_idx
    ON workspace_build_foundation_builds USING btree (foundation_id, workspace_build_id);

ALTER TABLE provisioner_daemons ADD COLUMN job_types provisioner_job_type[] NOT NULL
    DEFAULT '{template_version_import,workspace_build,template_version_dry_run}';
COMMENT ON COLUMN provisioner_daemons.job_types IS 'Job types this daemon accepts. Declared by the daemon when it connects.';

-- The view lists its columns, so it is recreated to expose the new one.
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
    templates.foundation_id,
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

-- One row for each foundation a workspace depends on. The second SELECT leaves
-- out the workspaces the first returns for the same foundation.
CREATE VIEW workspace_foundation_dependencies AS
    -- Workspaces of the templates attached to the foundation.
    SELECT
        templates.foundation_id,
        workspaces.id AS workspace_id,
        workspaces.template_id,
        latest_build.transition AS latest_build_transition,
        latest_build.job_status AS latest_build_job_status,
        (pin.workspace_build_id IS NOT NULL) AS latest_build_pinned
    FROM
        templates
    JOIN
        workspaces
    ON
        workspaces.template_id = templates.id
    LEFT JOIN LATERAL (
        SELECT
            workspace_builds.id,
            workspace_builds.transition,
            provisioner_jobs.job_status
        FROM
            workspace_builds
        JOIN
            provisioner_jobs
        ON
            provisioner_jobs.id = workspace_builds.job_id
        WHERE
            workspace_builds.workspace_id = workspaces.id
        ORDER BY
            workspace_builds.build_number DESC
        LIMIT
            1
    ) latest_build ON true
    LEFT JOIN
        workspace_build_foundation_builds AS pin
    ON
        pin.workspace_build_id = latest_build.id
        AND pin.foundation_id = templates.foundation_id
    WHERE
        templates.foundation_id IS NOT NULL
        AND templates.deleted = false
        AND workspaces.deleted = false
    UNION ALL
    -- Other workspaces whose latest build pins one of the foundation's builds.
    -- This reads the latest build of every workspace that is not deleted, so
    -- its cost follows the number of those workspaces and not the number of
    -- builds that ever pinned the foundation.
    SELECT
        pin.foundation_id,
        workspaces.id AS workspace_id,
        workspaces.template_id,
        latest_build.transition AS latest_build_transition,
        provisioner_jobs.job_status AS latest_build_job_status,
        true AS latest_build_pinned
    FROM
        workspaces
    JOIN LATERAL (
        SELECT
            workspace_builds.id,
            workspace_builds.transition,
            workspace_builds.job_id
        FROM
            workspace_builds
        WHERE
            workspace_builds.workspace_id = workspaces.id
        ORDER BY
            workspace_builds.build_number DESC
        LIMIT
            1
    ) latest_build ON true
    JOIN
        workspace_build_foundation_builds AS pin
    ON
        pin.workspace_build_id = latest_build.id
    JOIN
        provisioner_jobs
    ON
        provisioner_jobs.id = latest_build.job_id
    JOIN
        templates
    ON
        templates.id = workspaces.template_id
    WHERE
        workspaces.deleted = false
        AND (
            templates.deleted
            OR templates.foundation_id IS DISTINCT FROM pin.foundation_id
        );

COMMENT ON VIEW workspace_foundation_dependencies IS 'One row for each foundation a workspace depends on. A workspace that is not deleted depends on a foundation when its template is attached to the foundation and not deleted, or its latest build pins one of the foundation''s builds.';

COMMENT ON COLUMN workspace_foundation_dependencies.latest_build_transition IS 'NULL if the workspace has no build.';

COMMENT ON COLUMN workspace_foundation_dependencies.latest_build_job_status IS 'NULL if the workspace has no build.';

COMMENT ON COLUMN workspace_foundation_dependencies.latest_build_pinned IS 'True if the latest build pins one of the foundation''s builds.';

-- Organizations with foundations that are not deleted cannot be deleted.
CREATE OR REPLACE FUNCTION protect_deleting_organizations() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    workspace_count int;
    template_count int;
    foundation_count int;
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

    foundation_count := (
        SELECT count(*) as count FROM foundations
        WHERE
            foundations.organization_id = OLD.id
            AND foundations.deleted = false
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
    -- * the organization has 1 or more foundations
    -- * the organization has 1 or more groups other than "Everyone" group
    -- * the organization has 1 or more members other than the organization owner
    -- * the organization has 1 or more provisioner keys

    -- Only create error message for resources that actually exist
    IF (workspace_count + template_count + foundation_count + provisioner_keys_count) > 0 THEN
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

            IF foundation_count > 0 THEN
                error_parts := array_append(error_parts, foundation_count || ' foundations');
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
